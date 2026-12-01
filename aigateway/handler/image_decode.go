package handler

import (
	"bytes"
	"fmt"
	"image"

	// Register the decoders accepted by /v1/ocr so image.DecodeConfig can read
	// the header of every allowed content type. They only serve the EasyOCR
	// resolution path; PaddleX / PaddleX-VL requests never decode images.
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// imageResolution reads only the image header and returns the stored pixel
// size. It never decodes pixels. Errors are for the caller to log as a warning:
// a failure must not reject the request, because the runtime may accept images
// that the Go decoders do not (for example JPEG-compressed TIFF).
//
// It is a variable so tests can assert which adapters trigger header decoding
// (the EasyOCR branch only); production code must not replace it.
var imageResolution = func(data []byte) (int, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, fmt.Errorf("invalid image size %dx%d", cfg.Width, cfg.Height)
	}
	return cfg.Width, cfg.Height, nil
}
