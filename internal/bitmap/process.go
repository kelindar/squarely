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
	PaletteMatch  string   // "reference" or "auto"
	Snapper       *Snapper // Optional: if provided, runs Spritefusion pixel snapper
}

// Filter defines an image transformation step
type Filter interface {
	Apply(ctx context.Context, img image.Image) (image.Image, error)
}

// Pipeline runs a sequence of filters
type Pipeline struct {
	Filters []Filter
}

// Execute runs all filters in the pipeline in sequence
func (p *Pipeline) Execute(ctx context.Context, img image.Image) (image.Image, error) {
	var err error
	current := img
	for _, f := range p.Filters {
		current, err = f.Apply(ctx, current)
		if err != nil {
			return nil, err
		}
	}
	return current, nil
}

// Process runs the full generation post-processing pipeline
func Process(ctx context.Context, cfg ProcessConfig) (*ARGB1555, error) {
	// 1. Infer size from RefImage
	refImg, _, err := image.Decode(bytes.NewReader(cfg.RefImageBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to decode ref image: %w", err)
	}

	targetW, targetH := refImg.Bounds().Dx(), refImg.Bounds().Dy()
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

	// 3. Build Pipeline
	pipeline := Pipeline{Filters: []Filter{}}

	// Masking Filter
	pipeline.Filters = append(pipeline.Filters, &MaskFilter{})

	// Snapper Filter
	if cfg.Snapper != nil {
		kColors := cfg.KColors
		if kColors <= 0 {
			kColors = 16
		}
		pipeline.Filters = append(pipeline.Filters, &SnapperFilter{
			Snapper: cfg.Snapper,
			KColors: kColors,
		})
	}

	// Resizing Filter
	pipeline.Filters = append(pipeline.Filters, &ResizeFilter{
		TargetW: targetW,
		TargetH: targetH,
	})

	// Palette Match Filter
	var refPalette []color.RGBA
	if cfg.PaletteMatch == "reference" || cfg.PaletteMatch == "" {
		refPalette = extractPalette(refImg)
	}
	pipeline.Filters = append(pipeline.Filters, &PaletteFilter{
		Palette: refPalette,
		TargetW: targetW,
		TargetH: targetH,
	})

	// 4. Execute Pipeline
	finalImg, err := pipeline.Execute(ctx, genImg)
	if err != nil {
		return nil, err
	}

	res, ok := finalImg.(*ARGB1555)
	if !ok {
		return nil, fmt.Errorf("pipeline did not return ARGB1555")
	}

	return res, nil
}

// MaskFilter replaces neon pink with transparency
type MaskFilter struct{}

func (f *MaskFilter) Apply(ctx context.Context, img image.Image) (image.Image, error) {
	bounds := img.Bounds()
	genRGBA := image.NewRGBA(bounds)
	draw.Draw(genRGBA, bounds, img, bounds.Min, draw.Src)
	maskBackground(genRGBA)
	return genRGBA, nil
}

// maskBackground replaces neon pink with transparency
func maskBackground(img *image.RGBA) {
	bounds := img.Bounds()
	// #FF46A2 in 8-bit is 255, 70, 162
	b_r, b_g, b_b := 255, 70, 162

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			c := img.At(x, y)
			r, g, b, _ := c.RGBA()
			r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)

			dr := r8 - b_r
			dg := g8 - b_g
			db := b8 - b_b

			// Widen threshold to 180 to catch #FC4C4C (distance 95) and other AI pink variations
			if (abs16(dr) + abs16(dg) + abs16(db)) < 180 {
				img.Set(x, y, color.RGBA{0, 0, 0, 0})
			}
		}
	}
}

type SnapperFilter struct {
	Snapper *Snapper
	KColors int
}

func (f *SnapperFilter) Apply(ctx context.Context, img image.Image) (image.Image, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("failed encoding masked image for snapper: %w", err)
	}

	snappedBytes, err := f.Snapper.Process(ctx, buf.Bytes(), f.KColors)
	if err != nil {
		return nil, fmt.Errorf("snapper processing failed: %w", err)
	}

	snappedImg, _, err := image.Decode(bytes.NewReader(snappedBytes))
	if err != nil {
		return nil, fmt.Errorf("failed decoding snapper output: %w", err)
	}
	return snappedImg, nil
}

// ResizeFilter scales and centers the image into the target dimensions
type ResizeFilter struct {
	TargetW int
	TargetH int
}

func (f *ResizeFilter) Apply(ctx context.Context, img image.Image) (image.Image, error) {
	scaledImg := image.NewRGBA(image.Rect(0, 0, f.TargetW, f.TargetH))
	procBounds := img.Bounds()
	scaleX := float64(f.TargetW) / float64(procBounds.Dx())
	scaleY := float64(f.TargetH) / float64(procBounds.Dy())

	scale := scaleX
	if scaleY < scaleX {
		scale = scaleY
	}

	newW := int(float64(procBounds.Dx()) * scale)
	newH := int(float64(procBounds.Dy()) * scale)
	offsetX := (f.TargetW - newW) / 2
	offsetY := (f.TargetH - newH) / 2

	destRect := image.Rect(offsetX, offsetY, offsetX+newW, offsetY+newH)
	draw.NearestNeighbor.Scale(scaledImg, destRect, img, procBounds, draw.Over, nil)
	return scaledImg, nil
}

// PaletteFilter converts the image to UO ARGB1555 and matches the reference palette
type PaletteFilter struct {
	Palette []color.RGBA
	TargetW int
	TargetH int
}

func (f *PaletteFilter) Apply(ctx context.Context, img image.Image) (image.Image, error) {
	finalImg := NewARGB1555(image.Rect(0, 0, f.TargetW, f.TargetH))

	for y := 0; y < f.TargetH; y++ {
		for x := 0; x < f.TargetW; x++ {
			c := img.At(x, y)
			r, g, b, a := c.RGBA()

			if a < 32768 {
				finalImg.Set(x, y, ARGB1555Color(0))
				continue
			}

			r8, g8, b8 := uint8(r>>8), uint8(g>>8), uint8(b>>8)

			if len(f.Palette) > 0 {
				snapped := snapToExactPalette(r8, g8, b8, f.Palette)
				r8, g8, b8 = snapped.R, snapped.G, snapped.B
			} else {
				if r8 < 16 && g8 < 16 && b8 < 16 {
					r8, g8, b8 = 16, 16, 16
				}
			}

			fixedColor := color.RGBA{R: r8, G: g8, B: b8, A: 255}
			mappedColor := ARGB1555Model.Convert(fixedColor).(ARGB1555Color)

			if mappedColor == 0 || mappedColor == 0x8000 {
				mappedColor = 0x8000 | (1 << 10) | (1 << 5) | 1
			}

			offset := finalImg.PixOffset(x, y)
			finalImg.Pix[offset] = byte(mappedColor)
			finalImg.Pix[offset+1] = byte(mappedColor >> 8)
		}
	}

	return finalImg, nil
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

				if r8 < 16 && g8 < 16 && b8 < 16 {
					r8, g8, b8 = 16, 16, 16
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
