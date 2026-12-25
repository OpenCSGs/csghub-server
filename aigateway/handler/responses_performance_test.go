package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	responsespkg "opencsg.com/csghub-server/aigateway/handler/responses"
	"opencsg.com/csghub-server/aigateway/token"
	"opencsg.com/csghub-server/aigateway/types"
)

func BenchmarkResponsesExtractNativeBody(b *testing.B) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	b.Cleanup(func() { gin.SetMode(oldMode) })
	for _, scenario := range []struct {
		name string
		size int
	}{{"33kApproxTokens", 33000}, {"100kApproxTokens", 100000}} {
		b.Run(scenario.name, func(b *testing.B) {
			prompt := strings.Repeat(" hello", scenario.size)
			body := []byte(`{"model":"public","input":[{"role":"user","content":"` + prompt + `"}],"provider_extension":{"enabled":true}}`)
			handler := &responsesPipelineHandler{handler: &OpenAIHandlerImpl{}}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			for range b.N {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
				meta, err := handler.Extract(ctx)
				if err != nil {
					b.Fatal(err)
				}
				req := meta.ParsedBody.(*responsesParsedBody).Req
				counter := token.NewResponsesTokenCounter(nil)
				counter.Request(req)
				if _, err := responsespkg.NewLLMLogRecorder("req", "model", "user", req, nil); err != nil {
					b.Fatal(err)
				}
				if _, err := benchmarkNativeBody(req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchmarkNativeBody(req *types.ResponsesRequest) ([]byte, error) {
	if native, ok := any(req).(interface{ MarshalNativeBody(string) ([]byte, error) }); ok {
		return native.MarshalNativeBody("backend")
	}
	// Keep this benchmark runnable against the pre-optimization checkout.
	copy := *req
	copy.Model = "backend"
	return json.Marshal(&copy)
}

type benchmarkResponsesWriter struct {
	gin.ResponseWriter
}

func (benchmarkResponsesWriter) Write(data []byte) (int, error) { return len(data), nil }
func (benchmarkResponsesWriter) Flush()                         {}

func BenchmarkResponsesNativeSSE500Chunks(b *testing.B) {
	data := []byte(strings.Repeat("event: response.output_text.delta\r\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"text\",\"item_id\":\"msg_1\",\"content_index\":0,\"output_index\":0}\r\n\r\n", 500))
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	b.RunParallel(func(p *testing.PB) {
		for p.Next() {
			transformer := newResponsesNativePayloadTransformer(nil, responsespkg.IDClaims{}, "", token.NewResponsesTokenCounter(nil))
			writer := newResponsesNativeStreamWriter(benchmarkResponsesWriter{}, transformer, nil, "")
			for offset := 0; offset < len(data); offset += 32 * 1024 {
				end := min(offset+32*1024, len(data))
				if _, err := writer.Write(data[offset:end]); err != nil {
					b.Error(err)
				}
			}
		}
	})
}
