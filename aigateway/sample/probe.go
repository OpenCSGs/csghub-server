package sample

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"

	"opencsg.com/csghub-server/aigateway/types"
	commontypes "opencsg.com/csghub-server/common/types"
)

// maskedAuthSecret is the placeholder used to redact sensitive header values
// in the request summary returned to the frontend.
const maskedAuthSecret = "................."

// ErrUnsupportedEndpoint reports that no sample provider serves the endpoint,
// so a connection test cannot run against it.
var ErrUnsupportedEndpoint = errors.New("unsupported sample endpoint")

// ProbeInference runs one inference sample against the upstream and formats the
// connection-test result. The caller resolves the provider, which keeps the
// unsupported-endpoint decision with the caller's own error contract, and
// supplies the endpoint, credentials, model and tasks.
//
// The probe is executed with a fresh HTTP client bounded by the provider's
// inference policy, so a hung upstream cannot block the caller indefinitely.
// It never records usage or health state: it is a diagnostic, not routing.
func ProbeInference(ctx context.Context, provider types.SampleProvider, input types.SampleInput) (*commontypes.CheckUpstreamResult, error) {
	if provider == nil {
		return nil, ErrUnsupportedEndpoint
	}
	policy, err := provider.ExecutionPolicy(types.SampleKindInference)
	if err != nil {
		return nil, fmt.Errorf("get sample execution policy: %w", err)
	}
	if policy.Timeout <= 0 {
		return nil, errors.New("sample execution timeout must be positive")
	}
	probeCtx, cancel := context.WithTimeout(ctx, policy.Timeout)
	defer cancel()
	client := &http.Client{Timeout: policy.Timeout}

	execution, err := provider.Execute(probeCtx, types.SampleKindInference, input, client)
	if err != nil {
		return nil, err
	}
	if execution == nil || execution.Request == nil {
		return nil, errors.New("sample execution returned no request")
	}
	return resultFromExecution(execution)
}

// resultFromExecution formats a sample execution into the connection-test
// response. The request summary is masked so that sensitive header values
// (such as API keys) are never leaked to the frontend.
func resultFromExecution(execution *types.SampleExecutionResult) (*commontypes.CheckUpstreamResult, error) {
	requestHeaders := make(map[string]string, len(execution.Request.Headers))
	for k, values := range execution.Request.Headers {
		if len(values) > 0 {
			requestHeaders[k] = values[0]
		}
	}
	body, err := summarizeSampleRequestBody(execution.Request.Headers, execution.Request.Body)
	if err != nil {
		return nil, err
	}

	summary := requestSummary{
		URL:     execution.Request.Endpoint,
		Method:  execution.Request.Method,
		Headers: maskRequestHeaders(requestHeaders),
		Body:    body,
	}
	summaryBytes, _ := json.MarshalIndent(summary, "", "  ")
	if execution.Error != nil {
		return &commontypes.CheckUpstreamResult{
			Request: string(summaryBytes),
			Error:   execution.Error.Error(),
		}, nil
	}
	rawText := string(execution.ResponseBody)

	var prettyBody string
	var jsonObj map[string]any
	if json.Unmarshal(execution.ResponseBody, &jsonObj) == nil {
		pretty, _ := json.MarshalIndent(jsonObj, "", "  ")
		prettyBody = string(pretty)
	} else {
		prettyBody = rawText
	}

	return &commontypes.CheckUpstreamResult{
		Request:      string(summaryBytes),
		OK:           types.IsSampleSuccessStatus(execution.StatusCode),
		Status:       execution.StatusCode,
		StatusText:   execution.Status,
		Content:      rawText,
		ResponseBody: prettyBody,
	}, nil
}

// maskRequestHeaders returns a copy of the headers with sensitive values
// redacted. Content-Type and Anthropic-Version are non-secret protocol metadata;
// all other values are masked because authentication header names are user-defined.
func maskRequestHeaders(headers map[string]string) map[string]string {
	masked := make(map[string]string, len(headers))
	for k, v := range headers {
		switch strings.ToLower(k) {
		case "content-type", "anthropic-version":
			masked[k] = v
		default:
			masked[k] = maskedAuthSecret
		}
	}
	return masked
}

// requestSummary is the masked request representation sent to the frontend.
type requestSummary struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    map[string]any    `json:"body"`
}

func summarizeSampleRequestBody(headers http.Header, body []byte) (map[string]any, error) {
	if len(body) == 0 {
		return nil, nil
	}
	mediaType, parameters, err := mime.ParseMediaType(headers.Get("Content-Type"))
	if err != nil {
		return nil, fmt.Errorf("parse sample request content type: %w", err)
	}
	switch mediaType {
	case "application/json":
		var summary map[string]any
		if err := json.Unmarshal(body, &summary); err != nil {
			return nil, fmt.Errorf("decode sample request body: %w", err)
		}
		return summary, nil
	case "multipart/form-data":
		boundary := parameters["boundary"]
		if boundary == "" {
			return nil, fmt.Errorf("decode sample multipart body: boundary is missing")
		}
		return summarizeMultipartBody(multipart.NewReader(bytes.NewReader(body), boundary))
	default:
		return nil, fmt.Errorf("unsupported sample request content type %q", mediaType)
	}
}

func summarizeMultipartBody(reader *multipart.Reader) (map[string]any, error) {
	summary := map[string]any{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return summary, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode sample multipart body: %w", err)
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return nil, fmt.Errorf("read sample multipart field %q: %w", part.FormName(), err)
		}
		var value any = string(data)
		if part.FileName() != "" {
			value = map[string]any{
				"filename":     part.FileName(),
				"content_type": part.Header.Get("Content-Type"),
				"size":         len(data),
			}
		}
		appendRequestSummaryValue(summary, part.FormName(), value)
	}
}

func appendRequestSummaryValue(summary map[string]any, key string, value any) {
	if existing, ok := summary[key]; ok {
		if values, ok := existing.([]any); ok {
			summary[key] = append(values, value)
		} else {
			summary[key] = []any{existing, value}
		}
		return
	}
	summary[key] = value
}
