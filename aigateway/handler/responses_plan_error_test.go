package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/aigateway/handler/plan"
	"opencsg.com/csghub-server/aigateway/types"
)

var (
	errDuplicatedTestTool = errors.New("duplicated function tool name: dup")
	errTestPlanFailure    = errors.New("boom")
)

func newResponsesPlanErrorTestContext(t *testing.T) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	return c, w
}

func findResponsesAdapterLogLine(t *testing.T, logs string) string {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, "responses chat adapter rejected request") {
			return line
		}
	}
	return ""
}

func TestResponsesHandlePlanErrorRendersAdapterRejection(t *testing.T) {
	tests := []struct {
		name        string
		rejection   *responsesAdapterRejection
		wantCode    string
		wantLogCode string
		wantMessage string
	}{
		{
			name:        "validation rejection",
			rejection:   &responsesAdapterRejection{Stage: "validation", Err: unsupportedResponsesFeature("store")},
			wantCode:    types.ErrCodeUnsupportedFeature,
			wantLogCode: types.ErrCodeUnsupportedFeature,
			wantMessage: "unsupported_feature:store",
		},
		{
			name:        "conversion rejection",
			rejection:   &responsesAdapterRejection{Stage: "conversion", Err: unsupportedResponsesFeature("input.web_search_call")},
			wantCode:    types.ErrCodeUnsupportedFeature,
			wantLogCode: types.ErrCodeUnsupportedFeature,
			wantMessage: "unsupported_feature:input.web_search_call",
		},
		{
			// The adapter classifies a duplicated tool name as
			// invalid_request_error, and the log records that classification.
			// The wire code stays unsupported_feature because that is what the
			// plan path returned before this change; only the message prefix is
			// allowed to change here.
			name:        "duplicate tool keeps the historical plan code",
			rejection:   &responsesAdapterRejection{Stage: "conversion", Err: errDuplicatedTestTool},
			wantCode:    types.ErrCodeUnsupportedFeature,
			wantLogCode: types.ErrCodeInvalidRequest,
			wantMessage: errDuplicatedTestTool.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			c, w := newResponsesPlanErrorTestContext(t)
			// Exercise the same wrapper chain the planner produces for a
			// rejected candidate, so the test proves errors.As unwraps both
			// the CandidateFailure and the modelTargetError layers.
			err := &plan.CandidateFailure{
				Err: unsupportedUpstream(&types.Model{BaseModel: types.BaseModel{ID: "public-model"}}, tt.rejection),
			}
			// The resolver's coded error is what the old plan path rendered;
			// it must stay unsupported_feature for every adapter rejection.
			var coded plan.CodedError
			require.ErrorAs(t, err, &coded)
			require.Equal(t, types.ErrCodeUnsupportedFeature, coded.ModelErrorCode())
			handler := &responsesPipelineHandler{handler: &OpenAIHandlerImpl{}}
			handler.HandlePlanError(c, &types.RequestMetadata{}, &types.RequestPlan{
				ErrorCode:   types.PlanErrDisabled,
				ModelTarget: &types.ModelTarget{ModelName: "upstream-model"},
			}, err)

			require.Equal(t, http.StatusBadRequest, w.Code)
			var payload struct {
				Error types.Error `json:"error"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			require.Equal(t, tt.wantCode, payload.Error.Code)
			require.Equal(t, tt.wantMessage, payload.Error.Message)
			require.Equal(t, types.ErrTypeInvalidRequest, payload.Error.Type)
			require.NotContains(t, w.Body.String(), "this endpoint is not available")

			line := findResponsesAdapterLogLine(t, logs.String())
			require.NotEmpty(t, line)
			require.Contains(t, line, `"stage":"`+tt.rejection.Stage+`"`)
			require.Contains(t, line, `"error_code":"`+tt.wantLogCode+`"`)
			require.Contains(t, line, `"error_type":"gateway_error"`)
			require.Contains(t, line, `"model":"upstream-model"`)
			require.NotContains(t, line, tt.wantMessage)
		})
	}
}

func TestResponsesHandlePlanErrorLogsRequestedModelWhenTargetUnresolved(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	c, w := newResponsesPlanErrorTestContext(t)
	err := &plan.CandidateFailure{
		Err: unsupportedUpstream(&types.Model{BaseModel: types.BaseModel{ID: "public-model"}},
			&responsesAdapterRejection{Stage: "validation", Err: unsupportedResponsesFeature("store")}),
	}
	handler := &responsesPipelineHandler{handler: &OpenAIHandlerImpl{}}
	handler.HandlePlanError(c, &types.RequestMetadata{Model: "public-model"}, &types.RequestPlan{
		ErrorCode: types.PlanErrDisabled,
	}, err)

	require.Equal(t, http.StatusBadRequest, w.Code)
	line := findResponsesAdapterLogLine(t, logs.String())
	require.NotEmpty(t, line)
	require.Contains(t, line, `"model":"public-model"`)
}

func TestResponsesHandlePlanErrorLeavesUnrelatedErrorsAlone(t *testing.T) {
	c, w := newResponsesPlanErrorTestContext(t)
	handler := &responsesPipelineHandler{handler: &OpenAIHandlerImpl{}}
	handler.HandlePlanError(c, &types.RequestMetadata{}, &types.RequestPlan{
		ErrorCode: types.PlanErrInternal,
	}, errTestPlanFailure)

	require.Equal(t, http.StatusInternalServerError, w.Code)
	require.NotContains(t, w.Body.String(), "unsupported_feature")
	require.NotContains(t, w.Body.String(), errTestPlanFailure.Error())
}
