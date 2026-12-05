package xzcrypt

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

const (
	KeySize   = chacha20poly1305.KeySize // 32
	KEKIDSize = 8
)

var (
	ErrWrongKey      = errors.New("xzcrypt: wrong passphrase or key")
	ErrUnknownKEK    = errors.New("xzcrypt: file was encrypted with an unknown KEK")
	ErrBadSealedKEK  = errors.New("xzcrypt: malformed sealed KEK")
	ErrWeakArgon2    = errors.New("xzcrypt: argon2 parameters below minimum")
	sealedKEKMagic   = [4]byte{'X', 'Z', 'K', 0x01}
	sealModeArgon2ID = byte(1)
	sealModeRawKey   = byte(2)
)

// KEK is the master key-encryption key.
type KEK struct {
	ID  [KEKIDSize]byte
	key [KeySize]byte
}

// NewKEK generates a random KEK with a random ID.
func NewKEK() (*KEK, error) {
	k := &KEK{}
	if _, err := rand.Read(k.ID[:]); err != nil {
		return nil, err
	}
	if _, err := rand.Read(k.key[:]); err != nil {
		return nil, err
	}
	return k, nil
}

// Keyring resolves a KEK by its ID. It lets files from before a KEK rotation
// stay readable.
type Keyring interface {
	KEK(id [KEKIDSize]byte) (*KEK, bool)
}

// KEKs is a simple Keyring backed by a slice.
type KEKs []*KEK

func (ks KEKs) KEK(id [KEKIDSize]byte) (*KEK, bool) {
	for _, k := range ks {
		if subtle.ConstantTimeCompare(k.ID[:], id[:]) == 1 {
			return k, true
		}
	}
	return nil, false
}

// KEK implements Keyring for a single key.
func (k *KEK) KEK(id [KEKIDSize]byte) (*KEK, bool) {
	if subtle.ConstantTimeCompare(k.ID[:], id[:]) == 1 {
		return k, true
	}
	return nil, false
}

// Argon2Params configures passphrase key derivation.
type Argon2Params struct {
	Time    uint32
	MemKiB  uint32
	Threads uint8
}

// DefaultArgon2 follows RFC 9106's second recommended option (64 MiB).
var DefaultArgon2 = Argon2Params{Time: 3, MemKiB: 64 * 1024, Threads: 4}

// minArgon2 rejects sealed blobs whose parameters were tampered down.
// Tests may lower it.
var minArgon2 = Argon2Params{Time: 1, MemKiB: 19 * 1024, Threads: 1}

func (p Argon2Params) valid() bool {
	return p.Time >= minArgon2.Time && p.MemKiB >= minArgon2.MemKiB && p.Threads >= minArgon2.Threads &&
		p.MemKiB <= 4*1024*1024 && p.Time <= 64
}

// Sealed KEK layout:
//
//	magic 4 | mode 1 | [argon2: time 4 | mem 4 | threads 1 | salt 16] | nonce 24 | ct(id 8 + key 32) + tag 16
//
// The header bytes before the nonce are the AAD, so parameters can't be swapped.
const (
	saltSize     = 16
	kekPlainSize = KEKIDSize + KeySize
)

// SealKEKWithPassphrase seals k under a key derived from passphrase.
func SealKEKWithPassphrase(k *KEK, passphrase []byte, p Argon2Params) ([]byte, error) {
	if !p.valid() {
		return nil, ErrWeakArgon2
	}
	hdr := make([]byte, 0, 5+9+saltSize)
	hdr = append(hdr, sealedKEKMagic[:]...)
	hdr = append(hdr, sealModeArgon2ID)
	hdr = binary.BigEndian.AppendUint32(hdr, p.Time)
	hdr = binary.BigEndian.AppendUint32(hdr, p.MemKiB)
	hdr = append(hdr, p.Threads)
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	hdr = append(hdr, salt...)
	wk := argon2.IDKey(passphrase, salt, p.Time, p.MemKiB, p.Threads, KeySize)
	return sealKEK(hdr, wk, k)
}

// SealKEKWithKey seals k under a raw 32-byte wrapping key (the server key file).
func SealKEKWithKey(k *KEK, wrapKey []byte) ([]byte, error) {
	if len(wrapKey) != KeySize {
		return nil, fmt.Errorf("xzcrypt: wrap key must be %d bytes", KeySize)
	}
	hdr := append(append([]byte{}, sealedKEKMagic[:]...), sealModeRawKey)
	return sealKEK(hdr, wrapKey, k)
}

func sealKEK(hdr, wrapKey []byte, k *KEK) ([]byte, error) {
	aead, err := chacha20poly1305.NewX(wrapKey)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	plain := make([]byte, 0, kekPlainSize)
	plain = append(plain, k.ID[:]...)
	plain = append(plain, k.key[:]...)
	out := append(append([]byte{}, hdr...), nonce...)
	return aead.Seal(out, nonce, plain, hdr), nil
}

// OpenKEKWithPassphrase opens a blob made by SealKEKWithPassphrase.
func OpenKEKWithPassphrase(blob, passphrase []byte) (*KEK, error) {
	if len(blob) < 5 || [4]byte(blob[:4]) != sealedKEKMagic || blob[4] != sealModeArgon2ID {
		return nil, ErrBadSealedKEK
	}
	const hdrLen = 5 + 9 + saltSize
	if len(blob) != hdrLen+chacha20poly1305.NonceSizeX+kekPlainSize+chacha20poly1305.Overhead {
		return nil, ErrBadSealedKEK
	}
	p := Argon2Params{
		Time:    binary.BigEndian.Uint32(blob[5:9]),
		MemKiB:  binary.BigEndian.Uint32(blob[9:13]),
		Threads: blob[13],
	}
	if !p.valid() {
		return nil, ErrWeakArgon2
	}
	salt := blob[14:hdrLen]
	wk := argon2.IDKey(passphrase, salt, p.Time, p.MemKiB, p.Threads, KeySize)
	return openKEK(blob, hdrLen, wk)
}

// OpenKEKWithKey opens a blob made by SealKEKWithKey.
func OpenKEKWithKey(blob, wrapKey []byte) (*KEK, error) {
	if len(blob) < 5 || [4]byte(blob[:4]) != sealedKEKMagic || blob[4] != sealModeRawKey {
		return nil, ErrBadSealedKEK
	}
	if len(blob) != 5+chacha20poly1305.NonceSizeX+kekPlainSize+chacha20poly1305.Overhead {
		return nil, ErrBadSealedKEK
	}
	if len(wrapKey) != KeySize {
		return nil, ErrWrongKey
	}
	return openKEK(blob, 5, wrapKey)
}

func openKEK(blob []byte, hdrLen int, wrapKey []byte) (*KEK, error) {
	aead, err := chacha20poly1305.NewX(wrapKey)
	if err != nil {
		return nil, err
	}
	hdr := blob[:hdrLen]
	nonce := blob[hdrLen : hdrLen+chacha20poly1305.NonceSizeX]
	plain, err := aead.Open(nil, nonce, blob[hdrLen+chacha20poly1305.NonceSizeX:], hdr)
	if err != nil {
		return nil, ErrWrongKey
	}
	k := &KEK{}
	copy(k.ID[:], plain[:KEKIDSize])
	copy(k.key[:], plain[KEKIDSize:])
	clear(plain)
	return k, nil
}
