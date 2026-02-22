package bitmap

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestProcess(t *testing.T) {
	ctx := context.Background()

	// 1. Create a dummy reference image 44x44
	refImg := image.NewRGBA(image.Rect(0, 0, 44, 44))
	var refBuf bytes.Buffer
	if err := png.Encode(&refBuf, refImg); err != nil {
		t.Fatalf("failed to encode ref: %v", err)
	}

	// 2. Create a dummy generation image 256x256
	genImg := image.NewRGBA(image.Rect(0, 0, 256, 256))
	// Fill with neon pink background
	pink := color.RGBA{R: 255, G: 70, B: 162, A: 255}
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			genImg.Set(x, y, pink)
		}
	}
	// Draw a black square in middle
	for y := 100; y < 156; y++ {
		for x := 100; x < 156; x++ {
			genImg.Set(x, y, color.Black)
		}
	}

	var genBuf bytes.Buffer
	if err := png.Encode(&genBuf, genImg); err != nil {
		t.Fatalf("failed to encode gen: %v", err)
	}

	// 3. Process
	cfg := ProcessConfig{
		RefImageBytes: refBuf.Bytes(),
		GenImageBytes: genBuf.Bytes(),
		KColors:       8,
	}

	out, err := Process(ctx, cfg)
	if err != nil {
		t.Fatalf("Process failed: %v", err)
	}

	// 4. Verify output size
	if out.Bounds().Dx() != 44 || out.Bounds().Dy() != 44 {
		t.Errorf("Expected 44x44, got %dx%d", out.Bounds().Dx(), out.Bounds().Dy())
	}

	// 5. Verify background transparency
	// Since original was white background, white should be flood-filled out from 0,0
	bgPix := out.At(0, 0).(ARGB1555Color)
	if bgPix != 0 {
		t.Errorf("Expected background pixel to be transparent (0), got 0x%04X", bgPix)
	}

	// 6. Verify black square mapping
	// The middle pixel 22,22 should be exactly where the black square is scaled down to
	midPix := out.At(22, 22).(ARGB1555Color)
	r, g, b, a := midPix.RGBA()
	if a == 0 {
		t.Errorf("Expected middle pixel to be opaque")
	}

	// Black should be slightly bumped to prevent being 0
	if r == 0 && g == 0 && b == 0 {
		t.Errorf("Expected black pixel to be bumped from true black, but was 0,0,0")
	}
}
