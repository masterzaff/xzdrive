package xzcrypt

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	mrand "math/rand/v2"
	"testing"
)

func mustKEK(t testing.TB) *KEK {
	t.Helper()
	k, err := NewKEK()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func randBytes(t testing.TB, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func encrypt(t testing.TB, kek *KEK, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := Encrypt(&buf, bytes.NewReader(plain), kek); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var sizes = []int{
	0, 1, 15, 16, 17, 1000,
	ChunkSize - 1, ChunkSize, ChunkSize + 1,
	2*ChunkSize - 1, 2 * ChunkSize, 2*ChunkSize + 1,
	5*ChunkSize + 12345,
}

func TestRoundTripAllReaders(t *testing.T) {
	kek := mustKEK(t)
	for _, n := range sizes {
		plain := randBytes(t, n)
		ct := encrypt(t, kek, plain)

		if !IsEncrypted(ct) {
			t.Fatalf("n=%d: magic missing", n)
		}
		if got := int64(len(ct)); got != CiphertextSize(int64(n)) {
			t.Fatalf("n=%d: ciphertext len %d, CiphertextSize %d", n, got, CiphertextSize(int64(n)))
		}
		if ps, err := PlaintextSize(int64(len(ct))); err != nil || ps != int64(n) {
			t.Fatalf("n=%d: PlaintextSize = %d, %v", n, ps, err)
		}

		// Random-access reader, sequential Read.
		r, err := NewReader(bytes.NewReader(ct), int64(len(ct)), kek)
		if err != nil {
			t.Fatalf("n=%d: NewReader: %v", n, err)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("n=%d: Reader mismatch (err=%v)", n, err)
		}

		// Streaming reader, with a reader that returns tiny reads.
		got, err = io.ReadAll(NewStreamReader(&trickleReader{r: bytes.NewReader(ct)}, kek))
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("n=%d: StreamReader mismatch (err=%v)", n, err)
		}
	}
}

// trickleReader returns at most 7 bytes per Read to exercise buffering.
type trickleReader struct{ r io.Reader }

func (t *trickleReader) Read(p []byte) (int, error) {
	if len(p) > 7 {
		p = p[:7]
	}
	return t.r.Read(p)
}

func TestWriterOddWriteSizes(t *testing.T) {
	kek := mustKEK(t)
	plain := randBytes(t, 3*ChunkSize+777)
	var buf bytes.Buffer
	w, err := NewWriter(&buf, kek)
	if err != nil {
		t.Fatal(err)
	}
	rng := mrand.New(mrand.NewPCG(1, 2))
	for p := plain; len(p) > 0; {
		k := min(len(p), 1+rng.IntN(2*ChunkSize))
		if _, err := w.Write(p[:k]); err != nil {
			t.Fatal(err)
		}
		p = p[k:]
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal("second Close should be a no-op:", err)
	}
	if _, err := w.Write([]byte{1}); !errors.Is(err, ErrClosed) {
		t.Fatal("Write after Close should fail")
	}
	got, err := io.ReadAll(NewStreamReader(&buf, kek))
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("mismatch (err=%v)", err)
	}
}

func TestReadAtEveryOffset(t *testing.T) {
	kek := mustKEK(t)
	n := 3*ChunkSize + 100
	plain := randBytes(t, n)
	ct := encrypt(t, kek, plain)
	r, err := NewReader(bytes.NewReader(ct), int64(len(ct)), kek)
	if err != nil {
		t.Fatal(err)
	}
	if r.Size() != int64(n) {
		t.Fatalf("Size = %d", r.Size())
	}

	// Boundaries plus a random sample of offsets and lengths.
	offsets := []int{0, 1, ChunkSize - 1, ChunkSize, ChunkSize + 1, 2 * ChunkSize, n - 1}
	rng := mrand.New(mrand.NewPCG(3, 4))
	for range 300 {
		offsets = append(offsets, rng.IntN(n))
	}
	for _, off := range offsets {
		for _, l := range []int{1, 16, ChunkSize, ChunkSize + 3, 2*ChunkSize + 1, n} {
			p := make([]byte, l)
			k, err := r.ReadAt(p, int64(off))
			want := plain[off:min(off+l, n)]
			if k != len(want) || !bytes.Equal(p[:k], want) {
				t.Fatalf("ReadAt(off=%d, len=%d): got %d bytes, mismatch", off, l, k)
			}
			if k < l && !errors.Is(err, io.EOF) {
				t.Fatalf("short ReadAt must return io.EOF, got %v", err)
			}
			if k == l && err != nil {
				t.Fatalf("full ReadAt returned %v", err)
			}
		}
	}
	if _, err := r.ReadAt(make([]byte, 1), int64(n)); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadAt at EOF: %v", err)
	}
}

func TestSeek(t *testing.T) {
	kek := mustKEK(t)
	n := 2*ChunkSize + 50
	plain := randBytes(t, n)
	ct := encrypt(t, kek, plain)
	r, err := NewReader(bytes.NewReader(ct), int64(len(ct)), kek)
	if err != nil {
		t.Fatal(err)
	}
	check := func(pos int, l int) {
		t.Helper()
		got := make([]byte, l)
		k, _ := io.ReadFull(r, got)
		want := plain[pos:min(pos+l, n)]
		if !bytes.Equal(got[:k], want) {
			t.Fatalf("read at %d mismatch", pos)
		}
	}
	if p, _ := r.Seek(ChunkSize-5, io.SeekStart); p != ChunkSize-5 {
		t.Fatal(p)
	}
	check(ChunkSize-5, 10) // crosses a chunk boundary
	if p, _ := r.Seek(-20, io.SeekEnd); p != int64(n-20) {
		t.Fatal(p)
	}
	check(n-20, 20)
	if p, _ := r.Seek(-ChunkSize, io.SeekCurrent); p != int64(n-ChunkSize) {
		t.Fatal(p)
	}
	check(n-ChunkSize, 100)
	if _, err := r.Seek(-1, io.SeekStart); err == nil {
		t.Fatal("negative seek should fail")
	}
}

func TestCipherRange(t *testing.T) {
	kek := mustKEK(t)
	n := int64(3*ChunkSize + 100)
	plain := randBytes(t, int(n))
	ct := encrypt(t, kek, plain)
	for _, c := range [][2]int64{{0, 1}, {ChunkSize - 1, 2}, {ChunkSize, ChunkSize}, {n - 1, 10}, {0, n}} {
		start, end := CipherRange(c[0], c[1], n)
		// Serve only the computed range; anything outside must not be needed.
		ra := &rangeOnly{data: ct, start: start, end: end}
		r, err := NewReader(ra, int64(len(ct)), kek)
		if err != nil {
			t.Fatal(err)
		}
		l := min(c[1], n-c[0])
		p := make([]byte, l)
		if _, err := r.ReadAt(p, c[0]); err != nil && !errors.Is(err, io.EOF) {
			t.Fatalf("range %v: %v", c, err)
		}
		if !bytes.Equal(p, plain[c[0]:c[0]+l]) {
			t.Fatalf("range %v: mismatch", c)
		}
	}
}

func TestDecryptRange(t *testing.T) {
	kek := mustKEK(t)
	n := int64(3*ChunkSize + 100)
	plain := randBytes(t, int(n))
	ct := encrypt(t, kek, plain)
	r, err := NewReader(bytes.NewReader(ct), int64(len(ct)), kek)
	if err != nil {
		t.Fatal(err)
	}
	rng := mrand.New(mrand.NewPCG(5, 6))
	cases := [][2]int64{{0, n}, {0, 0}, {ChunkSize - 1, 2}, {ChunkSize, ChunkSize}, {n - 1, 50}, {n, 10}}
	for range 100 {
		cases = append(cases, [2]int64{rng.Int64N(n), rng.Int64N(2 * ChunkSize)})
	}
	for _, c := range cases {
		start, end := CipherRange(c[0], c[1], n)
		got, err := io.ReadAll(r.DecryptRange(bytes.NewReader(ct[start:end]), c[0], c[1]))
		if err != nil {
			t.Fatalf("range %v: %v", c, err)
		}
		lo, hi := min(c[0], n), min(c[0]+c[1], n)
		if !bytes.Equal(got, plain[lo:hi]) {
			t.Fatalf("range %v: mismatch (got %d bytes)", c, len(got))
		}
	}
	// A short source must error, not return short data.
	start, end := CipherRange(0, n, n)
	if _, err := io.ReadAll(r.DecryptRange(bytes.NewReader(ct[start:end-1]), 0, n)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("short source: %v", err)
	}
	// Tampered chunk inside the range must error.
	mod := bytes.Clone(ct)
	mod[HeaderSize+encChunkSize+5] ^= 1
	if _, err := io.ReadAll(r.DecryptRange(bytes.NewReader(mod[HeaderSize:]), 0, n)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered: %v", err)
	}
}

// rangeOnly serves the header plus [start, end) and fails anything else.
type rangeOnly struct {
	data       []byte
	start, end int64
}

func (r *rangeOnly) ReadAt(p []byte, off int64) (int, error) {
	hdr := off == 0 && int64(len(p)) == HeaderSize
	if !hdr && (off < r.start || off+int64(len(p)) > r.end) {
		return 0, errors.New("read outside CipherRange")
	}
	return copy(p, r.data[off:]), nil
}

func TestPlaintextSizeRejectsNonCanonical(t *testing.T) {
	bad := []int64{
		0, HeaderSize, HeaderSize + TagSize - 1, // too small
		HeaderSize + encChunkSize + 1,       // 1-byte trailing chunk can't hold a tag
		HeaderSize + encChunkSize + TagSize, // empty final chunk after a full one
	}
	for _, c := range bad {
		if _, err := PlaintextSize(c); !errors.Is(err, ErrBadSize) {
			t.Errorf("PlaintextSize(%d) = %v, want ErrBadSize", c, err)
		}
	}
	for n := int64(0); n < 3*ChunkSize+2; n += 997 {
		if got, err := PlaintextSize(CiphertextSize(n)); err != nil || got != n {
			t.Fatalf("round trip %d: %d %v", n, got, err)
		}
	}
}

func decryptAll(ct []byte, kr Keyring) ([]byte, error, []byte, error) {
	var a []byte
	var errA error
	r, err := NewReader(bytes.NewReader(ct), int64(len(ct)), kr)
	if err != nil {
		errA = err
	} else {
		a, errA = io.ReadAll(r)
	}
	b, errB := io.ReadAll(NewStreamReader(bytes.NewReader(ct), kr))
	return a, errA, b, errB
}

func TestTamperingDetected(t *testing.T) {
	kek := mustKEK(t)
	plain := randBytes(t, 3*ChunkSize+500)
	ct := encrypt(t, kek, plain)

	// Flip one bit at a spread of positions across header and body.
	for pos := 0; pos < len(ct); pos += 997 {
		mod := bytes.Clone(ct)
		mod[pos] ^= 0x01
		_, errA, _, errB := decryptAll(mod, kek)
		if errA == nil || errB == nil {
			t.Fatalf("bit flip at %d not detected (reader=%v stream=%v)", pos, errA, errB)
		}
	}

	cases := map[string][]byte{
		"truncate at chunk boundary": ct[:HeaderSize+2*encChunkSize],
		"truncate mid chunk":         ct[:HeaderSize+encChunkSize+100],
		"truncate to header":         ct[:HeaderSize],
		"append bytes":               append(bytes.Clone(ct), make([]byte, 100)...),
		"append a whole chunk":       append(bytes.Clone(ct), ct[HeaderSize:HeaderSize+encChunkSize]...),
		"drop middle chunk": append(bytes.Clone(ct[:HeaderSize+encChunkSize]),
			ct[HeaderSize+2*encChunkSize:]...),
		"swap chunks 0 and 1": func() []byte {
			m := bytes.Clone(ct)
			a := m[HeaderSize : HeaderSize+encChunkSize]
			b := bytes.Clone(m[HeaderSize+encChunkSize : HeaderSize+2*encChunkSize])
			copy(m[HeaderSize+encChunkSize:], a)
			copy(m[HeaderSize:], b)
			return m
		}(),
	}
	for name, mod := range cases {
		_, errA, _, errB := decryptAll(mod, kek)
		if errA == nil || errB == nil {
			t.Errorf("%s: not detected (reader=%v stream=%v)", name, errA, errB)
		}
	}
}

func TestChunkFromAnotherFileRejected(t *testing.T) {
	kek := mustKEK(t)
	a := encrypt(t, kek, randBytes(t, 2*ChunkSize+10))
	b := encrypt(t, kek, randBytes(t, 2*ChunkSize+10))
	mod := bytes.Clone(a)
	copy(mod[HeaderSize:HeaderSize+encChunkSize], b[HeaderSize:HeaderSize+encChunkSize])
	if _, errA, _, errB := decryptAll(mod, kek); errA == nil || errB == nil {
		t.Fatal("chunk from another file accepted")
	}
	// Transplanting a header onto another file's body must fail too.
	mod = append(bytes.Clone(a[:HeaderSize]), b[HeaderSize:]...)
	if _, errA, _, errB := decryptAll(mod, kek); errA == nil || errB == nil {
		t.Fatal("header transplant accepted")
	}
}

func TestWrongAndUnknownKEK(t *testing.T) {
	kek := mustKEK(t)
	ct := encrypt(t, kek, []byte("hello"))
	other := mustKEK(t)
	if _, err := NewReader(bytes.NewReader(ct), int64(len(ct)), other); !errors.Is(err, ErrUnknownKEK) {
		t.Fatalf("got %v, want ErrUnknownKEK", err)
	}
	// Same ID, different key material: unwrap must fail.
	forged := &KEK{ID: kek.ID}
	if _, err := NewReader(bytes.NewReader(ct), int64(len(ct)), forged); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v, want ErrCorrupt", err)
	}
	// A keyring with both keys works (rotation scenario).
	r, err := NewReader(bytes.NewReader(ct), int64(len(ct)), KEKs{other, kek})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(r); string(got) != "hello" {
		t.Fatal("keyring decrypt mismatch")
	}
}

func TestPlainFileRejected(t *testing.T) {
	kek := mustKEK(t)
	plain := randBytes(t, int(CiphertextSize(10)))
	plain[0] = 'P'
	if IsEncrypted(plain) {
		t.Fatal("plain file detected as encrypted")
	}
	if _, err := NewReader(bytes.NewReader(plain), int64(len(plain)), kek); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("got %v", err)
	}
	if _, err := io.ReadAll(NewStreamReader(bytes.NewReader(plain), kek)); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("got %v", err)
	}
	if _, err := io.ReadAll(NewStreamReader(bytes.NewReader([]byte("short")), kek)); !errors.Is(err, ErrNotEncrypted) {
		t.Fatalf("got %v", err)
	}
}

func TestUniquePerFile(t *testing.T) {
	kek := mustKEK(t)
	plain := []byte("same content")
	a, b := encrypt(t, kek, plain), encrypt(t, kek, plain)
	if bytes.Equal(a[HeaderSize:], b[HeaderSize:]) {
		t.Fatal("identical plaintext produced identical ciphertext")
	}
}

func lowArgon2(t *testing.T) Argon2Params {
	t.Helper()
	saved := minArgon2
	minArgon2 = Argon2Params{Time: 1, MemKiB: 8, Threads: 1}
	t.Cleanup(func() { minArgon2 = saved })
	return Argon2Params{Time: 1, MemKiB: 64, Threads: 1}
}

func TestSealKEKPassphrase(t *testing.T) {
	p := lowArgon2(t)
	kek := mustKEK(t)
	blob, err := SealKEKWithPassphrase(kek, []byte("correct horse"), p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenKEKWithPassphrase(blob, []byte("correct horse"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != kek.ID || got.key != kek.key {
		t.Fatal("KEK mismatch after open")
	}
	if _, err := OpenKEKWithPassphrase(blob, []byte("wrong")); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	// Tampering with the stored parameters must fail authentication.
	mod := bytes.Clone(blob)
	mod[8]++ // time
	if _, err := OpenKEKWithPassphrase(mod, []byte("correct horse")); err == nil {
		t.Fatal("tampered params accepted")
	}
	// Parameters below the minimum are refused before running Argon2.
	if _, err := SealKEKWithPassphrase(kek, []byte("x"), Argon2Params{Time: 0, MemKiB: 64, Threads: 1}); !errors.Is(err, ErrWeakArgon2) {
		t.Fatalf("weak params: %v", err)
	}
	if _, err := OpenKEKWithKey(blob, make([]byte, KeySize)); !errors.Is(err, ErrBadSealedKEK) {
		t.Fatalf("mode mismatch: %v", err)
	}
}

func TestSealKEKRawKey(t *testing.T) {
	kek := mustKEK(t)
	wk := randBytes(t, KeySize)
	blob, err := SealKEKWithKey(kek, wk)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenKEKWithKey(blob, wk)
	if err != nil || got.ID != kek.ID || got.key != kek.key {
		t.Fatalf("open: %v", err)
	}
	if _, err := OpenKEKWithKey(blob, randBytes(t, KeySize)); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := OpenKEKWithKey(blob[:len(blob)-1], wk); !errors.Is(err, ErrBadSealedKEK) {
		t.Fatalf("short blob: %v", err)
	}
	if _, err := SealKEKWithKey(kek, wk[:5]); err == nil {
		t.Fatal("short wrap key accepted")
	}
}

func TestDefaultArgon2Valid(t *testing.T) {
	if !DefaultArgon2.valid() {
		t.Fatal("DefaultArgon2 below minimum")
	}
}

func FuzzRoundTrip(f *testing.F) {
	kek := mustKEK(f)
	f.Add([]byte{}, uint16(0))
	f.Add([]byte("hello world"), uint16(3))
	f.Fuzz(func(t *testing.T, seed []byte, repeat uint16) {
		// Repeat the seed to reach multi-chunk sizes cheaply.
		plain := bytes.Repeat(seed, int(repeat%64)+1)
		ct := encrypt(t, kek, plain)
		a, errA, b, errB := decryptAll(ct, kek)
		if errA != nil || errB != nil || !bytes.Equal(a, plain) || !bytes.Equal(b, plain) {
			t.Fatalf("round trip failed: %v %v", errA, errB)
		}
	})
}

func FuzzDecryptGarbage(f *testing.F) {
	kek := mustKEK(f)
	var buf bytes.Buffer
	Encrypt(&buf, bytes.NewReader([]byte("seed")), kek)
	f.Add(buf.Bytes())
	f.Add([]byte("XZD\x01"))
	f.Fuzz(func(t *testing.T, data []byte) {
		// Must never panic, and must never "succeed" on input that isn't
		// a valid file under kek (the only valid inputs are ones we made).
		r, err := NewReader(bytes.NewReader(data), int64(len(data)), kek)
		if err == nil {
			if _, err := io.ReadAll(r); err == nil && !bytes.Equal(data, buf.Bytes()) {
				t.Fatal("garbage decrypted successfully")
			}
		}
		if _, err := io.ReadAll(NewStreamReader(bytes.NewReader(data), kek)); err == nil && !bytes.Equal(data, buf.Bytes()) {
			t.Fatal("garbage decrypted successfully (stream)")
		}
		OpenKEKWithKey(data, make([]byte, KeySize))
	})
}
