package handler

import (
	"net/http"

	"opencsg.com/csghub-server/aigateway/types"
)

func applyModelAuthHeaders(header http.Header, model *types.Model) error {
	return types.ApplyRequestAuthHeaders(header, model.AuthHead)
}

func applyModelAuthHeadersToRequest(req *http.Request, model *types.Model) error {
	if model == nil {
		return types.ApplyRequestAuthHeadersToRequest(req, "")
	}
	return types.ApplyRequestAuthHeadersToRequest(req, model.AuthHead)
}
