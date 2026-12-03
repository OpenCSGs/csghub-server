package proxy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/openai/openai-go/v3"
	commonutils "opencsg.com/csghub-server/common/utils/common"
	"opencsg.com/csghub-server/common/utils/trace"
)

type ReverseProxy interface {
	ServeHTTP(w http.ResponseWriter, r *http.Request, api, svcHost string)
}

type ErrorReportingReverseProxy interface {
	ReverseProxy
	ServeHTTPWithError(w http.ResponseWriter, r *http.Request, api, svcHost string) error
}

type reverseProxyImpl struct {
	target                 *url.URL
	transport              http.RoundTripper
	acceptEncoding         *string
	requestHeadersToRemove []string
	responseModifiers      []func(*http.Response) error
	flushInterval          time.Duration
}

var DefaultResponseStreamContentType openai.ChatCompletionChunk

type ReverseProxyOption func(*reverseProxyImpl)

// WithTransport preserves the caller's transport and connection pool. Nil uses Go's default.
func WithTransport(transport http.RoundTripper) ReverseProxyOption {
	return func(rp *reverseProxyImpl) { rp.transport = transport }
}

func WithAcceptEncoding(encoding string) ReverseProxyOption {
	return func(rp *reverseProxyImpl) {
		rp.acceptEncoding = &encoding
	}
}

func WithoutAcceptEncoding() ReverseProxyOption {
	return WithAcceptEncoding("identity")
}

func WithoutRequestHeaders(headers ...string) ReverseProxyOption {
	return func(rp *reverseProxyImpl) {
		rp.requestHeadersToRemove = append(rp.requestHeadersToRemove, headers...)
	}
}

// WithFlushInterval sets how often the proxy flushes buffered response data.
// -1 flushes immediately after each write, which is required for SSE and
// other long-lived streaming responses (the stdlib default is 0: flush only
// for text/event-stream and unknown-length responses).
func WithFlushInterval(interval time.Duration) ReverseProxyOption {
	return func(rp *reverseProxyImpl) {
		rp.flushInterval = interval
	}
}

func WithResponseModifier(modifier func(*http.Response) error) ReverseProxyOption {
	return func(rp *reverseProxyImpl) {
		if modifier != nil {
			//nolint:bodyclose // modifier does not own the response; body lifecycle is managed by httputil.ReverseProxy
			rp.responseModifiers = append(rp.responseModifiers, modifier)
		}
	}
}

func NewReverseProxy(target string, opts ...ReverseProxyOption) (ReverseProxy, error) {
	url, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	rp := &reverseProxyImpl{
		target: url,
	}
	for _, opt := range opts {
		opt(rp)
	}
	return rp, nil
}

func (rp *reverseProxyImpl) ServeHTTP(w http.ResponseWriter, r *http.Request, api, svcHost string) {
	_ = rp.ServeHTTPWithError(w, r, api, svcHost)
}

func (rp *reverseProxyImpl) ServeHTTPWithError(w http.ResponseWriter, r *http.Request, api, svcHost string) (proxyErr error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			proxyErr = fmt.Errorf("connection to target server interrupted: %v", recovered)
			slog.Debug("Connection to target server interrupted", slog.Any("error", recovered))
		}
	}()
	proxy := httputil.NewSingleHostReverseProxy(rp.target)
	proxy.FlushInterval = rp.flushInterval
	proxy.Transport = rp.transport
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, err error) {
		proxyErr = err
		if errors.Is(err, context.Canceled) {
			slog.InfoContext(context.WithoutCancel(req.Context()), "http: proxy request canceled", slog.Any("error", err))
			rw.WriteHeader(commonutils.StatusClientClosedRequest)
			return
		}
		slog.ErrorContext(req.Context(), "http: proxy error", slog.Any("error", err))
		rw.WriteHeader(http.StatusBadGateway)
	}
	//nolint:staticcheck // Director is deprecated since Go 1.26; migration to Rewrite pending validation
	proxy.Director = func(req *http.Request) {
		for _, header := range rp.requestHeadersToRemove {
			req.Header.Del(header)
		}
		if len(svcHost) > 0 {
			slog.Info("update reverse proxy header host", slog.Any("svc-host", svcHost))
			req.Host = svcHost
		} else {
			req.Host = rp.target.Host
		}
		req.URL.Host = rp.target.Host
		req.URL.Scheme = rp.target.Scheme
		if len(api) > 0 {
			// change url to given api
			req.URL.Path = api
		}

		targetQuery := rp.target.RawQuery
		if targetQuery == "" || req.URL.RawQuery == "" {
			req.URL.RawQuery = targetQuery + req.URL.RawQuery
		} else {
			req.URL.RawQuery = targetQuery + "&" + req.URL.RawQuery
		}
		// dont support br comporession
		if rp.acceptEncoding == nil {
			req.Header.Set("Accept-Encoding", "gzip")
		} else if *rp.acceptEncoding == "" {
			req.Header.Del("Accept-Encoding")
		} else {
			req.Header.Set("Accept-Encoding", *rp.acceptEncoding)
		}

		// debug only
		// {
		// 	slog.Info("request of redirector", slog.Any("req", *req.URL))
		// 	data, _ := httputil.DumpRequestOut(req, false)
		// 	fmt.Println(string(data))
		// }
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		// data, err := httputil.DumpResponse(r, true)
		// fmt.Println(string(data))
		// remove duplicated header
		resp.Header.Del("Access-Control-Allow-Credentials")
		resp.Header.Del("Access-Control-Allow-Headers")
		resp.Header.Del("Access-Control-Allow-Methods")
		resp.Header.Del("Access-Control-Allow-Origin")
		// remove duplicate X-Request-Id header from downstream response
		// because it is already set by the gateway middleware
		resp.Header.Del(trace.HeaderRequestID)
		// allow upstream pages to be embedded in iframes by the parent app
		resp.Header.Del("X-Frame-Options")
		resp.Header.Del("Content-Security-Policy")

		for _, modifier := range rp.responseModifiers {
			if err := modifier(resp); err != nil {
				return err
			}
		}

		return nil
	}
	proxy.ServeHTTP(w, r)
	return proxyErr
}
