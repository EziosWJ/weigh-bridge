package wecomnotify

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func testPNG(t *testing.T, width, height int, fill color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testJPEG(t *testing.T, width, height int, quality int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNormalizeImageDataKeepsSmallPNG(t *testing.T) {
	data := testPNG(t, 16, 10, color.White)
	out, err := normalizeImageData(data, normalizeOptions{maxSide: photoMaxSide, maxPixels: photoMaxPixels})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.data, data) {
		t.Fatal("small valid PNG should be passed through unchanged")
	}
	if out.contentType != "image/png" || out.ext != "png" || out.width != 16 || out.height != 10 {
		t.Fatalf("normalized = %+v", out)
	}
	if len(out.sha256) != 64 {
		t.Fatalf("sha256 = %q", out.sha256)
	}
}

func TestNormalizeImageDataResizesOversizedJPEG(t *testing.T) {
	data := testJPEG(t, 1200, 600, 95)
	out, err := normalizeImageData(data, normalizeOptions{maxSide: 400, maxPixels: 400 * 400})
	if err != nil {
		t.Fatal(err)
	}
	if out.contentType != "image/jpeg" || out.ext != "jpg" {
		t.Fatalf("normalized type = %s/%s", out.contentType, out.ext)
	}
	if out.width > 400 || out.height > 400 || out.width != 400 || out.height != 200 {
		t.Fatalf("resized = %dx%d", out.width, out.height)
	}
	if len(out.data) > MaxMediaBytes {
		t.Fatalf("normalized size = %d", len(out.data))
	}
}

func TestNormalizeImageDataRequirePNGConvertsJPEG(t *testing.T) {
	data := testJPEG(t, 64, 32, 80)
	out, err := normalizeImageData(data, normalizeOptions{requirePNG: true, maxSide: 2000, maxPixels: 4000000})
	if err != nil {
		t.Fatal(err)
	}
	if out.contentType != "image/png" || out.ext != "png" {
		t.Fatalf("converted type = %s/%s", out.contentType, out.ext)
	}
	if _, err := png.Decode(bytes.NewReader(out.data)); err != nil {
		t.Fatalf("converted data is not PNG: %v", err)
	}
}

func TestNormalizeImageDataRejectsInvalidInput(t *testing.T) {
	if _, err := normalizeImageData(nil, normalizeOptions{}); err == nil {
		t.Fatal("empty data must fail")
	}
	if _, err := normalizeImageData([]byte("not an image"), normalizeOptions{}); err == nil {
		t.Fatal("non-image data must fail")
	}
	// A valid PNG header with truncated pixel data must be rejected.
	valid := testPNG(t, 8, 8, color.Black)
	if _, err := normalizeImageData(valid[:len(valid)/2], normalizeOptions{}); err == nil {
		t.Fatal("truncated image must fail")
	}
	// Too large dimensions are rejected before decoding.
	hugeHeader := valid[:24]
	hugeHeader[16], hugeHeader[17], hugeHeader[18], hugeHeader[19] = 0xff, 0xff, 0xff, 0xff
	if _, err := normalizeImageData(hugeHeader, normalizeOptions{}); err == nil {
		t.Fatal("oversized dimensions must fail")
	}
}
