//go:build !ee && !saas

package middleware

import "github.com/gin-gonic/gin"

func AutoProfileHeaderGuard() gin.HandlerFunc {
	return func(c *gin.Context) { c.Next() }
}
