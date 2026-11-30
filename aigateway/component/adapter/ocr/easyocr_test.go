package ocr

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/types"
)

func easyOCRTestModel(runtimeFramework, task string) *types.Model {
	return &types.Model{
		BaseModel:         types.BaseModel{Task: task},
		InternalModelInfo: types.InternalModelInfo{RuntimeFramework: runtimeFramework},
	}
}

func TestEasyOCRAdapter_CanHandle(t *testing.T) {
	adapter := NewEasyOCRAdapter()

	assert.True(t, adapter.CanHandle(easyOCRTestModel("easyocr", "")))
	assert.True(t, adapter.CanHandle(easyOCRTestModel(" EasyOCR ", "")))
	assert.False(t, adapter.CanHandle(easyOCRTestModel("paddleocr", "")))
	assert.False(t, adapter.CanHandle(nil))

	// A PaddleOCR model that carries the OCR task must not be stolen.
	assert.False(t, adapter.CanHandle(easyOCRTestModel("paddleocr", "optical-character-recognition")))
}

func TestEasyOCRAdapter_SupportsFileType(t *testing.T) {
	adapter := NewEasyOCRAdapter()

	assert.True(t, adapter.SupportsFileType(FileTypeImage))
	assert.False(t, adapter.SupportsFileType(FileTypePDF))
}

func TestEasyOCRAdapter_EndpointPath(t *testing.T) {
	assert.Equal(t, "/ocr", NewEasyOCRAdapter().EndpointPath(nil))
}

func readEasyOCRMultipart(t *testing.T, body []byte, contentType string) (map[string]string, []byte) {
	t.Helper()

	mediaType, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", mediaType)

	reader := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
	fields := map[string]string{}
	var fileBytes []byte
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		data, err := io.ReadAll(part)
		require.NoError(t, err)
		if part.FormName() == "file" {
			fileBytes = data
			continue
		}
		fields[part.FormName()] = string(data)
	}
	return fields, fileBytes
}

func TestEasyOCRAdapter_BuildUpstreamRequest(t *testing.T) {
	body, contentType, err := NewEasyOCRAdapter().BuildUpstreamRequest(&UpstreamInput{
		FileBytes: []byte("image-bytes"),
		Lang:      "ch_sim,en",
	})
	require.NoError(t, err)
	assert.Contains(t, contentType, "multipart/form-data")

	fields, fileBytes := readEasyOCRMultipart(t, body, contentType)
	assert.Equal(t, "image-bytes", string(fileBytes))
	assert.Equal(t, "ch_sim,en", fields["lang"])
}

func TestEasyOCRAdapter_BuildUpstreamRequestDefaultLang(t *testing.T) {
	body, contentType, err := NewEasyOCRAdapter().BuildUpstreamRequest(&UpstreamInput{FileBytes: []byte("x")})
	require.NoError(t, err)

	fields, _ := readEasyOCRMultipart(t, body, contentType)
	assert.Equal(t, "ch_sim,en", fields["lang"])
}

func TestEasyOCRAdapter_BuildUpstreamRequestNormalizesLang(t *testing.T) {
	tests := []struct {
		lang string
		want string
	}{
		{lang: " en, ,ch_sim,en", want: "en,ch_sim"},
		{lang: "en,", want: "en"},
		{lang: "  ", want: "ch_sim,en"},
	}

	for _, tt := range tests {
		body, contentType, err := NewEasyOCRAdapter().BuildUpstreamRequest(&UpstreamInput{
			FileBytes: []byte("x"),
			Lang:      tt.lang,
		})
		require.NoError(t, err)

		fields, _ := readEasyOCRMultipart(t, body, contentType)
		assert.Equal(t, tt.want, fields["lang"], "lang %q", tt.lang)
	}
}

func TestEasyOCRAdapter_BuildUpstreamRequestEmptyFile(t *testing.T) {
	_, _, err := NewEasyOCRAdapter().BuildUpstreamRequest(&UpstreamInput{Lang: "en"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrEmptyFile)
}

func TestEasyOCRAdapter_TransformResponse(t *testing.T) {
	body := []byte(`{
		"lines": [
			{"text": "hello", "score": 0.99, "bbox": [[1,2],[50,2],[50,20],[1,20]]},
			{"text": "world", "score": 0.8, "bbox": [[1,30],[50,30],[50,50],[1,50]]}
		],
		"text": "hello\nworld"
	}`)

	resp, err := NewEasyOCRAdapter().TransformResponse(body, &ResponseOptions{ModelID: "owner/ocr:1"})
	require.NoError(t, err)

	assert.Equal(t, types.OCRResponseObject, resp.Object)
	assert.Equal(t, "owner/ocr:1", resp.Model)
	assert.Equal(t, "hello\nworld", resp.Text)
	assert.Equal(t, types.OCRUsage{Pages: 1, Images: 1}, resp.Usage)
	require.Len(t, resp.Pages, 1)
	require.Len(t, resp.Pages[0].Lines, 2)
	assert.Equal(t, "hello", resp.Pages[0].Lines[0].Text)
	require.NotNil(t, resp.Pages[0].Lines[0].Score)
	assert.InDelta(t, 0.99, *resp.Pages[0].Lines[0].Score, 1e-9)
	assert.Nil(t, resp.RawResult)
}

func TestEasyOCRAdapter_TransformResponseBuildsTextWhenMissing(t *testing.T) {
	body := []byte(`{"lines":[{"text":"a","score":1,"bbox":[]},{"text":"b","score":1,"bbox":[]}]}`)

	resp, err := NewEasyOCRAdapter().TransformResponse(body, &ResponseOptions{})
	require.NoError(t, err)
	assert.Equal(t, "a\nb", resp.Text)
}

func TestEasyOCRAdapter_TransformResponseRawResult(t *testing.T) {
	body := []byte(`{"lines":[],"text":""}`)

	resp, err := NewEasyOCRAdapter().TransformResponse(body, &ResponseOptions{RawResponse: true})
	require.NoError(t, err)
	require.NotNil(t, resp.RawResult)

	raw, ok := resp.RawResult.(map[string]any)
	require.True(t, ok)
	assert.Contains(t, raw, "lines")
}

func TestEasyOCRAdapter_TransformResponseRejectsInvalidJSON(t *testing.T) {
	_, err := NewEasyOCRAdapter().TransformResponse([]byte(`nope`), &ResponseOptions{})
	require.Error(t, err)
}

func TestNormalizeLang(t *testing.T) {
	assert.Equal(t, "", normalizeLang(" , "))
	assert.Equal(t, "en,ch_sim", normalizeLang("en,ch_sim,en"))
}

func TestEasyOCRAdapter_RegistryOrder(t *testing.T) {
	registry := NewRegistry()
	adapter := registry.GetAdapter(easyOCRTestModel("easyocr", ""))
	require.NotNil(t, adapter)
	assert.Equal(t, easyOCRAdapterName, adapter.Name())

	// PaddleX keeps handling its own engine.
	paddle := registry.GetAdapter(easyOCRTestModel("paddleocr", ""))
	require.NotNil(t, paddle)
	assert.Equal(t, paddleXAdapterName, paddle.Name())
}

func TestEasyOCRAdapter_ResponseShapeMatchesOCRResponse(t *testing.T) {
	resp, err := NewEasyOCRAdapter().TransformResponse([]byte(`{"lines":[],"text":""}`), &ResponseOptions{})
	require.NoError(t, err)

	out, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"object":"ocr.result"`)
	assert.Contains(t, string(out), `"pages"`)
}
