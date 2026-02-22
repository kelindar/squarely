package bitmap

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
)

type ProcessConfig struct {
	RefImageBytes []byte
	GenImageBytes []byte
	KColors       int
	TargetW       int
	TargetH       int
	PaletteMatch  string // "reference" or "auto"
	Snapper       *Snapper // Optional: if provided, runs Spritefusion pixel snapper
}

// Process runs the full generation post-processing pipeline
func Process(ctx context.Context, cfg ProcessConfig) (*ARGB1555, error) {
	// 1. Infer size from RefImage
	refImg, _, err := image.Decode(bytes.NewReader(cfg.RefImageBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to decode ref image: %w", err)
	}

	targetBounds := refImg.Bounds()
	targetW, targetH := targetBounds.Dx(), targetBounds.Dy()
	if cfg.TargetW > 0 {
		targetW = cfg.TargetW
	}
	if cfg.TargetH > 0 {
		targetH = cfg.TargetH
	}

	// 2. Decode gen image 
	genImg, _, err := image.Decode(bytes.NewReader(cfg.GenImageBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to decode gen image: %w", err)
	}

	// 3. Background Masking (Flood fill from edges)
	// We do this BEFORE snapping and resizing to cleanly remove AI flat backgrounds
	genBounds := genImg.Bounds()
	genRGBA := image.NewRGBA(genBounds)
	draw.Draw(genRGBA, genBounds, genImg, genBounds.Min, draw.Src)
	bgColor := genRGBA.At(0, 0)
	maskBackground(genRGBA, bgColor)

	var processImg image.Image = genRGBA

	// 4. Pixel Snapping (Wazero)
	if cfg.Snapper != nil {
		var buf bytes.Buffer
		if err := png.Encode(&buf, genRGBA); err != nil {
			return nil, fmt.Errorf("failed encoding masked image for snapper: %w", err)
		}

		kColors := cfg.KColors
		if kColors <= 0 {
			kColors = 16
		}

		snappedBytes, err := cfg.Snapper.Process(ctx, buf.Bytes(), kColors)
		if err != nil {
			return nil, fmt.Errorf("snapper processing failed: %w", err)
		}

		snappedImg, _, err := image.Decode(bytes.NewReader(snappedBytes))
		if err != nil {
			return nil, fmt.Errorf("failed decoding snapper output: %w", err)
		}
		processImg = snappedImg
	}

	// 5. Downsampling / Resizing & Cropping to Ref dimensions
	scaledImg := image.NewRGBA(image.Rect(0, 0, targetW, targetH))
	
	// Fit to target bounds uniformly
	procBounds := processImg.Bounds()
	scaleX := float64(targetW) / float64(procBounds.Dx())
	scaleY := float64(targetH) / float64(procBounds.Dy())
	
	scale := scaleX
	if scaleY < scaleX {
		scale = scaleY
	}
	
	newW := int(float64(procBounds.Dx()) * scale)
	newH := int(float64(procBounds.Dy()) * scale)
	offsetX := (targetW - newW) / 2
	offsetY := (targetH - newH) / 2
	
	destRect := image.Rect(offsetX, offsetY, offsetX+newW, offsetY+newH)

	// Since it's pixel art, use NearestNeighbor to avoid edge blurring and semi-transparency interpolation
	draw.NearestNeighbor.Scale(scaledImg, destRect, processImg, procBounds, draw.Over, nil)

	// 6. Final Palette Match + UO ARGB1555 Quantization
	var refPalette []color.RGBA
	if cfg.PaletteMatch == "reference" || cfg.PaletteMatch == "" {
		refPalette = extractPalette(refImg)
	}
	finalImg := NewARGB1555(image.Rect(0, 0, targetW, targetH))

	for y := 0; y < targetH; y++ {
		for x := 0; x < targetW; x++ {
			c := scaledImg.At(x, y)
			r, g, b, a := c.RGBA()

			// a is 0-65535 when returned from RGBA()
			if a < 32768 {
				// Transparent pixel -> strict 0 ARGB
				finalImg.Set(x, y, ARGB1555Color(0))
				continue
			}

			// Core 8-bit channels for UO black fix
			r8 := uint8(r >> 8)
			g8 := uint8(g >> 8)
			b8 := uint8(b >> 8)

			if len(refPalette) > 0 {
				snapped := snapToExactPalette(r8, g8, b8, refPalette)
				r8, g8, b8 = snapped.R, snapped.G, snapped.B
			} else {
				// Pure black correction
				if r8 == 0 && g8 == 0 && b8 == 0 {
					r8, g8, b8 = 8, 8, 8 // slight bump
				}
			}

			fixedColor := color.RGBA{R: r8, G: g8, B: b8, A: 255}
			
			// Map and save to destination
			mappedColor := ARGB1555Model.Convert(fixedColor).(ARGB1555Color)
			
			// Failsafe against transparent blacks in 15-bit color
			if mappedColor == 0 || mappedColor == 0x8000 {
				mappedColor = 0x8000 | (1 << 10) | (1 << 5) | 1 // almost black dark gray
			}

			offset := finalImg.PixOffset(x, y)
			finalImg.Pix[offset] = byte(mappedColor)
			finalImg.Pix[offset+1] = byte(mappedColor >> 8)
		}
	}

	return finalImg, nil
}

// maskBackground replaces all pixels closely matching bgColor with transparency (to remove "islands")
func maskBackground(img *image.RGBA, bgColor color.Color) {
	bounds := img.Bounds()
	b_r, b_g, b_b, _ := bgColor.RGBA()

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := img.At(x, y)
			r, g, b, _ := c.RGBA()
			dr := int(r) - int(b_r)
			dg := int(g) - int(b_g)
			db := int(b) - int(b_b)
			
			// If it's very close to the background color, wipe it
			if (abs16(dr) + abs16(dg) + abs16(db)) < 15000 { // allow slight artifacts
				img.Set(x, y, color.RGBA{0, 0, 0, 0})
			}
		}
	}
}

func abs16(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// extractPalette gets all opaque ARGB1555 mapped colors used in the image
func extractPalette(img image.Image) []color.RGBA {
	bounds := img.Bounds()
	paletteMap := make(map[color.RGBA]bool)
	var palette []color.RGBA

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := img.At(x, y)
			r, g, b, a := c.RGBA()
			if a >= 32768 {
				r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(b>>8)
				
				if r8 == 0 && g8 == 0 && b8 == 0 {
					r8, g8, b8 = 8, 8, 8 
				}
				
				fixed := color.RGBA{R: r8, G: g8, B: b8, A: 255}
				mappedColor := ARGB1555Model.Convert(fixed).(ARGB1555Color)
				
				if mappedColor == 0 || mappedColor == 0x8000 {
					mappedColor = 0x8000 | (1 << 10) | (1 << 5) | 1
				}

				mc := mappedColor
				fb := uint8((mc & 0x1F) << 3)
				fg := uint8(((mc >> 5) & 0x1F) << 3)
				fr := uint8(((mc >> 10) & 0x1F) << 3)
				
				col := color.RGBA{R: fr, G: fg, B: fb, A: 255}

				if !paletteMap[col] {
					paletteMap[col] = true
					palette = append(palette, col)
				}
			}
		}
	}
	return palette
}

// snapToExactPalette finds the nearest color by Euclidean distance in the provided palette
func snapToExactPalette(r8, g8, b8 uint8, palette []color.RGBA) color.RGBA {
	if len(palette) == 0 {
		return color.RGBA{R: r8, G: g8, B: b8, A: 255}
	}
	var best color.RGBA
	bestDist := int(1 << 30)
	for _, p := range palette {
		dr := int(r8) - int(p.R)
		dg := int(g8) - int(p.G)
		db := int(b8) - int(p.B)
		dist := dr*dr + dg*dg + db*db
		if dist < bestDist {
			bestDist = dist
			best = p
		}
	}
	return best
}
