package util

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestValidateImageAcceptsPNGAndReportsDimensions(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3, 5))
	for x := 0; x < 3; x++ {
		for y := 0; y < 5; y++ {
			img.Set(x, y, color.RGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	info, err := ValidateImage(buf.Bytes())
	if err != nil {
		t.Fatalf("ValidateImage: %v", err)
	}
	if info.MIME != "image/png" || info.Ext != ".png" || info.Width != 3 || info.Height != 5 {
		t.Fatalf("unexpected image info: %+v", info)
	}
}

func TestValidateImageRejectsForgedOrUnsupportedFiles(t *testing.T) {
	cases := [][]byte{
		[]byte("not an image at all"),
		[]byte("\x89PNG\r\n\x1a\n"),
		[]byte("GIF89a"),
		[]byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"),
	}
	for i, data := range cases {
		if _, err := ValidateImage(data); err == nil {
			t.Fatalf("case %d unexpectedly accepted", i)
		}
	}
}
