package ocr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strings"
	"time"

	"opencsg.com/csghub-server/aigateway/types"
)

const (
	easyOCRAdapterName  = "easyocr"
	easyOCREndpointPath = "/ocr"
	easyOCRDefaultLang  = "ch_sim,en"
)

// EasyOCRAdapter implements the EasyOCR serving protocol: multipart upload with
// an optional language list, and a flat lines response.
type EasyOCRAdapter struct{}

func NewEasyOCRAdapter() *EasyOCRAdapter {
	return &EasyOCRAdapter{}
}

func (a *EasyOCRAdapter) Name() string {
	return easyOCRAdapterName
}

func (a *EasyOCRAdapter) CanHandle(model *types.Model) bool {
	if model == nil {
		return false
	}
	// Do not also match the OCR task here: that would steal PaddleOCR models.
	return isValue(model.RuntimeFramework, easyOCRAdapterName)
}

func (a *EasyOCRAdapter) SupportsFileType(fileType int) bool {
	return fileType == FileTypeImage
}

func (a *EasyOCRAdapter) EndpointPath(_ *types.Model) string {
	return easyOCREndpointPath
}

func (a *EasyOCRAdapter) BuildUpstreamRequest(in *UpstreamInput) ([]byte, string, error) {
	if in == nil || len(in.FileBytes) == 0 {
		return nil, "", fmt.Errorf("%w: the uploaded file is empty", ErrEmptyFile)
	}
	lang := normalizeLang(in.Lang)
	if lang == "" {
		lang = easyOCRDefaultLang
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="file"; filename="image"`)
	header.Set("Content-Type", "application/octet-stream")
	part, err := writer.CreatePart(header)
	if err != nil {
		_ = writer.Close()
		return nil, "", err
	}
	if _, err := part.Write(in.FileBytes); err != nil {
		_ = writer.Close()
		return nil, "", err
	}
	if err := writer.WriteField("lang", lang); err != nil {
		_ = writer.Close()
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}

// normalizeLang trims, drops empty entries and de-duplicates while keeping the
// caller's order, so "en," does not become ["en", ""].
func normalizeLang(lang string) string {
	seen := make(map[string]struct{})
	values := make([]string, 0, 4)
	for _, part := range strings.Split(lang, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if _, ok := seen[part]; ok {
			continue
		}
		seen[part] = struct{}{}
		values = append(values, part)
	}
	return strings.Join(values, ",")
}

type easyOCRResponse struct {
	Lines []easyOCRLine `json:"lines"`
	Text  string        `json:"text"`
}

type easyOCRLine struct {
	Text  string  `json:"text"`
	Score float64 `json:"score"`
	BBox  any     `json:"bbox"`
}

func (a *EasyOCRAdapter) TransformResponse(respBody []byte, opts *ResponseOptions) (*types.OCRResponse, error) {
	var upstream easyOCRResponse
	if err := json.Unmarshal(respBody, &upstream); err != nil {
		return nil, fmt.Errorf("decode easyocr response: %w", err)
	}

	resp := &types.OCRResponse{
		ID:      types.NewOCRResponseID(),
		Object:  types.OCRResponseObject,
		Created: time.Now().Unix(),
	}
	if opts != nil {
		resp.Model = opts.ModelID
	}

	page := types.OCRPage{Index: 0, Text: upstream.Text}
	for _, line := range upstream.Lines {
		score := line.Score
		page.Lines = append(page.Lines, types.OCRLine{
			Text:  line.Text,
			Score: &score,
			BBox:  line.BBox,
		})
	}
	if page.Text == "" {
		texts := make([]string, 0, len(page.Lines))
		for _, line := range page.Lines {
			if line.Text != "" {
				texts = append(texts, line.Text)
			}
		}
		page.Text = strings.Join(texts, "\n")
	}
	resp.Pages = []types.OCRPage{page}
	resp.Text = page.Text
	resp.Usage = types.OCRUsage{Pages: 1, Images: 1}

	if opts != nil && opts.RawResponse {
		var raw any
		if err := json.Unmarshal(respBody, &raw); err == nil {
			resp.RawResult = raw
		}
	}
	return resp, nil
}
