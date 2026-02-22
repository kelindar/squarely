package bitmap

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestSnapper(t *testing.T) {
	ctx := context.Background()

	// Initialize Snapper
	s, err := NewSnapper(ctx)
	if err != nil {
		t.Fatalf("failed to initialize snapper: %v", err)
	}
	defer s.Close(ctx)

	// Create a tiny 4x4 image
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("failed to encode test image: %v", err)
	}

	// Process image
	outBytes, err := s.Process(ctx, buf.Bytes(), 2)
	if err != nil {
		t.Fatalf("failed to process image: %v", err)
	}

	// Decode result
	outImg, err := png.Decode(bytes.NewReader(outBytes))
	if err != nil {
		t.Fatalf("failed to decode output image: %v", err)
	}

	if outImg.Bounds().Dx() != 4 || outImg.Bounds().Dy() != 4 {
		t.Errorf("expected 4x4 image, got %dx%d", outImg.Bounds().Dx(), outImg.Bounds().Dy())
	}
}
