package handlers

import (
	"bytes"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Limit decoded pixels separately from the wire byte limit. A small
// compressed file can still expand into a large allocation.
const maxCoverInputPixels = 16 << 20

func normalizeMislabeledCover(body []byte) ([]byte, string) {
	detected := http.DetectContentType(body)
	switch detected {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return nil, ""
	}

	config, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || config.Width <= 0 || config.Height <= 0 ||
		config.Width > maxCoverInputPixels/config.Height {
		return nil, ""
	}
	original, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, ""
	}

	// Store only a newly encoded raster, with bounded dimensions. Use PNG
	// for sources that can contain transparency and preserve JPEG as JPEG.
	w, h := original.Bounds().Dx(), original.Bounds().Dy()
	scale := math.Min(1, coverMaxDimension/float64(max(w, h)))
	width := max(1, int(math.Round(float64(w)*scale)))
	height := max(1, int(math.Round(float64(h)*scale)))
	cover := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(cover, cover.Bounds(), original, original.Bounds(), draw.Src, nil)

	var output bytes.Buffer
	if detected == "image/jpeg" {
		if err := jpeg.Encode(&output, cover, &jpeg.Options{Quality: 85}); err != nil {
			return nil, ""
		}
		return output.Bytes(), "image/jpeg"
	}
	if err := png.Encode(&output, cover); err != nil {
		return nil, ""
	}
	return output.Bytes(), "image/png"
}
