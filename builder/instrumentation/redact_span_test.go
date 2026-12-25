package instrumentation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
)

func TestRedactingSpanProcessor_RedactsStartEndAttributesEventsAndStatus(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	ctx, span := tracer.Start(context.Background(), "http-request",
		oteltrace.WithAttributes(
			attribute.String("url.full", "https://user:pass@user-svc.internal/api/v1/token/secret-start-tok?jwt=start-jwt&plain=keep1"),
			attribute.String("url.path", "/api/v1/token/secret-start-tok/quotas"),
			attribute.String("url.query", "jwt_token=start-jt&code=start-code&apikey=start-ak&page=1"),
			attribute.String("http.target", "/api/v1/jwt/start-raw-jwt?access_token=start-at&ok=true"),
			attribute.String("http.url", "http://gateway/token/secret-url-tok?token=start-qtok"),
			attribute.Int("http.status_code", 200),
		),
	)

	// Attributes added after Start() must still be redacted in OnEnd.
	span.SetAttributes(
		attribute.String("url.full", "https://user-svc.internal/api/v1/jwt/end-raw-jwt?code=end-code&apikey=end-ak&keep=yes"),
		attribute.String("http.request.header.authorization", "Bearer secret-bearer-hdr"),
		attribute.StringSlice("http.request.header.x-api-key", []string{"secret-x-api-key"}),
		attribute.String("token", "secret-attr-tok"),
		attribute.String("error.message", "request failed for https://svc/api/v1/token/err-tok?jwt=err-jwt"),
	)
	span.AddEvent("upstream-call", oteltrace.WithAttributes(
		attribute.String("url.full", "https://svc/token/event-tok?access_token=event-at"),
		attribute.String("authorization", "Bearer event-bearer"),
	))
	span.SetStatus(codes.Error, "failed calling https://svc/api/v1/jwt/status-jwt?code=status-code")
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	attrs := make(map[string]attribute.Value)
	for _, kv := range ro.Attributes() {
		attrs[string(kv.Key)] = kv.Value
	}

	secrets := []string{
		"pass", "secret-start-tok", "start-jwt", "start-jt", "start-code", "start-ak",
		"start-raw-jwt", "start-at", "secret-url-tok", "start-qtok",
		"end-raw-jwt", "end-code", "end-ak", "secret-bearer-hdr", "secret-x-api-key",
		"secret-attr-tok", "err-tok", "err-jwt",
	}
	for k, v := range attrs {
		rendered := v.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "attribute %s leaked %q: %s", k, s, rendered)
		}
	}

	require.Equal(t, int64(200), attrs["http.status_code"].AsInt64())
	require.Contains(t, attrs["url.full"].AsString(), "keep=yes")
	require.Contains(t, attrs["url.path"].AsString(), "/quotas")
	require.Contains(t, attrs["url.query"].AsString(), "page=1")
	require.Contains(t, attrs["http.target"].AsString(), "ok=true")
	require.Equal(t, "[REDACTED]", attrs["http.request.header.authorization"].AsString())
	require.Equal(t, []string{"[REDACTED]"}, attrs["http.request.header.x-api-key"].AsStringSlice())
	require.Equal(t, "[REDACTED]", attrs["token"].AsString())

	events := ro.Events()
	require.Len(t, events, 1)
	for _, kv := range events[0].Attributes {
		for _, s := range []string{"event-tok", "event-at", "event-bearer"} {
			require.NotContains(t, kv.Value.String(), s)
		}
	}

	require.NotContains(t, ro.Status().Description, "status-jwt")
	require.NotContains(t, ro.Status().Description, "status-code")
	_ = ctx
}

func TestRedactingSpanProcessor_PreservesSafePathsAndRedactsEscapedOrMalformed(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	for _, tc := range []struct {
		name      string
		urlPath   string
		urlQuery  string
		wantPath  string
		forbidden []string
	}{
		{
			name:     "preserves internal POST routes",
			urlPath:  "/api/v1/internal/token/verify",
			wantPath: "/api/v1/internal/token/verify",
		},
		{
			name:     "preserves internal jwt verify route",
			urlPath:  "/api/v1/internal/jwt/verify",
			wantPath: "/api/v1/internal/jwt/verify",
		},
		{
			name:     "preserves jwt create route",
			urlPath:  "/api/v1/jwt/token",
			wantPath: "/api/v1/jwt/token",
		},
		{
			name:     "preserves jwt create route with trailing slash",
			urlPath:  "/api/v1/jwt/token/",
			wantPath: "/api/v1/jwt/token/",
		},
		{
			name:     "preserves admin jwt refresh route",
			urlPath:  "/api/v1/admin/common/jwt/token",
			wantPath: "/api/v1/admin/common/jwt/token",
		},
		{
			name:     "preserves app token creation route",
			urlPath:  "/api/v1/token/git/my-token",
			wantPath: "/api/v1/token/git/my-token",
		},
		{
			name:      "redacts jwt path with trailing slash",
			urlPath:   "/api/v1/jwt/trailing-slash-jwt/",
			wantPath:  "/api/v1/jwt/%5BREDACTED%5D/",
			forbidden: []string{"trailing-slash-jwt"},
		},
		{
			name:      "redacts jwt path with multiple trailing slashes",
			urlPath:   "/jwt/multi-slash-jwt///",
			wantPath:  "/jwt/%5BREDACTED%5D///",
			forbidden: []string{"multi-slash-jwt"},
		},
		{
			name:      "redacts token quotas path with trailing slash",
			urlPath:   "/api/v1/token/trailing-tok/quotas/",
			wantPath:  "/api/v1/token/%5BREDACTED%5D/quotas/",
			forbidden: []string{"trailing-tok"},
		},
		{
			name:      "redacts token path containing internal suffix bypass attempt",
			urlPath:   "/api/v1/jwt/leaked-secret/internal/jwt/verify",
			wantPath:  "/api/v1/jwt/%5BREDACTED%5D",
			forbidden: []string{"leaked-secret"},
		},
		{
			name:      "redacts jwt path ending with jwt/token bypass attempt",
			urlPath:   "/api/v1/jwt/leaked-secret/jwt/token",
			wantPath:  "/api/v1/jwt/%5BREDACTED%5D",
			forbidden: []string{"leaked-secret"},
		},
		{
			name:      "redacts escaped slash token in path",
			urlPath:   "/api/v1/token/secret%2Fslash/quotas",
			forbidden: []string{"secret", "slash"},
		},
		{
			name:      "redacts escaped slash token in path with trailing slash",
			urlPath:   "/api/v1/token/secret%2Fslash/quotas/",
			forbidden: []string{"secret", "slash"},
		},
		{
			name:      "redacts malformed query fail-closed",
			urlPath:   "/api/v1/models",
			urlQuery:  "jwt=bad;plain=ok",
			wantPath:  "/api/v1/models",
			forbidden: []string{"bad", "plain"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder.Reset()
			_, span := tracer.Start(context.Background(), tc.name,
				oteltrace.WithAttributes(
					attribute.String("url.path", tc.urlPath),
					attribute.String("url.query", tc.urlQuery),
				),
			)
			span.End()
			ended := recorder.Ended()
			require.Len(t, ended, 1)
			attrs := make(map[string]string)
			for _, kv := range ended[0].Attributes() {
				attrs[string(kv.Key)] = kv.Value.AsString()
			}
			if tc.wantPath != "" {
				require.Equal(t, tc.wantPath, attrs["url.path"])
			}
			for _, f := range tc.forbidden {
				require.NotContains(t, attrs["url.path"], f)
				require.NotContains(t, attrs["url.query"], f)
			}
		})
	}
}

func TestRedactingSpanProcessor_WithOTelGinAndOTelHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		_ = tp.Shutdown(context.Background())
	})

	r := gin.New()
	r.Use(otelgin.Middleware("user-test"))
	r.GET("/api/v1/token/:token_value", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	r.POST("/api/v1/internal/token/verify", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	srv := httptest.NewServer(r)
	defer srv.Close()

	client := &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport)}
	resp, err := client.Get(srv.URL + "/api/v1/token/raw-otel-secret?jwt=raw-jwt-q&code=raw-code-q&keep=1")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	resp2, err := client.Post(srv.URL+"/api/v1/internal/token/verify", "application/json", strings.NewReader(`{"token":"post-body-secret"}`))
	require.NoError(t, err)
	require.NoError(t, resp2.Body.Close())

	ended := recorder.Ended()
	require.NotEmpty(t, ended)
	for _, s := range ended {
		for _, kv := range s.Attributes() {
			rendered := kv.Value.String()
			for _, secret := range []string{"raw-otel-secret", "raw-jwt-q", "raw-code-q", "post-body-secret"} {
				require.NotContainsf(t, rendered, secret, "span %s attr %s leaked %q", s.Name(), kv.Key, secret)
			}
		}
	}
}

func TestRedactingSpanProcessor_RedactsTrailingSlashAndRelativePathsAcrossSpanSurfaces(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "GET /api/v1/jwt/span-name-jwt/",
		oteltrace.WithAttributes(
			attribute.String("url.full", "https://user-svc.internal/api/v1/jwt/url-trailing-jwt/?code=url-code&keep=1#access_token=frag-secret"),
			attribute.String("http.target", "/api/v1/jwt/target-trailing-jwt/?plain=ok#code=target-frag"),
			attribute.String("error.message", "failed to get response, path:/api/v1/token/attr-rel-tok/quotas, status:401"),
			attribute.String("detail", `upstream rejected {"path":"/api/v1/jwt/attr-json-jwt/"} and (/api/v1/token/attr-paren-tok/quotas)`),
			attribute.StringSlice("notes", []string{
				"GET /api/v1/jwt/slice-rel-jwt/?jwt=slice-qjwt",
				"called user-svc:8088/api/v1/jwt/hostport-jwt/",
				"safe POST /api/v1/internal/token/verify and /api/v1/token/git/my-token and /50% text/plain",
			}),
		),
	)

	// RecordError writes an "exception" event with exception.message containing relative credential paths.
	span.RecordError(errors.New("request failed for /api/v1/jwt/rec-err-jwt/; retry /api/v1/token/rec-err-tok/quotas."))
	span.AddEvent("call /api/v1/jwt/event-name-jwt/", oteltrace.WithAttributes(
		attribute.String("message", "GET /api/v1/jwt/event-rel-jwt failed"),
		attribute.String("path", "/api/v1/token/event-rel-tok/quotas/"),
		attribute.String("parenthesized_url", "upstream (https://svc/api/v1/token/event-url-tok/quotas) returned 500"),
		attribute.String("safe_route", "POST /api/v1/internal/jwt/verify"),
	))
	span.SetStatus(codes.Error, "upstream failed on /api/v1/jwt/status-rel-jwt/ and /api/v1/token/status-rel-tok/quotas?apikey=status-ak")
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"span-name-jwt",
		"url-trailing-jwt", "url-code", "frag-secret",
		"target-trailing-jwt", "target-frag",
		"attr-rel-tok", "attr-json-jwt", "attr-paren-tok",
		"slice-rel-jwt", "slice-qjwt", "hostport-jwt",
		"rec-err-jwt", "rec-err-tok",
		"event-name-jwt", "event-rel-jwt", "event-rel-tok", "event-url-tok",
		"status-rel-jwt", "status-rel-tok", "status-ak",
	}

	// Verify span name.
	require.NotContains(t, ro.Name(), "span-name-jwt")
	require.Equal(t, "GET /api/v1/jwt/%5BREDACTED%5D/", ro.Name())

	// Verify all span attributes.
	attrs := make(map[string]attribute.Value)
	for _, kv := range ro.Attributes() {
		attrs[string(kv.Key)] = kv.Value
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "span attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	require.Contains(t, attrs["url.full"].AsString(), "keep=1")
	require.Contains(t, attrs["http.target"].AsString(), "plain=ok")
	require.Equal(t, "failed to get response, path:/api/v1/token/%5BREDACTED%5D/quotas, status:401", attrs["error.message"].AsString())
	require.Equal(t, `upstream rejected {"path":"/api/v1/jwt/%5BREDACTED%5D/"} and (/api/v1/token/%5BREDACTED%5D/quotas)`, attrs["detail"].AsString())
	require.Equal(t, "safe POST /api/v1/internal/token/verify and /api/v1/token/git/my-token and /50% text/plain", attrs["notes"].AsStringSlice()[2])

	// Verify all span events (including RecordError exception event and regular events).
	events := ro.Events()
	require.Len(t, events, 2)
	for _, ev := range events {
		for _, s := range secrets {
			require.NotContainsf(t, ev.Name, s, "event name leaked %q: %s", s, ev.Name)
		}
		for _, kv := range ev.Attributes {
			rendered := kv.Value.String()
			for _, s := range secrets {
				require.NotContainsf(t, rendered, s, "event %s attribute %s leaked %q: %s", ev.Name, kv.Key, s, rendered)
			}
		}
	}
	// Confirm safe internal route in event attribute was preserved.
	var sawSafeRoute bool
	for _, kv := range events[1].Attributes {
		if string(kv.Key) == "safe_route" {
			require.Equal(t, "POST /api/v1/internal/jwt/verify", kv.Value.AsString())
			sawSafeRoute = true
		}
	}
	require.True(t, sawSafeRoute)

	// Verify status description.
	for _, s := range secrets {
		require.NotContainsf(t, ro.Status().Description, s, "status description leaked %q: %s", s, ro.Status().Description)
	}
	require.Contains(t, ro.Status().Description, "/api/v1/jwt/%5BREDACTED%5D/")
	require.Contains(t, ro.Status().Description, "/api/v1/token/%5BREDACTED%5D/quotas")
}

func TestRedactingSpanProcessor_RedactsOAuthStateAcrossCasdoorPorticoAndStandaloneQuery(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "oauth-callbacks",
		oteltrace.WithAttributes(
			attribute.String("url.full", "https://hub.example.com/api/v1/callback/casdoor?code=casdoor-code&state=casdoor-state-secret&keep=1"),
			attribute.String("http.url", "https://hub.example.com/api/v1/callback/portico?code=portico-code&state=portico-state-secret&lang=zh"),
			attribute.String("http.target", "/api/v1/callback/portico?state=target-portico-state&flow=login"),
			attribute.String("url.query", "code=standalone-code&state=standalone-state-secret&page=2"),
			attribute.String("url.fragment", "/callback/casdoor?code=frag-route-code&state=frag-route-state&tab=profile"),
			attribute.String("http.route_fragment_url", "https://hub.example.com/#/callback/portico?code=hash-portico-code&state=hash-portico-state&view=home"),
			attribute.String("url.full_hash_jwt", "https://hub.example.com/#/api/v1/jwt/hash-jwt-secret/?state=hash-jwt-state&tab=1"),
		),
	)
	span.AddEvent("portico-callback", oteltrace.WithAttributes(
		attribute.String("url.query", "?STATE=event-state-secret&plain=ok"),
		attribute.String("url.fragment", "/oauth/callback?code=ev-frag-code&state=ev-frag-state&next=dashboard"),
		attribute.String("detail", "redirected to https://hub.example.com/api/v1/callback/portico?code=ev-code&state=ev-portico-state"),
	))
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"casdoor-code", "casdoor-state-secret",
		"portico-code", "portico-state-secret",
		"target-portico-state",
		"standalone-code", "standalone-state-secret",
		"frag-route-code", "frag-route-state",
		"hash-portico-code", "hash-portico-state",
		"hash-jwt-secret", "hash-jwt-state",
		"event-state-secret", "ev-frag-code", "ev-frag-state", "ev-code", "ev-portico-state",
	}

	attrs := make(map[string]string)
	for _, kv := range ro.Attributes() {
		rendered := kv.Value.String()
		attrs[string(kv.Key)] = rendered
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	require.Contains(t, attrs["url.full"], "keep=1")
	require.Contains(t, attrs["http.url"], "lang=zh")
	require.Contains(t, attrs["http.target"], "flow=login")
	require.Contains(t, attrs["url.query"], "page=2")
	require.Contains(t, attrs["url.fragment"], "/callback/casdoor?")
	require.Contains(t, attrs["url.fragment"], "tab=profile")
	require.Contains(t, attrs["http.route_fragment_url"], "view=home")
	require.Contains(t, attrs["url.full_hash_jwt"], "tab=1")

	events := ro.Events()
	require.Len(t, events, 1)
	for _, kv := range events[0].Attributes {
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "event attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
}

func TestRedactingSpanProcessor_RedactsGitlabShellHeaderAndParamStyleFragmentsWithQuestionMarks(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "gitlab-shell-and-param-fragments",
		oteltrace.WithAttributes(
			attribute.String("http.request.header.gitlab-shell-api-request", "eyJhbGciOiJIUzI1NiJ9.gitlab-shell-raw-jwt.sig1"),
			attribute.StringSlice("http.request.header.gitlab_shell_api_request", []string{"eyJhbGciOiJIUzI1NiJ9.gitlab-shell-slice-jwt.sig2"}),
			attribute.String("http.request.header.proxy-authorization", "Basic proxy-auth-secret"),
			attribute.String("url.full", "https://hub.example.com/#code=param-frag-code&state=param-frag-state&next=/home?tab=1"),
			attribute.String("http.url", "https://hub.example.com/#code=enc-frag-code&next=%2Fhome%3Ftab%3D2"),
			attribute.String("url.fragment", "code=standalone-q-code&state=standalone-q-state&next=/home?tab=3"),
		),
	)
	span.AddEvent("gitlab-shell-auth", oteltrace.WithAttributes(
		attribute.String("gitlab-shell-api-request", "eyJhbGciOiJIUzI1NiJ9.event-shell-jwt.sig3"),
		attribute.String("url.fragment", "state=ev-q-state&next=/dash?view=1"),
	))
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"gitlab-shell-raw-jwt", "gitlab-shell-slice-jwt", "proxy-auth-secret", "event-shell-jwt",
		"param-frag-code", "param-frag-state",
		"enc-frag-code",
		"standalone-q-code", "standalone-q-state",
		"ev-q-state",
	}

	attrs := make(map[string]attribute.Value)
	for _, kv := range ro.Attributes() {
		attrs[string(kv.Key)] = kv.Value
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	require.Equal(t, "[REDACTED]", attrs["http.request.header.gitlab-shell-api-request"].AsString())
	require.Equal(t, []string{"[REDACTED]"}, attrs["http.request.header.gitlab_shell_api_request"].AsStringSlice())
	require.Equal(t, "[REDACTED]", attrs["http.request.header.proxy-authorization"].AsString())
	require.Contains(t, attrs["url.full"].AsString(), "next=")
	require.Contains(t, attrs["http.url"].AsString(), "next=")
	require.Contains(t, attrs["url.fragment"].AsString(), "next=")

	events := ro.Events()
	require.Len(t, events, 1)
	for _, kv := range events[0].Attributes {
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "event attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
}

func TestRedactingSpanProcessor_RedactsPercentEncodedRelativeCredentialPaths(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "GET /api/v1%2Fjwt%2Fenc-name-jwt",
		oteltrace.WithAttributes(
			attribute.String("error.message", "request failed for /api/v1%2Fjwt%2Fenc-attr-jwt and /api/v1/token%2Fenc-attr-tok/quotas"),
			attribute.String("detail", "upstream %2Fapi%2Fv1%2Fjwt%2Fenc-lead-jwt/ returned 401"),
			attribute.String("benign", "progress /50% text/plain"),
		),
	)
	span.RecordError(errors.New("failed calling /api/v1%2Ftoken%2Fenc-err-tok%2Fquotas"))
	span.AddEvent("upstream", oteltrace.WithAttributes(
		attribute.String("path", "/api/v1%2fjwt%2fenc-ev-jwt"),
	))
	span.SetStatus(codes.Error, "rejected %2Fapi%2Fv1%2Ftoken%2Fenc-status-tok/quotas")
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"enc-name-jwt", "enc-attr-jwt", "enc-attr-tok", "enc-lead-jwt",
		"enc-err-tok", "enc-ev-jwt", "enc-status-tok",
	}
	for _, s := range secrets {
		require.NotContains(t, ro.Name(), s)
		require.NotContains(t, ro.Status().Description, s)
	}
	attrs := make(map[string]string)
	for _, kv := range ro.Attributes() {
		rendered := kv.Value.String()
		attrs[string(kv.Key)] = rendered
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	require.Equal(t, "progress /50% text/plain", attrs["benign"])
	for _, ev := range ro.Events() {
		for _, kv := range ev.Attributes {
			rendered := kv.Value.String()
			for _, s := range secrets {
				require.NotContainsf(t, rendered, s, "event %s attr %s leaked %q: %s", ev.Name, kv.Key, s, rendered)
			}
		}
	}
}

func TestRedactingSpanProcessor_RedactsRelativePathsContainingAbsoluteURLInQuery(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "relative-with-embedded-url",
		oteltrace.WithAttributes(
			attribute.String("error.message", "callback failed on /api/v1/callback/portico?code=outer-code-1&state=outer-state-1&next=https://example.org/home"),
			attribute.String("detail", "redirect /callback/casdoor?code=outer-code-2&state=outer-state-2&next=https://user:inner-pass@example.org/api/v1/jwt/inner-jwt?token=inner-tok"),
		),
	)
	span.RecordError(errors.New("rejected /callback/portico?code=err-outer-code&state=err-outer-state&next=https://example.org/app"))
	span.AddEvent("oauth-error", oteltrace.WithAttributes(
		attribute.String("detail", "failed /api/v1/callback/portico?code=ev-outer-code&state=ev-outer-state&next=https://example.org/dash"),
	))
	span.SetStatus(codes.Error, "oauth error at /callback/portico?code=status-outer-code&state=status-outer-state&next=https://example.org/done")
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"outer-code-1", "outer-state-1",
		"outer-code-2", "outer-state-2", "inner-pass", "inner-jwt", "inner-tok",
		"err-outer-code", "err-outer-state",
		"ev-outer-code", "ev-outer-state",
		"status-outer-code", "status-outer-state",
	}
	for _, s := range secrets {
		require.NotContains(t, ro.Status().Description, s)
	}
	for _, kv := range ro.Attributes() {
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "attribute %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	for _, ev := range ro.Events() {
		for _, kv := range ev.Attributes {
			rendered := kv.Value.String()
			for _, s := range secrets {
				require.NotContainsf(t, rendered, s, "event %s attr %s leaked %q: %s", ev.Name, kv.Key, s, rendered)
			}
		}
	}
}

func TestRedactingSpanProcessor_RedactsNestedURLsInStructuredURLAttributes(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	// Deeply nested URL exceeding maxNestedURLRedactionDepth must fail closed.
	deepNested := "https://a.test/?next=" + url.QueryEscape(
		"https://b.test/?next="+url.QueryEscape(
			"https://c.test/?next="+url.QueryEscape(
				"https://d.test/?next="+url.QueryEscape(
					"https://e.test/api/v1/jwt/deep-secret-jwt?token=deep-secret-tok",
				),
			),
		),
	)

	// Double-encoded nested URL inside next param.
	doubleEncoded := "https://example.org/callback?next=" + url.QueryEscape(
		url.QueryEscape("https://double-user:double-pass@example.org/api/v1/jwt/double-jwt?token=double-tok"),
	)

	// Malformed percent-encoded nested URL must fail closed.
	malformedNested := "https://example.org/callback?next=https%253A%252F%252Fmal-user%253Amal-pass%2540example.org%25ZZ"

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "structured-nested-urls",
		oteltrace.WithAttributes(
			attribute.String("url.full", "https://hub.example.org/callback/casdoor?code=struct-code-1&state=struct-state-1&next=https://struct-user:struct-pass@example.org/api/v1/jwt/struct-jwt?token=struct-tok&keep=1"),
			attribute.String("http.target", "/callback/casdoor?code=target-code&state=target-state&next="+url.QueryEscape("https://enc-user:enc-pass@example.org/api/v1/jwt/enc-jwt?token=enc-tok")),
			attribute.String("url.query", "next="+url.QueryEscape("/api/v1/token/nested-rel-tok/quotas?jwt=nested-rel-jwt")+"&email=alice@example.com&page=2"),
			attribute.String("url.fragment", "next="+url.QueryEscape("https://frag-user:frag-pass@example.org/api/v1/jwt/frag-jwt?token=frag-tok")),
			attribute.String("http.url", doubleEncoded),
			attribute.String("detail", "redirect failed: "+deepNested+" and "+malformedNested),
			attribute.String("benign_url", "https://hub.example.org/callback?next=https%3A%2F%2Fexample.org%2Fhome%3Ftab%3D1&email=alice@example.com"),
		),
	)
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"struct-code-1", "struct-state-1", "struct-user", "struct-pass", "struct-jwt", "struct-tok",
		"target-code", "target-state", "enc-user", "enc-pass", "enc-jwt", "enc-tok",
		"nested-rel-tok", "nested-rel-jwt",
		"frag-user", "frag-pass", "frag-jwt", "frag-tok",
		"double-user", "double-pass", "double-jwt", "double-tok",
		"deep-secret-jwt", "deep-secret-tok",
		"mal-user", "mal-pass",
	}

	attrs := make(map[string]string)
	for _, kv := range ro.Attributes() {
		rawRendered := kv.Value.String()
		attrs[string(kv.Key)] = rawRendered
		// Check both raw exported value and recursively URL-decoded forms so
		// encoded nested credentials cannot slip through.
		variants := []string{rawRendered}
		cur := rawRendered
		for i := 0; i < 4; i++ {
			dec, err := url.QueryUnescape(cur)
			if err != nil || dec == cur {
				break
			}
			variants = append(variants, dec)
			cur = dec
		}
		for _, rendered := range variants {
			for _, s := range secrets {
				require.NotContainsf(t, rendered, s, "attribute %s leaked %q (variant=%s)", kv.Key, s, rendered)
			}
		}
	}

	// Verify benign non-secret query parameters are preserved intact without redaction.
	require.Contains(t, attrs["url.query"], "email=alice%40example.com")
	require.Contains(t, attrs["url.query"], "page=2")
	require.Contains(t, attrs["benign_url"], "next=https%3A%2F%2Fexample.org%2Fhome%3Ftab%3D1")
	require.Contains(t, attrs["benign_url"], "email=alice%40example.com")
	require.NotContains(t, attrs["benign_url"], spanRedactedValue)
}

func TestRedactingSpanProcessor_MixedEncodingAndNestedEscapedCredentialPaths(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	nestedMixed := "https://example.org/api/v1/t%6Fken/nested-secret%2Fslash/quotas?keep=1"
	nestedMixedJWT := "https://example.org/api/v1/j%77t/nested-jwt%2Fpart/extra"
	doubleEncodedNested := url.QueryEscape(nestedMixed)

	tracer := tp.Tracer("test")
	_, span := tracer.Start(context.Background(), "mixed-encoding-paths",
		oteltrace.WithAttributes(
			attribute.String("url.full", "https://hub.example.org/api/v1/t%6Fken/direct-secret%2Fslash/quotas"),
			attribute.String("http.target", "/api/v1/j%77t/direct-jwt%2Fslash"),
			attribute.String("url.path", "/api/v1/token%2Fmerged-secret%2Fslash/quotas"),
			attribute.String("http.url", "https://hub.example.org/callback?next="+url.QueryEscape(nestedMixed)+"&alt="+url.QueryEscape(nestedMixedJWT)+"&merged="+url.QueryEscape("https://example.org/api/v1/token%2Fnested-merged%2Fslash/quotas")),
			attribute.String("url.query", "next="+url.QueryEscape(doubleEncodedNested)+"&safe=ok"),
			attribute.String("url.fragment", "/api/v1/t%6Fken/frag-secret%2Fslash/quotas?code=frag-code"),
			attribute.String("safe_internal", "https://hub.example.org/api/v1/internal/t%6Fken/verify"),
			attribute.String("safe_jwt_route", "https://hub.example.org/api/v1/j%77t/t%6Fken"),
			attribute.String("benign_nested_escaped", "https://hub.example.org/callback?next="+url.QueryEscape("https://example.org/docs/a%2Fb?tab=1")),
		),
	)
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	ro := ended[0]

	secrets := []string{
		"direct-secret", "direct-jwt", "merged-secret", "nested-merged",
		"nested-secret", "nested-jwt", "frag-secret", "frag-code",
		"slash",
	}

	attrs := make(map[string]string)
	for _, kv := range ro.Attributes() {
		rawRendered := kv.Value.String()
		attrs[string(kv.Key)] = rawRendered
		variants := []string{rawRendered}
		cur := rawRendered
		for i := 0; i < 4; i++ {
			dec, err := url.QueryUnescape(cur)
			if err != nil || dec == cur {
				break
			}
			variants = append(variants, dec)
			cur = dec
		}
		for _, rendered := range variants {
			for _, s := range secrets {
				require.NotContainsf(t, rendered, s, "attribute %s leaked %q (variant=%s)", kv.Key, s, rendered)
			}
		}
	}

	require.Contains(t, attrs["url.full"], "/quotas")
	require.NotContains(t, attrs["safe_internal"], spanRedactedValue)
	require.NotContains(t, attrs["safe_jwt_route"], spanRedactedValue)
	require.NotContains(t, attrs["benign_nested_escaped"], spanRedactedValue)
}

func TestRedactingSpanProcessor_UnicodePrefixNoPanicAndLinksRedaction(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewRedactingSpanProcessor(recorder)),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	// U+023A ('Ⱥ', 2 UTF-8 bytes) expands under Go's strings.ToLower to U+2C65
	// ('ⱥ', 3 UTF-8 bytes). Verify both the byte expansion itself and that
	// firstPathSepIndex / relative path scanning index directly into the original
	// string without panicking or leaking credentials.
	require.Greater(t, len(strings.ToLower("\u023a")), len("\u023a"))
	expandingPrefix := "\u023a\u023a\u023a\u023a"
	unicodeOnlySep := expandingPrefix + "%2F"
	require.Equal(t, len(expandingPrefix), firstPathSepIndex(unicodeOnlySep))
	unicodeEncCred := expandingPrefix + "%2Fapi%2Fv1%2Ftoken%2Funi-secret-1%2Fquotas"
	unicodeMixedCase := expandingPrefix + "%2fapi%2fv1%2fjwt%2funi-jwt-2"
	unicodeSlashCred := expandingPrefix + "/api/v1/token/uni-secret-3/quotas"

	// Create a parent span context so the child span carries a real Span Link.
	tracer := tp.Tracer("test")
	parentCtx, parentSpan := tracer.Start(context.Background(), "parent-span")
	parentSC := parentSpan.SpanContext()
	parentSpan.End()

	_, span := tracer.Start(parentCtx, "unicode "+unicodeOnlySep+" "+unicodeEncCred,
		oteltrace.WithLinks(oteltrace.Link{
			SpanContext: parentSC,
			Attributes: []attribute.KeyValue{
				attribute.String("authorization", "Bearer link-bearer-secret"),
				attribute.StringSlice("http.request.header.cookie", []string{"session=link-cookie-1", "token=link-cookie-2"}),
				attribute.String("url.full", "https://hub.example.org/api/v1/t%6Fken/link-url-secret%2Fslash/quotas?jwt=link-query-jwt"),
				attribute.StringSlice("detail.urls", []string{
					"failed " + unicodeMixedCase,
					"https://link-user:link-pass@example.org/api/v1/jwt/link-slice-jwt",
				}),
				attribute.String("safe.label", "keep-me"),
			},
		}),
		oteltrace.WithAttributes(
			attribute.String("unicode.only", unicodeOnlySep),
			attribute.String("unicode.enc", unicodeEncCred),
			attribute.String("unicode.lower", unicodeMixedCase),
			attribute.String("unicode.slash", unicodeSlashCred),
		),
	)
	span.AddEvent("ev "+unicodeOnlySep, oteltrace.WithAttributes(
		attribute.String("msg", "hit "+unicodeEncCred),
	))
	span.SetStatus(codes.Error, "err "+unicodeOnlySep+" "+unicodeSlashCred)
	span.End()

	ended := recorder.Ended()
	require.Len(t, ended, 2)
	ro := ended[1]

	secrets := []string{
		"uni-secret-1", "uni-jwt-2", "uni-secret-3",
		"link-bearer-secret", "link-cookie-1", "link-cookie-2",
		"link-url-secret", "link-query-jwt", "link-user", "link-pass", "link-slice-jwt",
	}

	for _, s := range secrets {
		require.NotContains(t, ro.Name(), s)
		require.NotContains(t, ro.Status().Description, s)
	}
	for _, kv := range ro.Attributes() {
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "attr %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	for _, ev := range ro.Events() {
		for _, kv := range ev.Attributes {
			rendered := kv.Value.String()
			for _, s := range secrets {
				require.NotContainsf(t, rendered, s, "event attr %s leaked %q: %s", kv.Key, s, rendered)
			}
		}
	}

	links := ro.Links()
	require.Len(t, links, 1)
	linkAttrs := make(map[string]attribute.Value)
	for _, kv := range links[0].Attributes {
		linkAttrs[string(kv.Key)] = kv.Value
		rendered := kv.Value.String()
		for _, s := range secrets {
			require.NotContainsf(t, rendered, s, "link attr %s leaked %q: %s", kv.Key, s, rendered)
		}
	}
	require.Equal(t, spanRedactedValue, linkAttrs["authorization"].AsString())
	require.Equal(t, []string{spanRedactedValue, spanRedactedValue}, linkAttrs["http.request.header.cookie"].AsStringSlice())
	require.Equal(t, "keep-me", linkAttrs["safe.label"].AsString())
}
