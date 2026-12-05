package xzcrypt

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	ChunkSize  = 64 * 1024
	TagSize    = chacha20poly1305.Overhead // 16
	FileIDSize = 16

	magicSize      = 4
	wrapNonceSize  = chacha20poly1305.NonceSizeX
	wrappedDEKSize = KeySize + TagSize
	noncePfxSize   = chacha20poly1305.NonceSizeX - 8

	// HeaderSize is the fixed size of a v1 header.
	HeaderSize = magicSize + KEKIDSize + FileIDSize + wrapNonceSize + wrappedDEKSize + noncePfxSize

	encChunkSize = ChunkSize + TagSize
)

// Magic identifies a v1 encrypted file. Reading the first MagicSize bytes of
// an object is enough to tell whether it is encrypted.
var Magic = [magicSize]byte{'X', 'Z', 'D', 0x01}

const MagicSize = magicSize

var (
	ErrNotEncrypted = errors.New("xzcrypt: not an xzdrive encrypted file")
	ErrCorrupt      = errors.New("xzcrypt: file is corrupt or has been tampered with")
	ErrBadSize      = errors.New("xzcrypt: ciphertext size is not valid for the v1 format")
)

// IsEncrypted reports whether prefix starts with the v1 magic.
func IsEncrypted(prefix []byte) bool {
	return len(prefix) >= magicSize && bytes.Equal(prefix[:magicSize], Magic[:])
}

// CiphertextSize returns the encrypted size of a plaintext of n bytes.
func CiphertextSize(n int64) int64 {
	if n < 0 {
		panic("xzcrypt: negative size")
	}
	return HeaderSize + n + numChunks(n)*TagSize
}

func numChunks(n int64) int64 {
	if n == 0 {
		return 1
	}
	return (n + ChunkSize - 1) / ChunkSize
}

// PlaintextSize returns the plaintext size for a ciphertext of c bytes, or
// ErrBadSize if no canonical v1 file has that size.
func PlaintextSize(c int64) (int64, error) {
	body := c - HeaderSize
	if body < TagSize {
		return 0, ErrBadSize
	}
	full := body / encChunkSize
	rem := body % encChunkSize
	switch {
	case rem == 0:
		return full * ChunkSize, nil // last chunk is full
	case rem == TagSize && full == 0:
		return 0, nil // empty file
	case rem > TagSize:
		return full*ChunkSize + rem - TagSize, nil
	default:
		return 0, ErrBadSize
	}
}

// header is the parsed v1 header.
type header struct {
	kekID    [KEKIDSize]byte
	fileID   [FileIDSize]byte
	noncePfx [noncePfxSize]byte
	dek      cipher.AEAD
}

// newHeader creates a fresh DEK, wraps it under kek and returns the encoded
// header bytes together with the parsed header.
func newHeader(kek *KEK) ([]byte, *header, error) {
	var dek [KeySize]byte
	if _, err := rand.Read(dek[:]); err != nil {
		return nil, nil, err
	}
	defer clear(dek[:])

	h := &header{kekID: kek.ID}
	if _, err := rand.Read(h.fileID[:]); err != nil {
		return nil, nil, err
	}
	if _, err := rand.Read(h.noncePfx[:]); err != nil {
		return nil, nil, err
	}
	wrapNonce := make([]byte, wrapNonceSize)
	if _, err := rand.Read(wrapNonce); err != nil {
		return nil, nil, err
	}

	buf := make([]byte, 0, HeaderSize)
	buf = append(buf, Magic[:]...)
	buf = append(buf, h.kekID[:]...)
	buf = append(buf, h.fileID[:]...)
	aad := buf[:magicSize+KEKIDSize+FileIDSize]
	buf = append(buf, wrapNonce...)

	wrapper, err := chacha20poly1305.NewX(kek.key[:])
	if err != nil {
		return nil, nil, err
	}
	buf = wrapper.Seal(buf, wrapNonce, dek[:], aad)
	buf = append(buf, h.noncePfx[:]...)

	if h.dek, err = chacha20poly1305.NewX(dek[:]); err != nil {
		return nil, nil, err
	}
	return buf, h, nil
}

// parseHeader parses and unwraps a v1 header. b must be exactly HeaderSize bytes.
func parseHeader(b []byte, kr Keyring) (*header, error) {
	if len(b) < HeaderSize {
		return nil, ErrNotEncrypted
	}
	if !IsEncrypted(b) {
		return nil, ErrNotEncrypted
	}
	h := &header{}
	off := magicSize
	copy(h.kekID[:], b[off:off+KEKIDSize])
	off += KEKIDSize
	copy(h.fileID[:], b[off:off+FileIDSize])
	off += FileIDSize
	aad := b[:off]
	wrapNonce := b[off : off+wrapNonceSize]
	off += wrapNonceSize
	wrapped := b[off : off+wrappedDEKSize]
	off += wrappedDEKSize
	copy(h.noncePfx[:], b[off:off+noncePfxSize])

	kek, ok := kr.KEK(h.kekID)
	if !ok {
		return nil, ErrUnknownKEK
	}
	wrapper, err := chacha20poly1305.NewX(kek.key[:])
	if err != nil {
		return nil, err
	}
	dek, err := wrapper.Open(nil, wrapNonce, wrapped, aad)
	if err != nil {
		return nil, ErrCorrupt
	}
	defer clear(dek)
	if h.dek, err = chacha20poly1305.NewX(dek); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *header) chunkNonce(dst *[chacha20poly1305.NonceSizeX]byte, index uint64) {
	copy(dst[:noncePfxSize], h.noncePfx[:])
	binary.BigEndian.PutUint64(dst[noncePfxSize:], index)
}

func (h *header) chunkAAD(dst *[FileIDSize + 9]byte, index uint64, last bool) {
	copy(dst[:FileIDSize], h.fileID[:])
	binary.BigEndian.PutUint64(dst[FileIDSize:], index)
	dst[FileIDSize+8] = 0
	if last {
		dst[FileIDSize+8] = 1
	}
}

func (h *header) sealChunk(dst, plain []byte, index uint64, last bool) []byte {
	var nonce [chacha20poly1305.NonceSizeX]byte
	var aad [FileIDSize + 9]byte
	h.chunkNonce(&nonce, index)
	h.chunkAAD(&aad, index, last)
	return h.dek.Seal(dst, nonce[:], plain, aad[:])
}

func (h *header) openChunk(dst, sealed []byte, index uint64, last bool) ([]byte, error) {
	var nonce [chacha20poly1305.NonceSizeX]byte
	var aad [FileIDSize + 9]byte
	h.chunkNonce(&nonce, index)
	h.chunkAAD(&aad, index, last)
	out, err := h.dek.Open(dst, nonce[:], sealed, aad[:])
	if err != nil {
		return nil, ErrCorrupt
	}
	return out, nil
}
