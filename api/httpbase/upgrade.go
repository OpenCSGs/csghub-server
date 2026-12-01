package httpbase

import "github.com/gin-gonic/gin"

// upgradedHTTPStatusKey stores the HTTP-level outcome of a connection that was
// hijacked by a protocol upgrade (WebSocket).  Request logging and metrics
// middlewares run after the handler and would otherwise see a cancelled
// request context when the peer closes the socket, which they render as 499
// (client closed request).  For an upgraded connection that close is the
// normal end of the session, so the handler records the real outcome here.
const upgradedHTTPStatusKey = "httpbase.upgraded_http_status"

// SetUpgradedHTTPStatus records the status middlewares should report for an
// upgraded connection.  A handler calls it with 200 after a successful
// upgrade and again with the failure status if the post-upgrade session could
// not be established (for example 502 when the upstream WebSocket is
// unreachable).  Calling it again replaces the previous status.
func SetUpgradedHTTPStatus(c *gin.Context, status int) {
	if c == nil || status <= 0 {
		return
	}
	c.Set(upgradedHTTPStatusKey, status)
}

// GetUpgradedHTTPStatus returns the status recorded for an upgraded
// connection, and whether the connection was upgraded at all.
func GetUpgradedHTTPStatus(c *gin.Context) (int, bool) {
	if c == nil {
		return 0, false
	}
	value, exists := c.Get(upgradedHTTPStatusKey)
	if !exists {
		return 0, false
	}
	status, ok := value.(int)
	return status, ok
}
