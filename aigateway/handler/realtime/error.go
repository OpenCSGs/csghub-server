package realtime

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// writeError sends an OpenAI-format error response before the WebSocket
// upgrade (plan-phase rejections, missing model, etc.):
//
//	{
//	  "error": {
//	    "message": "...",
//	    "type": "invalid_request_error",
//	    "param": null,
//	    "code": "model_not_found"
//	  }
//	}
func writeError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    "invalid_request_error",
			"param":   nil,
			"code":    code,
		},
	})
}

// writeBadRequest is a convenience wrapper for 400 errors.
func writeBadRequest(c *gin.Context, message string) {
	writeError(c, http.StatusBadRequest, "missing_parameter", message)
}

// writeWSError sends an OpenAI Realtime error event over an established
// WebSocket connection (upstream dial failures, invalid upstream URL):
//
//	{
//	  "type": "error",
//	  "error": {
//	    "type": "api_error",
//	    "code": "...",
//	    "message": "..."
//	  }
//	}
func writeWSError(conn *websocket.Conn, errType, message string) {
	payload := gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"code":    errType,
			"message": message,
		},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	deadline := time.Now().Add(wsCloseTimeout)
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return
	}
	_ = conn.WriteMessage(websocket.TextMessage, data)
	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseInternalServerErr, message), deadline)
}
