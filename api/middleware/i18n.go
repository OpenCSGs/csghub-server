package middleware

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/language"
	"opencsg.com/csghub-server/api/httpbase"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/i18n"
)

// ModifyAcceptLanguageMiddleware selects a loaded language resource for valid Accept-Language variants.
func ModifyAcceptLanguageMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Check if the Accept-Language header is set
		acceptLanguage := c.GetHeader("Accept-Language")
		if acceptLanguage == "" {
			acceptLanguage = "en-US"
		}
		lang := language.AmericanEnglish.String()
		tags, _, err := language.ParseAcceptLanguage(acceptLanguage)
		if err != nil {
			slog.ErrorContext(c.Request.Context(), "parse Accept-Language header, LocalizedErrorMiddleware", slog.String("err", err.Error()))
		} else if i18n.Matcher != nil && len(i18n.SupportedLanguages) > 0 {
			// The matched tag can contain locale extensions; its index selects the loaded resource.
			_, index, _ := i18n.Matcher.Match(tags...)
			lang = i18n.SupportedLanguages[index].String()
		}
		c.Request.Header.Set("Accept-Language", lang)
		c.Next()
	}
}

var skipRoutes = []string{
	"/healthz",
	"/csg",
	"/hf",
	"/api/v1/storage",
	"/api/v1/aigateway/playground",
	"/api/v1/relay",
	"/v1/gateway/mcp",
	"/v1/sandboxes",
}

func shouldSkip(c *gin.Context) bool {
	// Check if the request is for a static file or a health check endpoint
	path := c.Request.URL.Path
	// Check for path prefixes
	for _, route := range skipRoutes {
		if strings.HasPrefix(path, route) {
			return true
		}
	}
	return false
}

// LocalizedErrorMiddleware international error message
func LocalizedErrorMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		bw := &bodyWriter{body: bytes.NewBufferString(""), ResponseWriter: c.Writer}
		if shouldSkip(c) {
			bw.isSkipped = true // Mark as skipped if the route is in the skip list
		}
		c.Writer = bw
		c.Next()

		statusCode := c.Writer.Status()
		if statusCode < 400 || bw.isSkipped {
			return
		}

		// translate error msg
		lang := c.GetHeader("Accept-Language")

		respBytes := bw.body.Bytes()
		if len(respBytes) == 0 {
			_, err := bw.writeInternal(respBytes)
			if err != nil {
				slog.ErrorContext(c.Request.Context(), "write original resp with empty body error, LocalizedErrorMiddleware",
					slog.String("url", c.Request.URL.Path),
					slog.String("err", err.Error()),
				)
			}
			return
		}
		// Only JSON bodies can carry the localizable httpbase.R envelope.
		// Anything else — e.g. an SSE stream that carries an upstream error
		// event — is forwarded untouched; parsing it as JSON would produce
		// nothing but spurious error logs.
		if !strings.Contains(bw.Header().Get("Content-Type"), "application/json") {
			if _, err := bw.writeInternal(respBytes); err != nil {
				slog.ErrorContext(c.Request.Context(), "write original non-json resp error, LocalizedErrorMiddleware",
					slog.String("url", c.Request.URL.Path),
					slog.String("err", err.Error()),
				)
			}
			return
		}
		var respObj httpbase.R
		err := json.Unmarshal(respBytes, &respObj)
		if err != nil {
			slog.ErrorContext(c.Request.Context(), "unmarshal original httpbase.R, LocalizedErrorMiddleware",
				slog.String("url", c.Request.URL.Path),
				slog.String("err", err.Error()),
				slog.String("resp", string(respBytes)),
			)
			_, err = bw.writeInternal(respBytes)
			if err != nil {
				slog.ErrorContext(c.Request.Context(), "unmarshal original resp failed, write original resp, LocalizedErrorMiddleware",
					slog.String("url", c.Request.URL.Path),
					slog.String("err", err.Error()),
				)
			}
			return
		}
		code := respObj.Code
		if errorx.IsValidErrorCode(code) {
			var translatedMsg string
			var ok bool
			messageID := "error." + code
			if len(respObj.Context) > 0 {
				translatedMsg = i18n.TranslateTextWithData(lang, messageID, respObj.Context)
				ok = translatedMsg != messageID
			} else {
				translatedMsg, ok = i18n.TranslateText(lang, messageID, code)
			}
			if !ok {
				slog.ErrorContext(c.Request.Context(), "can not translate error code",
					slog.String("url", c.Request.URL.Path),
					slog.String("msg", respObj.Msg),
					slog.String("code", respObj.Code),
					slog.String("lang", lang),
				)
			} else {
				respObj.Msg = fmt.Sprintf("%s: %s", code, translatedMsg)
			}
			updatedBody, err := json.Marshal(respObj)
			if err != nil {
				slog.ErrorContext(c.Request.Context(), "marshal updated httpbase.R",
					slog.String("url", c.Request.URL.Path),
					slog.String("err", err.Error()),
				)
			} else {
				bw.ResponseWriter.Header().Set("Content-Length", strconv.Itoa(len(updatedBody)))
				respBytes = updatedBody
			}
		}
		_, err = bw.writeInternal(respBytes)
		if err != nil {
			slog.ErrorContext(c.Request.Context(), "write updated httpbase.R, LocalizedErrorMiddleware",
				slog.String("url", c.Request.URL.Path),
				slog.String("err", err.Error()),
			)
		}
	}
}

type bodyWriter struct {
	gin.ResponseWriter
	body      *bytes.Buffer
	isSkipped bool // Flag to indicate if the route is skipped
}

func (w *bodyWriter) Write(b []byte) (int, error) {
	if w.Status() < 400 || w.isSkipped {
		return w.ResponseWriter.Write(b)
	} else {
		return w.body.Write(b)
	}
}

func (w *bodyWriter) writeInternal(b []byte) (int, error) {
	return w.ResponseWriter.Write(b)
}
