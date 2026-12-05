package xzcrypt

import (
	"errors"
	"io"
)

var ErrClosed = errors.New("xzcrypt: writer is closed")

// Writer encrypts a stream. The header is written on the first Write or on
// Close. Close must be called to write the final chunk; without it the
// output is invalid (and will fail to decrypt, never silently truncate).
type Writer struct {
	dst       io.Writer
	h         *header
	hdr       []byte
	hdrDone   bool
	buf       []byte // pending plaintext, at most ChunkSize
	out       []byte // scratch for sealed chunks
	index     uint64
	closed    bool
	err       error
	plainSize int64
}

// NewWriter returns a Writer that encrypts to dst with a fresh DEK wrapped by kek.
func NewWriter(dst io.Writer, kek *KEK) (*Writer, error) {
	hdr, h, err := newHeader(kek)
	if err != nil {
		return nil, err
	}
	return &Writer{
		dst: dst,
		h:   h,
		hdr: hdr,
		buf: make([]byte, 0, ChunkSize),
		out: make([]byte, 0, encChunkSize),
	}, nil
}

// FileID returns the random ID stored in this file's header.
func (w *Writer) FileID() [FileIDSize]byte { return w.h.fileID }

func (w *Writer) writeHeader() error {
	if w.hdrDone {
		return nil
	}
	if _, err := w.dst.Write(w.hdr); err != nil {
		return err
	}
	w.hdrDone = true
	return nil
}

// flush seals and writes the buffered chunk.
func (w *Writer) flush(last bool) error {
	w.out = w.h.sealChunk(w.out[:0], w.buf, w.index, last)
	if _, err := w.dst.Write(w.out); err != nil {
		return err
	}
	w.index++
	w.buf = w.buf[:0]
	return nil
}

func (w *Writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, ErrClosed
	}
	if w.err != nil {
		return 0, w.err
	}
	if err := w.writeHeader(); err != nil {
		w.err = err
		return 0, err
	}
	n := 0
	for len(p) > 0 {
		// A full buffer is only flushed once more data arrives, because only
		// then do we know it isn't the last chunk.
		if len(w.buf) == ChunkSize {
			if err := w.flush(false); err != nil {
				w.err = err
				return n, err
			}
		}
		k := copy(w.buf[len(w.buf):ChunkSize], p)
		w.buf = w.buf[:len(w.buf)+k]
		p = p[k:]
		n += k
		w.plainSize += int64(k)
	}
	return n, nil
}

// Close writes the final chunk. It does not close dst.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if w.err != nil {
		return w.err
	}
	if err := w.writeHeader(); err != nil {
		return err
	}
	return w.flush(true)
}

// Encrypt is a convenience wrapper that encrypts all of src into dst.
func Encrypt(dst io.Writer, src io.Reader, kek *KEK) (int64, error) {
	w, err := NewWriter(dst, kek)
	if err != nil {
		return 0, err
	}
	if _, err := io.Copy(w, src); err != nil {
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	return w.plainSize, nil
}
