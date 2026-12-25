package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chenyahui/gin-cache/persist"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/api/handler"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/types"
)

func TestListSpacesByPathRoute_NoURICacheCrossTalk(t *testing.T) {
	gin.SetMode(gin.TestMode)

	mockListComp := mockcomponent.NewMockListComponent(t)
	mockSpaceComp := mockcomponent.NewMockSpaceComponent(t)
	listHandler := handler.NewListHandlerWithComponents(mockListComp, mockSpaceComp)

	engine := gin.New()
	engine.Use(setTestUser)
	apiGroup := engine.Group("/api/v1")
	createListRoutes(apiGroup, persist.NewMemoryStore(1*time.Minute), listHandler)

	// 1. First request: anonymous user queries pub/s1
	mockSpaceComp.EXPECT().ListByPath(mock.Anything, []string{"pub/s1"}, "").Return([]*types.Space{
		{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
	}, nil).Once()

	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/list/spaces_by_path", bytes.NewBufferString(`{"paths":["pub/s1"]}`))
	req1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	engine.ServeHTTP(rec1, req1)
	require.Equal(t, http.StatusOK, rec1.Code)

	var resp1 httpbase.R
	require.NoError(t, json.Unmarshal(rec1.Body.Bytes(), &resp1))
	require.Contains(t, rec1.Body.String(), `"pub/s1"`)
	require.NotContains(t, rec1.Body.String(), `"secrets"`)
	require.NotContains(t, rec1.Body.String(), `"env"`)

	// 2. Second request: different POST body must NOT hit URI cache from request 1
	mockSpaceComp.EXPECT().ListByPath(mock.Anything, []string{"pub/s2"}, "").Return([]*types.Space{
		{Name: "s2", Path: "pub/s2", Private: false, Status: "Running"},
	}, nil).Once()

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/list/spaces_by_path", bytes.NewBufferString(`{"paths":["pub/s2"]}`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	engine.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Contains(t, rec2.Body.String(), `"pub/s2"`)
	require.NotContains(t, rec2.Body.String(), `"pub/s1"`)

	// 3. Third request: same POST body with authenticated user vs anonymous must NOT collide in cache
	mockSpaceComp.EXPECT().ListByPath(mock.Anything, []string{"pub/s1", "alice/priv"}, "alice").Return([]*types.Space{
		{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
		{Name: "priv", Path: "alice/priv", Private: true, Status: "Running"},
	}, nil).Once()

	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/list/spaces_by_path", bytes.NewBufferString(`{"paths":["pub/s1","alice/priv"]}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("X-Test-User", "alice")
	rec3 := httptest.NewRecorder()
	engine.ServeHTTP(rec3, req3)
	require.Equal(t, http.StatusOK, rec3.Code)
	require.Contains(t, rec3.Body.String(), `"alice/priv"`)

	mockSpaceComp.EXPECT().ListByPath(mock.Anything, []string{"pub/s1", "alice/priv"}, "").Return([]*types.Space{
		{Name: "s1", Path: "pub/s1", Private: false, Status: "Stopped"},
	}, nil).Once()

	req4 := httptest.NewRequest(http.MethodPost, "/api/v1/list/spaces_by_path", bytes.NewBufferString(`{"paths":["pub/s1","alice/priv"]}`))
	req4.Header.Set("Content-Type", "application/json")
	rec4 := httptest.NewRecorder()
	engine.ServeHTTP(rec4, req4)
	require.Equal(t, http.StatusOK, rec4.Code)
	require.Contains(t, rec4.Body.String(), `"pub/s1"`)
	require.NotContains(t, rec4.Body.String(), `"alice/priv"`)
}
