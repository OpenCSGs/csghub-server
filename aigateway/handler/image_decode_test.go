package handler

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func testImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for x := 0; x < 32; x++ {
		for y := 0; y < 16; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	return img
}

func TestImageResolution(t *testing.T) {
	img := testImage()

	encoders := map[string]func(*bytes.Buffer) error{
		"png":  func(buf *bytes.Buffer) error { return png.Encode(buf, img) },
		"jpeg": func(buf *bytes.Buffer) error { return jpeg.Encode(buf, img, nil) },
		"bmp":  func(buf *bytes.Buffer) error { return bmp.Encode(buf, img) },
		"tiff": func(buf *bytes.Buffer) error { return tiff.Encode(buf, img, nil) },
	}

	for name, encode := range encoders {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, encode(&buf))

			width, height, err := imageResolution(buf.Bytes())
			require.NoError(t, err)
			assert.Equal(t, 32, width)
			assert.Equal(t, 16, height)
		})
	}
}

// 1x1 lossy WebP. x/image/webp has no encoder, so the bytes are embedded.
const testWebPBase64 = "UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA="

func TestImageResolutionWebP(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString(testWebPBase64)
	require.NoError(t, err)

	width, height, err := imageResolution(data)
	require.NoError(t, err)
	assert.Equal(t, 1, width)
	assert.Equal(t, 1, height)
}

func TestImageResolutionRejectsInvalidData(t *testing.T) {
	_, _, err := imageResolution([]byte("not an image"))
	require.Error(t, err)

	// Truncated PNG header.
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, testImage()))
	_, _, err = imageResolution(buf.Bytes()[:20])
	require.Error(t, err)

	_, _, err = imageResolution(nil)
	require.Error(t, err)
}
