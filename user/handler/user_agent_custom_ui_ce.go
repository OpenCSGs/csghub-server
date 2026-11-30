//go:build !ee && !saas

package handler

import (
	"context"
	"net/url"
)

// agentCustomUIRedirectURL leaves agent custom-UI signin redirects unavailable in CE.
func (h *UserHandler) agentCustomUIRedirectURL(context.Context, *url.URL, string) (string, bool) {
	return "", false
}
