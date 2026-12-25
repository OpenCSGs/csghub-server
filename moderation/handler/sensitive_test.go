package handler

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	mock_sensitive "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/moderation/component"
	"opencsg.com/csghub-server/common/types"
	ss_type "opencsg.com/csghub-server/common/types/sensitive"
)

func TestSensitiveHandler_Image(t *testing.T) {

	mockSensitiveComponent := mock_sensitive.NewMockSensitiveComponent(t)
	handler := &SensitiveHandler{
		c: mockSensitiveComponent,
	}

	// Set up Gin router
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	router.POST("/api/v1/moderation/image", handler.Image)

	// Create a test CheckResult
	successResult := &ss_type.CheckResult{
		IsSensitive: false,
		Reason:      "",
	}

	t.Run("success with image_url", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario":  "profilePhotoCheck",
			"image_url": "https://example.com/image.jpg",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassImageURLCheck(
			mock.Anything,
			types.ScenarioImageProfileCheck,
			"https://example.com/image.jpg",
		).Return(successResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/image", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.False(t, response.Data.IsSensitive)
	})

	t.Run("success with oss_bucket_name and oss_object_name", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario":        "baselineCheck",
			"oss_bucket_name": "test-bucket",
			"oss_object_name": "test-object.jpg",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassImageCheck(
			mock.Anything,
			types.ScenarioImageBaseLineCheck,
			"test-bucket",
			"test-object.jpg",
		).Return(successResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/image", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.False(t, response.Data.IsSensitive)
	})

	t.Run("bad request missing both image_url and oss parameters", func(t *testing.T) {
		// Prepare request body (missing required parameters)
		reqBody := map[string]interface{}{
			"scenario": "profilePhotoCheck",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/image", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("bad request invalid json format", func(t *testing.T) {
		// Prepare request body (invalid JSON format)
		invalidJSON := `{"scenario": "profilePhotoCheck", "image_url": "https://example.com/image.jpg",}`

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/image", bytes.NewBufferString(invalidJSON))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("server error from sensitive component", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario":  "profilePhotoCheck",
			"image_url": "https://example.com/image.jpg",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation to return error
		expectedErr := assert.AnError
		mockSensitiveComponent.EXPECT().PassImageURLCheck(
			mock.Anything,
			types.ScenarioImageProfileCheck,
			"https://example.com/image.jpg",
		).Return(nil, expectedErr).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/image", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("sensitive content detected", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario":  "profilePhotoCheck",
			"image_url": "https://example.com/sensitive.jpg",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Create result for sensitive content
		sensitiveResult := &ss_type.CheckResult{
			IsSensitive: true,
			Reason:      "contains sensitive content",
		}

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassImageURLCheck(
			mock.Anything,
			types.ScenarioImageProfileCheck,
			"https://example.com/sensitive.jpg",
		).Return(sensitiveResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/image", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.True(t, response.Data.IsSensitive)
		assert.Equal(t, "contains sensitive content", response.Data.Reason)
	})
}

func TestSensitiveHandler_LlmResp(t *testing.T) {
	mockSensitiveComponent := mock_sensitive.NewMockSensitiveComponent(t)
	handler := &SensitiveHandler{
		c: mockSensitiveComponent,
	}

	// Set up Gin router
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	router.POST("/api/v1/moderation/llm_resp", handler.LlmResp)

	// Create a test CheckResult
	successResult := &ss_type.CheckResult{
		IsSensitive: false,
		Reason:      "",
	}

	t.Run("success", func(t *testing.T) {
		// Prepare request body
		reqBody := types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMResModeration,
			Text:      "This is a safe response",
			SessionId: "test-session-123",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassStreamCheck(
			mock.Anything,
			&types.LLMCheckRequest{
				Scenario:  types.ScenarioLLMResModeration,
				Text:      "This is a safe response",
				SessionId: "test-session-123",
				MaxTokens: 0,
				RawJSON:   "",
			},
		).Return(successResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_resp", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.False(t, response.Data.IsSensitive)
	})

	t.Run("bad request invalid json format", func(t *testing.T) {
		// Prepare request body (invalid JSON format)
		invalidJSON := `{"Service": "LLMResponseModeration", "ServiceParameters": {"content": "test", "sessionId": "test-session"},}`

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_resp", bytes.NewBufferString(invalidJSON))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("server error from sensitive component", func(t *testing.T) {
		// Prepare request body
		reqBody := types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMResModeration,
			Text:      "This is a test response",
			SessionId: "test-session-123",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation to return error
		expectedErr := assert.AnError

		mockSensitiveComponent.EXPECT().PassStreamCheck(
			mock.Anything,
			&types.LLMCheckRequest{
				Scenario:  types.ScenarioLLMResModeration,
				Text:      "This is a test response",
				SessionId: "test-session-123",
				MaxTokens: 0,
				RawJSON:   "",
			},
		).Return(nil, expectedErr).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_resp", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("sensitive content detected", func(t *testing.T) {
		// Prepare request body
		reqBody := types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMResModeration,
			Text:      "This is sensitive content",
			SessionId: "test-session-123",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Create result for sensitive content
		sensitiveResult := &ss_type.CheckResult{
			IsSensitive: true,
			Reason:      "contains sensitive content",
		}

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassStreamCheck(
			mock.Anything,
			&types.LLMCheckRequest{
				Scenario:  types.ScenarioLLMResModeration,
				Text:      "This is sensitive content",
				SessionId: "test-session-123",
				MaxTokens: 0,
				RawJSON:   "",
			},
		).Return(sensitiveResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_resp", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.True(t, response.Data.IsSensitive)
		assert.Equal(t, "contains sensitive content", response.Data.Reason)
	})
}

func TestSensitiveHandler_LlmPrompt(t *testing.T) {
	mockSensitiveComponent := mock_sensitive.NewMockSensitiveComponent(t)
	handler := &SensitiveHandler{
		c: mockSensitiveComponent,
	}

	// Set up Gin router
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	router.POST("/api/v1/moderation/llm_prompt", handler.LlmPrompt)

	// Create a test CheckResult
	successResult := &ss_type.CheckResult{
		IsSensitive: false,
		Reason:      "",
	}

	t.Run("success", func(t *testing.T) {
		// Prepare request body
		reqBody := types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMQueryModeration,
			Text:      "This is a safe prompt",
			AccountId: "test-account-123",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassLLMQueryCheck(
			mock.Anything,
			&types.LLMCheckRequest{
				Scenario:  types.ScenarioLLMQueryModeration,
				Text:      "This is a safe prompt",
				AccountId: "test-account-123",
				MaxTokens: 0,
				RawJSON:   "",
			},
		).Return(successResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_prompt", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.False(t, response.Data.IsSensitive)
	})

	t.Run("bad request invalid json format", func(t *testing.T) {
		// Prepare request body (invalid JSON format)
		invalidJSON := `{"Service": "LLMPromptModeration", "ServiceParameters": {"content": "test", "accountId": "test-account"},}`

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_prompt", bytes.NewBufferString(invalidJSON))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("server error from sensitive component", func(t *testing.T) {
		// Prepare request body
		reqBody := types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMQueryModeration,
			Text:      "This is a test prompt",
			AccountId: "test-account-123",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation to return error
		expectedErr := assert.AnError
		mockSensitiveComponent.EXPECT().PassLLMQueryCheck(
			mock.Anything,
			&types.LLMCheckRequest{
				Scenario:  types.ScenarioLLMQueryModeration,
				Text:      "This is a test prompt",
				AccountId: "test-account-123",
				MaxTokens: 0,
				RawJSON:   "",
			},
		).Return(nil, expectedErr).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_prompt", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("sensitive content detected", func(t *testing.T) {
		// Prepare request body
		reqBody := types.LLMCheckRequest{
			Scenario:  types.ScenarioLLMQueryModeration,
			Text:      "This is sensitive prompt",
			AccountId: "test-account-123",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Create result for sensitive content
		sensitiveResult := &ss_type.CheckResult{
			IsSensitive: true,
			Reason:      "contains sensitive content",
		}

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassLLMQueryCheck(
			mock.Anything,
			&types.LLMCheckRequest{
				Scenario:  types.ScenarioLLMQueryModeration,
				Text:      "This is sensitive prompt",
				AccountId: "test-account-123",
				MaxTokens: 0,
				RawJSON:   "",
			},
		).Return(sensitiveResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/llm_prompt", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.True(t, response.Data.IsSensitive)
		assert.Equal(t, "contains sensitive content", response.Data.Reason)
	})
}

func TestSensitiveHandler_Text(t *testing.T) {
	mockSensitiveComponent := mock_sensitive.NewMockSensitiveComponent(t)
	handler := &SensitiveHandler{
		c: mockSensitiveComponent,
	}

	// Set up Gin router
	gin.SetMode(gin.TestMode)
	router := gin.Default()
	router.POST("/api/v1/moderation/text", handler.Text)

	// Create a test CheckResult
	successResult := &ss_type.CheckResult{
		IsSensitive: false,
		Reason:      "",
	}

	t.Run("success", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario": types.ScenarioCommentDetection,
			"text":     "This is a safe text content",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassTextCheck(
			mock.Anything,
			types.ScenarioCommentDetection,
			"This is a safe text content",
		).Return(successResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/text", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.False(t, response.Data.IsSensitive)
	})

	t.Run("bad request invalid json format", func(t *testing.T) {
		// Prepare request body (invalid JSON format)
		invalidJSON := `{"scenario": "textProfileCheck", "text": "test",}`

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/text", bytes.NewBufferString(invalidJSON))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("server error from sensitive component", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario": types.ScenarioCommentDetection,
			"text":     "This is a test text",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Set mock expectation to return error
		expectedErr := assert.AnError
		mockSensitiveComponent.EXPECT().PassTextCheck(
			mock.Anything,
			types.ScenarioCommentDetection,
			"This is a test text",
		).Return(nil, expectedErr).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/text", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusInternalServerError, w.Code)
	})

	t.Run("sensitive content detected", func(t *testing.T) {
		// Prepare request body
		reqBody := map[string]interface{}{
			"scenario": types.ScenarioCommentDetection,
			"text":     "This is sensitive text content",
		}
		reqBodyBytes, _ := json.Marshal(reqBody)

		// Create result for sensitive content
		sensitiveResult := &ss_type.CheckResult{
			IsSensitive: true,
			Reason:      "contains sensitive content",
		}

		// Set mock expectation
		mockSensitiveComponent.EXPECT().PassTextCheck(
			mock.Anything,
			types.ScenarioCommentDetection,
			"This is sensitive text content",
		).Return(sensitiveResult, nil).Once()

		// Create request
		req, _ := http.NewRequest("POST", "/api/v1/moderation/text", bytes.NewBuffer(reqBodyBytes))
		req.Header.Set("Content-Type", "application/json")

		// Execute request
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		// Verify result
		assert.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data *ss_type.CheckResult `json:"data"`
		}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		assert.NoError(t, err)
		assert.True(t, response.Data.IsSensitive)
		assert.Equal(t, "contains sensitive content", response.Data.Reason)
	})
}

// TestSensitiveHandler_MediaAuditLog verifies media submit and result queries
// emit the submitter identity used by the audit trail.
func TestSensitiveHandler_MediaAuditLog(t *testing.T) {
	var logBuf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	gin.SetMode(gin.TestMode)
	t.Run("submit", func(t *testing.T) {
		mockComp := mock_sensitive.NewMockSensitiveComponent(t)
		h := &SensitiveHandler{c: mockComp}
		mockComp.EXPECT().SubmitMediaModeration(mock.Anything, mock.MatchedBy(func(r types.MediaModerationRequest) bool {
			return r.DataID == "d1" && r.Submitter == "alice"
		})).Return(&types.MediaModerationSubmission{DataID: "d1", Seed: "s1", TaskID: "t1"}, nil).Once()

		router := gin.New()
		router.POST("/media", h.Media)
		body := []byte(`{"data_id":"d1","seed":"s1","submitter":"alice","type":"audio","url":"https://example.com/a.mp3"}`)
		req, _ := http.NewRequest("POST", "/media", bytes.NewBuffer(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		out := logBuf.String()
		assert.Contains(t, out, "media moderation submit requested")
		assert.Contains(t, out, `"data_id":"d1"`)
		assert.Contains(t, out, `"submitter":"alice"`)
	})

	t.Run("result query", func(t *testing.T) {
		logBuf.Reset()
		mockComp := mock_sensitive.NewMockSensitiveComponent(t)
		h := &SensitiveHandler{c: mockComp}
		mockComp.EXPECT().QueryMediaModerationResult(mock.Anything, mock.MatchedBy(func(r types.MediaModerationRequest) bool {
			return r.TaskID == "t1" && r.Submitter == "alice"
		})).Return(&types.MediaModerationResult{DataID: "d1", Status: "pass"}, nil).Once()

		router := gin.New()
		router.POST("/media/result", h.MediaResult)
		body := []byte(`{"data_id":"d1","task_id":"t1","submitter":"alice"}`)
		req, _ := http.NewRequest("POST", "/media/result", bytes.NewBuffer(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		out := logBuf.String()
		assert.Contains(t, out, "media moderation result queried")
		assert.Contains(t, out, `"task_id":"t1"`)
		assert.Contains(t, out, `"submitter":"alice"`)
	})
}
