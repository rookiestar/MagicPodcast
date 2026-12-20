package handlers

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"

	"golang.org/x/image/draw"
)

const (
	collageWidth = 204
	collageGap   = 6
)

var (
	collageBackground = color.NRGBA{R: 248, G: 245, B: 237, A: 255}
	collageBlankCell  = color.NRGBA{R: 226, G: 232, B: 240, A: 255}
)

func collageCells(count int) []image.Rectangle {
	const half = (collageWidth - collageGap) / 2
	const next = half + collageGap
	switch count {
	case 1:
		return []image.Rectangle{image.Rect(0, 0, collageWidth, collageWidth)}
	case 2:
		return []image.Rectangle{image.Rect(0, 0, half, collageWidth), image.Rect(next, 0, collageWidth, collageWidth)}
	case 3:
		return []image.Rectangle{image.Rect(0, 0, half, collageWidth), image.Rect(next, 0, collageWidth, half), image.Rect(next, next, collageWidth, collageWidth)}
	default:
		return []image.Rectangle{image.Rect(0, 0, half, half), image.Rect(next, 0, collageWidth, half),
			image.Rect(0, next, half, collageWidth), image.Rect(next, next, collageWidth, collageWidth)}
	}
}

func (h *ImageHandler) collageSource(ctx context.Context, source string) image.Image {
	target, err := validatePublicCoverURL(source)
	if err != nil {
		return nil
	}
	fallback := target
	cacheKey := "collage:" + target.String()
	if thumbnail := xiaoyuzhouCoverThumbnail(target); thumbnail != nil {
		target = thumbnail
	} else {
		fallback = nil
	}
	entry, failure, transport, _ := h.readRemoteImage(ctx, target, h.coverClient, cacheKey, fallback,
		"image/webp,image/jpeg,image/png,image/gif")
	if failure != nil || transport {
		return nil
	}
	// Do not keep a malformed response in the shared cache if its signature
	// passed sniffing but the actual raster could not be decoded.
	config, _, err := image.DecodeConfig(bytes.NewReader(entry.body))
	if err == nil && config.Width > 0 && config.Height > 0 && config.Width <= maxCoverInputPixels/config.Height {
		if source, _, err := image.Decode(bytes.NewReader(entry.body)); err == nil {
			return source
		}
	}
	h.cache.remove(cacheKey)
	return nil
}

func centerCrop(src image.Rectangle, dst image.Rectangle) image.Rectangle {
	width := min(src.Dx(), max(1, src.Dy()*dst.Dx()/dst.Dy()))
	height := min(src.Dy(), max(1, src.Dx()*dst.Dy()/dst.Dx()))
	x := src.Min.X + (src.Dx()-width)/2
	y := src.Min.Y + (src.Dy()-height)/2
	return image.Rect(x, y, x+width, y+height)
}

func (h *ImageHandler) renderCollectionCollage(ctx context.Context, sources []string) ([]byte, []string, bool) {
	canvas := image.NewRGBA(image.Rect(0, 0, collageWidth, collageWidth))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(collageBackground), image.Point{}, draw.Src)
	cells := collageCells(len(sources))
	drawn := 0
	colors := make([]string, len(cells))
	for i, source := range sources {
		cell := cells[i]
		draw.Draw(canvas, cell, image.NewUniform(collageBlankCell), image.Point{}, draw.Src)
		sourceCtx, cancel := context.WithTimeout(ctx, collageSourceBudget)
		original := h.collageSource(sourceCtx, source)
		cancel()
		if original == nil {
			continue
		}
		draw.CatmullRom.Scale(canvas, cell, original, centerCrop(original.Bounds(), cell), draw.Over, nil)
		colors[i] = collageCellColor(canvas, cell)
		drawn++
	}
	if drawn == 0 {
		return nil, nil, false
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 84}); err != nil {
		return nil, nil, false
	}
	return out.Bytes(), colors, drawn == len(sources)
}

// Sample the rendered crop so the preview corresponds to the visible cell
// rather than any border or framing cropped out of the source.
func collageCellColor(img *image.RGBA, cell image.Rectangle) string {
	var red, green, blue uint32
	const samples = 8
	for y := range samples {
		for x := range samples {
			pixel := img.RGBAAt(cell.Min.X+(2*x+1)*cell.Dx()/(2*samples),
				cell.Min.Y+(2*y+1)*cell.Dy()/(2*samples))
			red += uint32(pixel.R)
			green += uint32(pixel.G)
			blue += uint32(pixel.B)
		}
	}
	return fmt.Sprintf("#%02x%02x%02x", red/(samples*samples), green/(samples*samples), blue/(samples*samples))
}
