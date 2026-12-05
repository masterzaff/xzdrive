package thumb

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func pngOf(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 0, 255})
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func decode(t *testing.T, b []byte) image.Rectangle {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img.Bounds()
}

func TestMakeScales(t *testing.T) {
	out, err := Make(bytes.NewReader(pngOf(400, 100)), 200)
	if err != nil {
		t.Fatal(err)
	}
	if b := decode(t, out); b.Dx() != 200 || b.Dy() != 50 {
		t.Fatalf("size %v", b)
	}
	// Small images aren't upscaled.
	out, _ = Make(bytes.NewReader(pngOf(30, 60)), 200)
	if b := decode(t, out); b.Dx() != 30 || b.Dy() != 60 {
		t.Fatalf("size %v", b)
	}
	if _, err := Make(bytes.NewReader([]byte("not an image")), 200); err != ErrUnsupported {
		t.Fatalf("err = %v", err)
	}
}

// jpegWithOrientation builds a JPEG carrying an EXIF orientation tag.
func jpegWithOrientation(t *testing.T, w, h, o int) []byte {
	var plain bytes.Buffer
	jpeg.Encode(&plain, image.NewRGBA(image.Rect(0, 0, w, h)), nil)
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08")
	tiff = binary.BigEndian.AppendUint16(tiff, 1)           // one entry
	tiff = append(tiff, 0x01, 0x12, 0x00, 0x03, 0, 0, 0, 1) // orientation, SHORT, count 1
	tiff = binary.BigEndian.AppendUint16(tiff, uint16(o))   // value
	tiff = append(tiff, 0, 0, 0, 0, 0, 0)                   // padding + next IFD
	app1 := append([]byte("Exif\x00\x00"), tiff...)
	seg := append([]byte{0xFF, 0xE1}, binary.BigEndian.AppendUint16(nil, uint16(len(app1)+2))...)
	seg = append(seg, app1...)
	b := plain.Bytes()
	return append(append(append([]byte{}, b[:2]...), seg...), b[2:]...)
}

func TestExifRotation(t *testing.T) {
	src := jpegWithOrientation(t, 80, 40, 6)
	if o := exifOrientation(src); o != 6 {
		t.Fatalf("orientation = %d", o)
	}
	out, err := Make(bytes.NewReader(src), 200)
	if err != nil {
		t.Fatal(err)
	}
	if b := decode(t, out); b.Dx() != 40 || b.Dy() != 80 {
		t.Fatalf("rotated size %v", b)
	}
}

func TestSupported(t *testing.T) {
	if !Supported("a/B.JPG") || Supported("x.heic") || Supported("doc.pdf") {
		t.Fatal("Supported")
	}
}
