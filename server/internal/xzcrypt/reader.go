package xzcrypt

import (
	"errors"
	"io"
)

// Reader decrypts an encrypted file with random access. It implements
// io.ReaderAt, io.ReadSeeker and Size. Reads fetch only the ciphertext
// chunks they need, so src can be backed by HTTP range requests.
//
// Reader is not safe for concurrent Read/Seek; ReadAt is safe for concurrent
// use if src.ReadAt is.
type Reader struct {
	src        io.ReaderAt
	h          *header
	plainSize  int64
	lastChunk  uint64
	pos        int64
	cacheIndex int64 // chunk held in cache, -1 if none
	cache      []byte
	sealedBuf  []byte
}

// NewReader parses the header of an encrypted file of cipherSize bytes.
func NewReader(src io.ReaderAt, cipherSize int64, kr Keyring) (*Reader, error) {
	plainSize, err := PlaintextSize(cipherSize)
	if err != nil {
		return nil, err
	}
	hb := make([]byte, HeaderSize)
	if _, err := src.ReadAt(hb, 0); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, ErrNotEncrypted
		}
		return nil, err
	}
	h, err := parseHeader(hb, kr)
	if err != nil {
		return nil, err
	}
	return &Reader{
		src:        src,
		h:          h,
		plainSize:  plainSize,
		lastChunk:  uint64(numChunks(plainSize) - 1),
		cacheIndex: -1,
	}, nil
}

// Size returns the plaintext size.
func (r *Reader) Size() int64 { return r.plainSize }

// FileID returns the random ID stored in the file's header.
func (r *Reader) FileID() [FileIDSize]byte { return r.h.fileID }

// CipherRange returns the ciphertext byte range [start, end) that must be
// fetched to decrypt plaintext bytes [off, off+n). Useful for issuing a single
// ranged GET up front.
func CipherRange(off, n, plainSize int64) (start, end int64) {
	if n <= 0 || off >= plainSize {
		return HeaderSize, HeaderSize
	}
	if off+n > plainSize {
		n = plainSize - off
	}
	first := off / ChunkSize
	last := (off + n - 1) / ChunkSize
	start = HeaderSize + first*encChunkSize
	end = HeaderSize + last*encChunkSize + chunkPlainLen(last, plainSize) + TagSize
	return start, end
}

func chunkPlainLen(index, plainSize int64) int64 {
	rest := plainSize - index*ChunkSize
	if rest > ChunkSize {
		return ChunkSize
	}
	return rest
}

// readChunk decrypts chunk index into dst (which must have capacity ChunkSize).
func (r *Reader) readChunk(dst, sealedBuf []byte, index int64) ([]byte, error) {
	plainLen := chunkPlainLen(index, r.plainSize)
	sealedLen := plainLen + TagSize
	sealed := sealedBuf[:sealedLen]
	off := HeaderSize + index*encChunkSize
	n, err := r.src.ReadAt(sealed, off)
	if int64(n) < sealedLen {
		if err == nil || errors.Is(err, io.EOF) {
			return nil, ErrCorrupt // source shorter than its declared size
		}
		return nil, err
	}
	return r.h.openChunk(dst[:0], sealed, uint64(index), uint64(index) == r.lastChunk)
}

// ReadAt implements io.ReaderAt over the plaintext.
func (r *Reader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("xzcrypt: negative offset")
	}
	if off >= r.plainSize {
		return 0, io.EOF
	}
	plain := make([]byte, 0, ChunkSize)
	sealed := make([]byte, encChunkSize)
	n := 0
	for n < len(p) && off < r.plainSize {
		index := off / ChunkSize
		chunk, err := r.readChunk(plain, sealed, index)
		if err != nil {
			return n, err
		}
		k := copy(p[n:], chunk[off-index*ChunkSize:])
		n += k
		off += int64(k)
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// DecryptRange returns a reader of plaintext bytes [off, off+n), clamped to
// the file size. src must yield ciphertext starting at the start offset
// returned by CipherRange(off, n, r.Size()), e.g. the body of a single HTTP
// range request. This avoids one request per chunk when streaming.
func (r *Reader) DecryptRange(src io.Reader, off, n int64) io.Reader {
	if off < 0 || n < 0 {
		return &errReader{errors.New("xzcrypt: negative range")}
	}
	if off >= r.plainSize {
		n = 0
	} else if off+n > r.plainSize {
		n = r.plainSize - off
	}
	return &rangeReader{
		r:         r,
		src:       src,
		index:     off / ChunkSize,
		skip:      off % ChunkSize,
		remaining: n,
		plain:     make([]byte, 0, ChunkSize),
		sealed:    make([]byte, encChunkSize),
	}
}

type errReader struct{ err error }

func (e *errReader) Read([]byte) (int, error) { return 0, e.err }

type rangeReader struct {
	r         *Reader
	src       io.Reader
	index     int64
	skip      int64
	remaining int64
	cur       []byte
	plain     []byte
	sealed    []byte
	err       error
}

func (rr *rangeReader) Read(p []byte) (int, error) {
	if rr.err != nil {
		return 0, rr.err
	}
	if rr.remaining == 0 {
		return 0, io.EOF
	}
	if len(rr.cur) == 0 {
		sealedLen := chunkPlainLen(rr.index, rr.r.plainSize) + TagSize
		if _, err := io.ReadFull(rr.src, rr.sealed[:sealedLen]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				err = ErrCorrupt
			}
			rr.err = err
			return 0, err
		}
		chunk, err := rr.r.h.openChunk(rr.plain[:0], rr.sealed[:sealedLen], uint64(rr.index), uint64(rr.index) == rr.r.lastChunk)
		if err != nil {
			rr.err = err
			return 0, err
		}
		rr.index++
		chunk = chunk[rr.skip:]
		rr.skip = 0
		if int64(len(chunk)) > rr.remaining {
			chunk = chunk[:rr.remaining]
		}
		rr.cur = chunk
	}
	n := copy(p, rr.cur)
	rr.cur = rr.cur[n:]
	rr.remaining -= int64(n)
	return n, nil
}

// Read implements io.Reader, caching the current chunk between calls.
func (r *Reader) Read(p []byte) (int, error) {
	if r.pos >= r.plainSize {
		return 0, io.EOF
	}
	index := r.pos / ChunkSize
	if r.cacheIndex != index {
		if r.cache == nil {
			r.cache = make([]byte, 0, ChunkSize)
			r.sealedBuf = make([]byte, encChunkSize)
		}
		chunk, err := r.readChunk(r.cache, r.sealedBuf, index)
		if err != nil {
			r.cacheIndex = -1
			return 0, err
		}
		r.cache = chunk
		r.cacheIndex = index
	}
	n := copy(p, r.cache[r.pos-index*ChunkSize:])
	r.pos += int64(n)
	return n, nil
}

// Seek implements io.Seeker over the plaintext.
func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.plainSize + offset
	default:
		return 0, errors.New("xzcrypt: invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("xzcrypt: negative position")
	}
	r.pos = abs
	return abs, nil
}

// StreamReader decrypts a sequential stream (e.g. a plain HTTP GET body)
// without needing random access or the total size up front. Truncation is
// detected: io.EOF is only returned after the final chunk authenticated.
type StreamReader struct {
	src     io.Reader
	kr      Keyring
	h       *header
	index   uint64
	cur     []byte // undelivered plaintext
	plain   []byte
	sealed  []byte
	next    []byte // one byte of lookahead to detect the final chunk
	hasNext bool
	done    bool
	err     error
}

// NewStreamReader returns a StreamReader. The header is read on first Read.
func NewStreamReader(src io.Reader, kr Keyring) *StreamReader {
	return &StreamReader{src: src, kr: kr}
}

func (s *StreamReader) init() error {
	hb := make([]byte, HeaderSize)
	if _, err := io.ReadFull(s.src, hb); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrNotEncrypted
		}
		return err
	}
	h, err := parseHeader(hb, s.kr)
	if err != nil {
		return err
	}
	s.h = h
	s.plain = make([]byte, 0, ChunkSize)
	s.sealed = make([]byte, encChunkSize+1)
	return nil
}

// nextChunk reads and decrypts the next chunk. A chunk is last when fewer
// than encChunkSize+1 bytes are available (i.e. no byte follows it).
func (s *StreamReader) nextChunk() error {
	buf := s.sealed[:encChunkSize+1]
	start := 0
	if s.hasNext {
		buf[0] = s.next[0]
		start = 1
	}
	n, err := io.ReadFull(s.src, buf[start:])
	n += start
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	last := n <= encChunkSize
	sealedLen := n
	if !last {
		sealedLen = encChunkSize
		if s.next == nil {
			s.next = make([]byte, 1)
		}
		s.next[0] = buf[encChunkSize]
		s.hasNext = true
	} else {
		s.hasNext = false
	}
	if sealedLen < TagSize {
		return ErrCorrupt
	}
	chunk, err := s.h.openChunk(s.plain[:0], buf[:sealedLen], s.index, last)
	if err != nil {
		return err
	}
	// Canonical form: only an empty file may have an empty last chunk.
	if last && len(chunk) == 0 && s.index != 0 {
		return ErrCorrupt
	}
	s.index++
	s.cur = chunk
	s.done = last
	return nil
}

func (s *StreamReader) Read(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	if s.h == nil {
		if s.err = s.init(); s.err != nil {
			return 0, s.err
		}
	}
	for len(s.cur) == 0 {
		if s.done {
			return 0, io.EOF
		}
		if s.err = s.nextChunk(); s.err != nil {
			return 0, s.err
		}
	}
	n := copy(p, s.cur)
	s.cur = s.cur[n:]
	return n, nil
}

// FileID returns the file ID; valid after the first successful Read.
func (s *StreamReader) FileID() [FileIDSize]byte { return s.h.fileID }
