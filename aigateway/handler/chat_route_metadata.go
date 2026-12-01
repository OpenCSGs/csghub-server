package handler

import (
	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/api/httpbase"
)

const (
	chatRouteMetadataRequestHeader = "CSG-Router-Route-Metadata"
	chatRoutedModelHeader          = "CSG-Router-Routed-Model"
	chatRouteMetadataContextKey    = "aigateway.chatRouteMetadata"
)

// Consume the opt-in at the Gateway so it is never forwarded to a provider.
func captureChatRouteMetadata(c *gin.Context) {
	requested := c.Request.Header.Get(chatRouteMetadataRequestHeader) == "Probe"
	c.Request.Header.Del(chatRouteMetadataRequestHeader)
	if requested && httpbase.GetAuthType(c) == httpbase.AuthTypeUserOrgApiKey {
		c.Set(chatRouteMetadataContextKey, true)
	}
}
