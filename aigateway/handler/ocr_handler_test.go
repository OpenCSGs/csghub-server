package handler

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/component/adapter/ocr"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

func TestSetOCRResolution(t *testing.T) {
	original := imageResolution
	defer func() { imageResolution = original }()

	t.Run("easyocr image records resolution", func(t *testing.T) {
		calls := 0
		imageResolution = func([]byte) (int, int, error) {
			calls++
			return 640, 480, nil
		}

		counter := token.NewOCRUsageCounter()
		setOCRResolution(t.Context(), counter, ocr.NewEasyOCRAdapter(), ocr.FileTypeImage, []byte("image"))

		assert.Equal(t, 1, calls)
		counter.OCRResponse(&types.OCRResponse{})
		usage, err := counter.Usage(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "640x480", usage.Resolution)
	})

	t.Run("paddle adapters never decode", func(t *testing.T) {
		for _, adapter := range []ocr.Adapter{ocr.NewPaddleXAdapter(), ocr.NewPaddleXVLAdapter()} {
			calls := 0
			imageResolution = func([]byte) (int, int, error) {
				calls++
				return 640, 480, nil
			}

			counter := token.NewOCRUsageCounter()
			setOCRResolution(t.Context(), counter, adapter, ocr.FileTypeImage, []byte("image"))

			assert.Zero(t, calls, adapter.Name())
			counter.OCRResponse(&types.OCRResponse{})
			usage, err := counter.Usage(t.Context())
			require.NoError(t, err)
			assert.Empty(t, usage.Resolution)
		}
	})

	t.Run("easyocr pdf never decodes", func(t *testing.T) {
		calls := 0
		imageResolution = func([]byte) (int, int, error) {
			calls++
			return 640, 480, nil
		}

		counter := token.NewOCRUsageCounter()
		setOCRResolution(t.Context(), counter, ocr.NewEasyOCRAdapter(), ocr.FileTypePDF, []byte("%PDF"))

		assert.Zero(t, calls)
		counter.OCRResponse(&types.OCRResponse{})
		usage, err := counter.Usage(t.Context())
		require.NoError(t, err)
		assert.Empty(t, usage.Resolution)
	})

	t.Run("header failure leaves resolution empty", func(t *testing.T) {
		imageResolution = func([]byte) (int, int, error) {
			return 0, 0, errors.New("unknown format")
		}

		counter := token.NewOCRUsageCounter()
		setOCRResolution(t.Context(), counter, ocr.NewEasyOCRAdapter(), ocr.FileTypeImage, []byte("image"))

		counter.OCRResponse(&types.OCRResponse{})
		usage, err := counter.Usage(t.Context())
		require.NoError(t, err)
		assert.Empty(t, usage.Resolution)
	})

	t.Run("nil counter or adapter is a no-op", func(t *testing.T) {
		calls := 0
		imageResolution = func([]byte) (int, int, error) {
			calls++
			return 640, 480, nil
		}

		setOCRResolution(t.Context(), nil, ocr.NewEasyOCRAdapter(), ocr.FileTypeImage, []byte("image"))
		setOCRResolution(t.Context(), token.NewOCRUsageCounter(), nil, ocr.FileTypeImage, []byte("image"))

		assert.Zero(t, calls)
	})
}

func TestOCRBuildErrorStatus(t *testing.T) {
	t.Run("unsupported option is a client error", func(t *testing.T) {
		err := fmt.Errorf("lang: %w", ocr.ErrUnsupportedOption)
		assert.Equal(t, http.StatusBadRequest, ocrBuildErrorStatus(err))
	})

	t.Run("easyocr empty upload is a client error", func(t *testing.T) {
		_, _, err := ocr.NewEasyOCRAdapter().BuildUpstreamRequest(&ocr.UpstreamInput{FileType: ocr.FileTypeImage})
		require.Error(t, err)
		assert.Equal(t, http.StatusBadRequest, ocrBuildErrorStatus(err))
	})

	t.Run("paddle empty upload keeps its historical 500", func(t *testing.T) {
		for _, adapter := range []ocr.Adapter{ocr.NewPaddleXAdapter(), ocr.NewPaddleXVLAdapter()} {
			_, _, err := adapter.BuildUpstreamRequest(&ocr.UpstreamInput{FileType: ocr.FileTypeImage})
			require.Error(t, err)
			assert.Equal(t, http.StatusInternalServerError, ocrBuildErrorStatus(err), adapter.Name())
		}
	})
}
