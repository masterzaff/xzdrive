package xzcrypt

import (
	"crypto/rand"
	"errors"

	"golang.org/x/crypto/chacha20poly1305"
)

// SealBlob encrypts a small value (e.g. backend credentials) under key.
// aad binds the blob to its context (e.g. "mount-config:<id>") so blobs
// can't be swapped between rows. Output: nonce(24) || ciphertext+tag.
func SealBlob(key, plain, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(plain)+TagSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plain, aad), nil
}

var ErrBadBlob = errors.New("xzcrypt: sealed blob is corrupt or sealed with another key")

// OpenBlob reverses SealBlob.
func OpenBlob(key, blob, aad []byte) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	if len(blob) < chacha20poly1305.NonceSizeX+TagSize {
		return nil, ErrBadBlob
	}
	plain, err := aead.Open(nil, blob[:chacha20poly1305.NonceSizeX], blob[chacha20poly1305.NonceSizeX:], aad)
	if err != nil {
		return nil, ErrBadBlob
	}
	return plain, nil
}
