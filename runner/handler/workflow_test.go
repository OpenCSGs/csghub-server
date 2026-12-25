package handler

import (
	"errors"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	mockcom "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/runner/component"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/testutil"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/runner/component"
)

type WorkFlowTester struct {
	*testutil.GinTester
	handler *ArgoHandler
	mocks   struct {
		wfComp *mockcom.MockWorkFlowComponent
	}
}

func (t *WorkFlowTester) WithHandleFunc(fn func(h *ArgoHandler) gin.HandlerFunc) *WorkFlowTester {
	t.Handler(fn(t.handler))
	return t
}

func NewWorkflowTester(t *testing.T) *WorkFlowTester {
	tester := &WorkFlowTester{GinTester: testutil.NewGinTester()}
	tester.mocks.wfComp = mockcom.NewMockWorkFlowComponent(t)

	tester.handler = &ArgoHandler{
		wfc: tester.mocks.wfComp,
	}
	tester.WithParam("namespace", "testInternalId")
	tester.WithParam("name", "testUserId")
	return tester
}

func TestWorkflowHandler_CreateWorkflowServerError(t *testing.T) {
	tester := NewWorkflowTester(t)
	tester.mocks.wfComp.EXPECT().CreateWorkflow(mock.Anything, mock.Anything).
		Return(nil, errors.New("argo down"))
	tester.WithHandleFunc(func(h *ArgoHandler) gin.HandlerFunc { return h.CreateWorkflow })
	tester.WithBody(t, types.ArgoWorkFlowReq{TaskId: "df-1"}).Execute()

	tester.ResponseEqCode(t, http.StatusInternalServerError)
}

func TestWorkflowHandler_CreateWorkflowRetryNotAllowed(t *testing.T) {
	tester := NewWorkflowTester(t)
	tester.mocks.wfComp.EXPECT().CreateWorkflow(mock.Anything, mock.Anything).
		Return(nil, component.ErrWorkflowNotRetryable)
	tester.WithHandleFunc(func(h *ArgoHandler) gin.HandlerFunc { return h.CreateWorkflow })
	tester.WithBody(t, types.ArgoWorkFlowReq{TaskId: "done-task"}).Execute()

	tester.ResponseEqCode(t, http.StatusConflict)
}

func TestWorkflowHandler_DeleteWorkflow(t *testing.T) {
	tester := NewWorkflowTester(t).WithHandleFunc(func(h *ArgoHandler) gin.HandlerFunc {
		return h.DeleteWorkflow
	})

	tester.mocks.wfComp.EXPECT().DeleteWorkflow(mock.Anything, &types.ArgoWorkFlowDeleteReq{
		ID: 1,
	}).Return(nil)

	tester.WithBody(t, types.ArgoWorkFlowDeleteReq{
		ID: 1,
	})

	tester.Execute()

	assert.Equal(t, http.StatusOK, tester.Response().Code)
}

func TestWorkflowHandler_GetWorkflow(t *testing.T) {

	tester := NewWorkflowTester(t).WithHandleFunc(func(h *ArgoHandler) gin.HandlerFunc {
		return h.GetWorkflow
	})
	tester.WithParam("id", "1")
	tester.WithBody(t, types.ArgoWorkFlowGetReq{
		Username: "test",
	})
	tester.mocks.wfComp.EXPECT().GetWorkflow(mock.Anything, int64(1), "test").Return(&database.ArgoWorkflow{}, nil)

	tester.Execute()

	assert.Equal(t, http.StatusOK, tester.Response().Code)
}
