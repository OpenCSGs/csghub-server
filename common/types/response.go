package types

type Response struct {
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

// ResponseWithLimit documents list endpoints that advertise a resource cap.
type ResponseWithLimit struct {
	Response
	Limit *uint `json:"limit,omitempty"`
}

type ResponseWithTotal struct {
	Msg   string `json:"msg"`
	Data  any    `json:"data"`
	Total int    `json:"total"`
}

type APIInternalServerError struct{}

type APIBadRequest struct{}

type APIUnauthorized struct{}

type APIForbidden struct{}

type APITooManyRequests struct{}

type APINotFound struct{}

type APIConflict struct{}

type APIServiceUnavailable struct{}

type APIRequestEntityTooLarge struct{}
