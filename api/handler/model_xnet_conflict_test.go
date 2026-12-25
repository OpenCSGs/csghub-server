package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/common/errorx"
)

func TestModelHandler_UpdateReturnsXnetMigrationRequired(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	modelComponent := mockcomponent.NewMockModelComponent(t)
	sensitiveComponent := mockcomponent.NewMockSensitiveComponent(t)
	handler := &ModelHandler{model: modelComponent, sensitive: sensitiveComponent}
	router.PUT("/api/v1/models/:namespace/:name", handler.Update)

	sensitiveComponent.EXPECT().CheckRequestV2(mock.Anything, mock.Anything).Return(true, nil).Once()
	modelComponent.EXPECT().Update(mock.Anything, mock.Anything).
		Return(nil, errorx.ErrXnetMigrationRequired).Once()
	request := httptest.NewRequest(
		http.MethodPut,
		"/api/v1/models/ns/model",
		strings.NewReader(`{"xnet_enabled":true}`),
	)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()

	router.ServeHTTP(response, request)

	require.Equal(t, http.StatusConflict, response.Code)
	var body struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	require.Equal(t, errorx.CodeXnetMigrationRequired, body.Code)
}
