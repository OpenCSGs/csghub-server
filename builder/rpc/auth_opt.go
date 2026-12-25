package rpc

import (
	"errors"
	"net/http"
	"strings"
)

type RequestOption interface {
	Set(req *http.Request)
}

// RequireAPIToken rejects an empty shared platform token before a client is
// used. Authenticated internal endpoints answer an empty "Authorization: Bearer "
// header with a runtime 401, so callers must fail closed at construction time
// instead of sending an unauthenticated request and discovering the
// misconfiguration later.
func RequireAPIToken(apiToken string) error {
	if strings.TrimSpace(apiToken) == "" {
		return errors.New("platform API token is not configured")
	}
	return nil
}

type authWithApiKey struct {
	apiKey string
}

type withJSONHeader struct{}

func AuthWithApiKey(apiKey string) RequestOption {
	return authWithApiKey{apiKey: apiKey}
}

func (a authWithApiKey) Set(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+a.apiKey)
}

func WithJSONHeader() RequestOption {
	return withJSONHeader{}
}

func (w withJSONHeader) Set(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
}
