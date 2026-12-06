package handlers

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoredCoverRepairsOnlyDecodableRasterWithBoundedPixels(t *testing.T) {
	var imageBytes bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(1, 1, color.NRGBA{R: 120, G: 60, B: 30, A: 127})
	require.NoError(t, png.Encode(&imageBytes, img))

	oversized := bytes.Clone(imageBytes.Bytes())
	// Create a valid PNG header that advertises dimensions above the pixel limit.
	binary.BigEndian.PutUint32(oversized[16:20], maxCoverInputPixels+1)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	largeConfig, err := png.DecodeConfig(bytes.NewReader(oversized))
	require.NoError(t, err)
	require.Greater(t, largeConfig.Width*largeConfig.Height, maxCoverInputPixels)

	target, err := url.Parse("https://image.xyzcdn.net/cover.jpg")
	require.NoError(t, err)
	for _, test := range []struct {
		name      string
		body      []byte
		canRepair bool
	}{
		{"mislabeled PNG", append(bytes.Clone(imageBytes.Bytes()), []byte("discard this trailing data")...), true},
		{"HTML", []byte("<html>not an image</html>"), false},
		{"truncated PNG", imageBytes.Bytes()[:40], false},
		{"oversized PNG", oversized, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := NewImageHandler()
			transport := imageRoundTripper(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(test.body)),
					Header:        http.Header{"Content-Type": []string{"image/jpeg"}},
					Body:          io.NopCloser(bytes.NewReader(test.body)),
				}, nil
			})
			h.coverClient.Transport = transport
			h.httpClient.Transport = transport

			entry, failure, transportFailed := h.fetchImage(context.Background(), h.coverClient, target)
			require.False(t, transportFailed)
			if test.canRepair {
				require.Nil(t, failure)
				require.Equal(t, "image/png", entry.contentType)
				require.NotContains(t, string(entry.body), "discard this trailing data")
				got, err := png.Decode(bytes.NewReader(entry.body))
				require.NoError(t, err)
				require.Equal(t, img.Bounds(), got.Bounds())
				require.Equal(t, img.At(1, 1), got.At(1, 1))
			} else {
				require.NotNil(t, failure)
				require.Equal(t, "IMAGE_BODY_MISMATCH", failure.code)
			}

			_, legacyFailure, _ := h.fetchImage(context.Background(), h.httpClient, target)
			require.NotNil(t, legacyFailure)
			require.Equal(t, "IMAGE_BODY_MISMATCH", legacyFailure.code)
		})
	}
}
