package common

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type imageRoundTripFunc func(*http.Request) (*http.Response, error)

func (f imageRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type imageReadError struct{}

func (imageReadError) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (imageReadError) Close() error             { return nil }

func TestValidateImageURLGenericContentType(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n")
	jpeg := []byte("\xff\xd8\xff")
	tests := []struct {
		name, headType string
		body           []byte
		getStatus      int
		getError       bool
		readError      bool
		wantError      bool
	}{
		{name: "generic PNG", headType: "application/octet-stream", body: png},
		{name: "partial PNG", headType: "application/octet-stream", body: png, getStatus: http.StatusPartialContent},
		{name: "generic JPEG with parameters", headType: "application/octet-stream; charset=binary", body: jpeg},
		{name: "missing type PNG", body: png},
		{name: "missing type JPEG", body: jpeg},
		{name: "non image", headType: "application/octet-stream", body: []byte("hello"), wantError: true},
		{name: "GIF", headType: "application/octet-stream", body: []byte("GIF89a"), wantError: true},
		{name: "empty", headType: "application/octet-stream", wantError: true},
		{name: "short signature", headType: "application/octet-stream", body: png[:4], wantError: true},
		{name: "GET redirect", headType: "application/octet-stream", getStatus: 302, wantError: true},
		{name: "GET failure status", headType: "application/octet-stream", getStatus: 404, wantError: true},
		{name: "GET network failure", headType: "application/octet-stream", getError: true, wantError: true},
		{name: "GET read failure", headType: "application/octet-stream", readError: true, wantError: true},
		{name: "explicitly unsupported", headType: "text/html", body: png, wantError: true},
		{name: "existing accepted type", headType: "image/png", body: []byte("not an image")},
		{name: "bounded body", headType: "application/octet-stream", body: append(append([]byte{}, png...), bytes.Repeat([]byte("x"), 1024)...)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldHost, oldPort, oldClient := imageHostValidator, imagePortValidator, imageHTTPClient
			t.Cleanup(func() { imageHostValidator, imagePortValidator, imageHTTPClient = oldHost, oldPort, oldClient })
			imageHostValidator = func(string) error { return nil }
			imagePortValidator = func(string) error { return nil }
			gets := 0
			reader := bytes.NewReader(tt.body)
			imageHTTPClient = &http.Client{Transport: imageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody, Request: req}
				if req.Method == http.MethodHead {
					resp.Header.Set("Content-Type", tt.headType)
					return resp, nil
				}
				gets++
				require.Equal(t, http.MethodGet, req.Method)
				require.Equal(t, "bytes=0-511", req.Header.Get("Range"))
				if tt.getError {
					return nil, errors.New("network failed")
				}
				if tt.getStatus != 0 {
					resp.StatusCode = tt.getStatus
				}
				resp.Body = io.NopCloser(reader)
				if tt.readError {
					resp.Body = imageReadError{}
				}
				return resp, nil
			}), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			err := ValidateImageURL("https://example.com/image")
			if tt.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if tt.headType == "text/html" || tt.headType == "image/png" {
				require.Zero(t, gets)
			} else {
				require.Equal(t, 1, gets)
			}
			if tt.name == "bounded body" {
				require.Equal(t, int64(512), reader.Size()-int64(reader.Len()))
			}
		})
	}
}

func TestValidateHeader(t *testing.T) {
	tests := []struct {
		name        string
		key         string
		value       string
		expectError bool
		errorMsg    string
	}{
		{
			name:  "valid header",
			key:   "X-API-Key",
			value: "secret",
		},
		{
			name:        "invalid header name",
			key:         "Bad Header",
			value:       "secret",
			expectError: true,
			errorMsg:    "invalid header name",
		},
		{
			name:        "invalid header value",
			key:         "X-API-Key",
			value:       "bad\r\nvalue",
			expectError: true,
			errorMsg:    "invalid header value",
		},
		{
			name:        "unsafe header",
			key:         "Host",
			value:       "example.com",
			expectError: true,
			errorMsg:    "unsafe header",
		},
		{
			name:        "unsafe header with whitespace",
			key:         " Transfer-Encoding ",
			value:       "chunked",
			expectError: true,
			errorMsg:    "unsafe header",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateHeader(tt.key, tt.value)
			if tt.expectError {
				if err == nil {
					t.Fatalf("ValidateHeader() expected error but got none")
				}
				if tt.errorMsg != "" && err.Error() != tt.errorMsg {
					t.Fatalf("ValidateHeader() error = %q, want %q", err.Error(), tt.errorMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateHeader() unexpected error = %v", err)
			}
		})
	}
}

func TestValidateURLFormat(t *testing.T) {
	tests := []struct {
		name        string
		urlString   string
		expectError bool
		errorMsg    string
	}{
		{
			name:        "valid http url",
			urlString:   "http://example.com",
			expectError: false,
		},
		{
			name:        "valid https url",
			urlString:   "https://example.com",
			expectError: false,
		},
		{
			name:        "valid url with path",
			urlString:   "https://example.com/path",
			expectError: false,
		},
		{
			name:        "valid url with query parameters",
			urlString:   "https://example.com/path?param=value",
			expectError: false,
		},
		{
			name:        "valid url with fragment",
			urlString:   "https://example.com/path#fragment",
			expectError: false,
		},
		{
			name:        "valid url with port",
			urlString:   "https://example.com:8080",
			expectError: false,
		},
		{
			name:        "valid ftp url",
			urlString:   "ftp://ftp.example.com",
			expectError: false,
		},
		{
			name:        "valid ssh url",
			urlString:   "ssh://user@example.com",
			expectError: false,
		},
		{
			name:        "valid git url",
			urlString:   "git://github.com/user/repo.git",
			expectError: false,
		},
		{
			name:        "empty url",
			urlString:   "",
			expectError: true,
			errorMsg:    "url is empty",
		},
		{
			name:        "url without scheme",
			urlString:   "example.com",
			expectError: true,
			errorMsg:    "url must have a scheme",
		},
		{
			name:        "url with empty scheme",
			urlString:   "://example.com",
			expectError: true,
		},
		{
			name:        "url without host",
			urlString:   "http://",
			expectError: true,
			errorMsg:    "url must have a host",
		},
		{
			name:        "url with empty host",
			urlString:   "http:///path",
			expectError: true,
			errorMsg:    "url must have a host",
		},
		{
			name:        "malformed url with spaces",
			urlString:   "http://example com",
			expectError: true,
		},
		{
			name:        "url with only scheme",
			urlString:   "http:",
			expectError: true,
			errorMsg:    "url must have a host",
		},
		{
			name:        "url with scheme and colon only",
			urlString:   "http:",
			expectError: true,
			errorMsg:    "url must have a host",
		},
		{
			name:        "url with scheme and double slash but no host",
			urlString:   "http://",
			expectError: true,
			errorMsg:    "url must have a host",
		},
		{
			name:        "url with scheme and path but no host",
			urlString:   "http:///path",
			expectError: true,
			errorMsg:    "url must have a host",
		},
		{
			name:        "valid url with ip address",
			urlString:   "http://192.168.1.1",
			expectError: false,
		},
		{
			name:        "valid url with ip address and port",
			urlString:   "http://192.168.1.1:8080",
			expectError: false,
		},
		{
			name:        "valid url with localhost",
			urlString:   "http://localhost:3000",
			expectError: false,
		},
		{
			name:        "valid url with subdomain",
			urlString:   "https://api.example.com",
			expectError: false,
		},
		{
			name:        "valid url with multiple subdomains",
			urlString:   "https://www.api.example.com",
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateURLFormat(tt.urlString)

			if tt.expectError {
				if err == nil {
					t.Errorf("ValidateURLFormat() expected error but got none")
					return
				}
				if tt.errorMsg != "" && err.Error() != tt.errorMsg {
					t.Errorf("ValidateURLFormat() error = %v, want error containing %v", err.Error(), tt.errorMsg)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateURLFormat() unexpected error = %v", err)
				}
			}
		})
	}
}

func TestValidateImageURL(t *testing.T) {
	t.Run("format validation without server", func(t *testing.T) {
		tests := []struct {
			name        string
			urlString   string
			expectError bool
			errorMsg    string
		}{
			{
				name:        "empty url",
				urlString:   "",
				expectError: true,
				errorMsg:    "url is empty",
			},
			{
				name:        "non-http scheme",
				urlString:   "ftp://example.com/avatar.jpg",
				expectError: true,
				errorMsg:    "url scheme must be http or https",
			},
			{
				name:        "url without scheme",
				urlString:   "//example.com/avatar.jpg",
				expectError: true,
				errorMsg:    "url scheme must be http or https",
			},
			{
				name:        "relative url - logout attack",
				urlString:   "/logout",
				expectError: true,
				errorMsg:    "url scheme must be http or https",
			},
			{
				name:        "relative path with extension",
				urlString:   "/images/avatar.jpg",
				expectError: true,
				errorMsg:    "url scheme must be http or https",
			},
			{
				name:        "url without host",
				urlString:   "https:///avatar.jpg",
				expectError: true,
				errorMsg:    "url must have a host",
			},
			{
				name:        "malformed url",
				urlString:   "https://ex ample.com/avatar.jpg",
				expectError: true,
			},
			{
				name:        "private IP - 127.0.0.1",
				urlString:   "http://127.0.0.1/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "private IP - 10.0.0.1",
				urlString:   "https://10.0.0.1/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "private IP - 192.168.1.1",
				urlString:   "https://192.168.1.1/avatar.png",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "link-local IP - 169.254.169.254",
				urlString:   "http://169.254.169.254/latest/meta-data/",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "loopback IPv6",
				urlString:   "http://[::1]/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "NAT64 address embedding link-local metadata IP",
				urlString:   "http://[64:ff9b::a9fe:a9fe]/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "6to4 address embedding private IP",
				urlString:   "http://[2002:ac10:fe01::]/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "Teredo address embedding private client IP",
				urlString:   "http://[2001:0:4136:e378:8000:63bf:3f57:fefe]/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "IPv4-mapped IPv6 private address",
				urlString:   "http://[::ffff:10.0.0.1]/avatar.jpg",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "shared address space metadata endpoint",
				urlString:   "http://100.100.200.200/latest/meta-data/",
				expectError: true,
				errorMsg:    "image url must not be a private or internal IP address",
			},
			{
				name:        "blocked port 22",
				urlString:   "http://203.0.113.1:22/avatar.jpg",
				expectError: true,
				errorMsg:    "image url port must be 80 or 443, got 22",
			},
			{
				name:        "blocked port 6379",
				urlString:   "http://203.0.113.1:6379/avatar.jpg",
				expectError: true,
				errorMsg:    "image url port must be 80 or 443, got 6379",
			},
			{
				name:        "blocked port 5432",
				urlString:   "https://203.0.113.1:5432/avatar.jpg",
				expectError: true,
				errorMsg:    "image url port must be 80 or 443, got 5432",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				err := ValidateImageURL(tt.urlString)
				if tt.expectError {
					if err == nil {
						t.Errorf("ValidateImageURL() expected error but got none")
						return
					}
					if tt.errorMsg != "" && err.Error() != tt.errorMsg {
						t.Errorf("ValidateImageURL() error = %v, want error containing %v", err.Error(), tt.errorMsg)
					}
				} else {
					if err != nil {
						t.Errorf("ValidateImageURL() unexpected error = %v", err)
					}
				}
			})
		}
	})

	t.Run("content type validation with HTTP server", func(t *testing.T) {
		tests := []struct {
			name         string
			contentType  string
			statusCode   int
			expectError  bool
			errorContain string
		}{
			{
				name:        "valid image/png",
				contentType: "image/png",
			},
			{
				name:        "valid image/jpeg",
				contentType: "image/jpeg",
			},
			{
				name:        "valid image/png with charset",
				contentType: "image/png; charset=utf-8",
			},
			{
				name:         "non-image content type text/html",
				contentType:  "text/html",
				expectError:  true,
				errorContain: "must be image/png or image/jpeg",
			},
			{
				name:         "non-image content type image/gif",
				contentType:  "image/gif",
				expectError:  true,
				errorContain: "must be image/png or image/jpeg",
			},
			{
				name:         "non-image content type image/svg+xml",
				contentType:  "image/svg+xml",
				expectError:  true,
				errorContain: "must be image/png or image/jpeg",
			},
			{
				name:         "server returns 404",
				statusCode:   404,
				contentType:  "image/png",
				expectError:  true,
				errorContain: "status 404",
			},
			{
				name:         "server returns 500",
				statusCode:   500,
				contentType:  "image/png",
				expectError:  true,
				errorContain: "status 500",
			},
			{
				name:         "server returns 301 redirect",
				statusCode:   301,
				contentType:  "image/png",
				expectError:  true,
				errorContain: "redirect status 301",
			},
			{
				name:         "server returns 302 redirect",
				statusCode:   302,
				contentType:  "image/png",
				expectError:  true,
				errorContain: "redirect status 302",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodHead {
						t.Errorf("expected HEAD request, got %s", r.Method)
					}
					if tt.statusCode > 0 {
						w.WriteHeader(tt.statusCode)
					}
					if tt.contentType != "" {
						w.Header().Set("Content-Type", tt.contentType)
					}
				}))
				defer server.Close()

				origValidator := imageHostValidator
				imageHostValidator = func(host string) error { return nil }
				origPortValidator := imagePortValidator
				imagePortValidator = func(port string) error { return nil }
				origClient := imageHTTPClient
				imageHTTPClient = server.Client()
				defer func() { imageHTTPClient = origClient }()
				defer func() { imagePortValidator = origPortValidator }()
				defer func() { imageHostValidator = origValidator }()

				err := ValidateImageURL(server.URL)
				if tt.expectError {
					if err == nil {
						t.Errorf("ValidateImageURL() expected error but got none")
						return
					}
					if tt.errorContain != "" && !strings.Contains(err.Error(), tt.errorContain) {
						t.Errorf("ValidateImageURL() error = %v, want error containing %v", err.Error(), tt.errorContain)
					}
				} else {
					if err != nil {
						t.Errorf("ValidateImageURL() unexpected error = %v", err)
					}
				}
			})
		}
	})
}

func TestExtractURLPath(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     string
	}{
		{
			name:     "endpoint with path",
			endpoint: "https://api.example.com/v1/videos",
			want:     "/v1/videos",
		},
		{
			name:     "endpoint with path and query",
			endpoint: "https://api.example.com/v1/videos?api-version=2026-01-01",
			want:     "/v1/videos",
		},
		{
			name:     "endpoint with surrounding spaces",
			endpoint: "  https://api.example.com/v1/videos  ",
			want:     "/v1/videos",
		},
		{
			name:     "endpoint without path",
			endpoint: "https://api.example.com",
			want:     "",
		},
		{
			name:     "empty endpoint",
			endpoint: "",
			want:     "",
		},
		{
			name:     "invalid endpoint",
			endpoint: "://bad-url",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractURLPath(tt.endpoint); got != tt.want {
				t.Errorf("ExtractURLPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestJoinURLPath(t *testing.T) {
	tests := []struct {
		name  string
		base  string
		elems []string
		want  string
	}{
		{
			name:  "append segments",
			base:  "/v1/videos",
			elems: []string{"vid_123", "content"},
			want:  "/v1/videos/vid_123/content",
		},
		{
			name:  "trim duplicate slashes",
			base:  "/v1/videos/",
			elems: []string{"/vid_123/", "/content/"},
			want:  "/v1/videos/vid_123/content",
		},
		{
			name:  "skip empty segments",
			base:  "/v1/videos",
			elems: []string{"", "vid_123"},
			want:  "/v1/videos/vid_123",
		},
		{
			name:  "empty base",
			base:  "",
			elems: []string{"vid_123"},
			want:  "/vid_123",
		},
		{
			name:  "empty result",
			base:  "",
			elems: []string{"", "/"},
			want:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := JoinURLPath(tt.base, tt.elems...); got != tt.want {
				t.Errorf("JoinURLPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractHostname(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   string
	}{
		{
			name:   "https host without port",
			target: "https://csgbot.example.com",
			want:   "csgbot.example.com",
		},
		{
			name:   "https host with port",
			target: "https://csgbot.example.com:8070",
			want:   "csgbot.example.com",
		},
		{
			name:   "plain host",
			target: "csgbot.internal",
			want:   "csgbot.internal",
		},
		{
			name:   "host with port and path",
			target: "csgbot.example.com:8070/api/v1/chat",
			want:   "csgbot.example.com",
		},
		{
			name:   "host with path",
			target: "csgbot.internal/chat",
			want:   "csgbot.internal",
		},
		{
			name:   "localhost with port",
			target: "localhost:8070",
			want:   "localhost",
		},
		{
			name:   "empty host",
			target: "",
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExtractHostname(tt.target); got != tt.want {
				t.Errorf("ExtractHostname() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsPrivateIP(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		// Plain IPv4.
		{name: "loopback IPv4", ip: "127.0.0.1", want: true},
		{name: "private 10/8", ip: "10.1.2.3", want: true},
		{name: "private 172.16/12", ip: "172.16.0.1", want: true},
		{name: "private 192.168/16", ip: "192.168.1.1", want: true},
		{name: "link-local metadata", ip: "169.254.169.254", want: true},
		{name: "multicast IPv4", ip: "224.0.0.1", want: true},
		{name: "this network 0.0.0.0", ip: "0.0.0.0", want: true},
		{name: "this network 0.1.2.3", ip: "0.1.2.3", want: true},
		{name: "shared address space CGNAT", ip: "100.64.0.1", want: true},
		{name: "shared address space alibaba metadata", ip: "100.100.200.200", want: true},
		{name: "shared address space boundary", ip: "100.127.255.255", want: true},
		{name: "reserved 240/4", ip: "240.0.0.1", want: true},
		{name: "broadcast", ip: "255.255.255.255", want: true},
		{name: "public 8.8.8.8", ip: "8.8.8.8", want: false},
		{name: "public 1.1.1.1", ip: "1.1.1.1", want: false},
		{name: "public 100.128.0.1 outside CGNAT", ip: "100.128.0.1", want: false},

		// IPv6 without embedded IPv4.
		{name: "loopback IPv6", ip: "::1", want: true},
		{name: "unique local fc00::/7", ip: "fc00::1", want: true},
		{name: "unique local fd12::1", ip: "fd12::1", want: true},
		{name: "link-local fe80::1", ip: "fe80::1", want: true},
		{name: "multicast IPv6", ip: "ff02::1", want: true},
		{name: "unspecified IPv6", ip: "::", want: true},
		{name: "public IPv6", ip: "2606:4700::1111", want: false},

		// IPv4-mapped IPv6 (::ffff:0:0/96).
		{name: "IPv4-mapped loopback", ip: "::ffff:127.0.0.1", want: true},
		{name: "IPv4-mapped private", ip: "::ffff:10.0.0.1", want: true},
		{name: "IPv4-mapped link-local", ip: "::ffff:169.254.169.254", want: true},
		{name: "IPv4-mapped public", ip: "::ffff:8.8.8.8", want: false},

		// NAT64 (64:ff9b::/96).
		{name: "NAT64 embedding metadata endpoint", ip: "64:ff9b::a9fe:a9fe", want: true},
		{name: "NAT64 embedding 10.0.0.1", ip: "64:ff9b::a00:1", want: true},
		{name: "NAT64 embedding 192.168.0.1", ip: "64:ff9b::c0a8:1", want: true},
		{name: "NAT64 embedding 127.0.0.1", ip: "64:ff9b::7f00:1", want: true},
		{name: "NAT64 embedding public IPv4", ip: "64:ff9b::808:808", want: false},
		{name: "similar prefix not NAT64", ip: "64:ff9c::a9fe:a9fe", want: false},

		// 6to4 (2002::/16).
		{name: "6to4 embedding 10.0.0.1", ip: "2002:a00:1::", want: true},
		{name: "6to4 embedding 172.16.254.1", ip: "2002:ac10:fe01::", want: true},
		{name: "6to4 embedding 192.168.0.1", ip: "2002:c0a8:1::", want: true},
		{name: "6to4 embedding metadata endpoint", ip: "2002:a9fe:a9fe::", want: true},
		{name: "6to4 embedding public 8.8.8.8", ip: "2002:808:808::", want: false},

		// Teredo (2001::/32).
		{name: "Teredo with private client IPv4", ip: "2001:0:4136:e378:8000:63bf:3f57:fefe", want: true},
		{name: "Teredo with loopback client IPv4", ip: "2001:0:4136:e378:8000:63bf:8080:8080", want: true},
		{name: "Teredo with public server and client", ip: "2001:0:4136:e378:8000:63bf:3fff:fdd2", want: false},
		{name: "Teredo with private server IPv4", ip: "2001:0:c0a8:1:8000:63bf:3fff:fdd2", want: true},

		// Other 2001::/ reserved ranges must not be mistaken for Teredo.
		{name: "documentation 2001:db8::", ip: "2001:db8::a9fe:a9fe", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip := net.ParseIP(tt.ip)
			if ip == nil {
				t.Fatalf("net.ParseIP(%q) failed", tt.ip)
			}
			if got := isPrivateIP(ip); got != tt.want {
				t.Errorf("isPrivateIP(%s) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}

	t.Run("nil address is treated as private", func(t *testing.T) {
		if !isPrivateIP(nil) {
			t.Error("isPrivateIP(nil) = false, want true")
		}
	})
}

func TestValidatePublicURL(t *testing.T) {
	for _, valid := range []string{"https://93.184.216.34/a.mp4", "http://93.184.216.34:80/a.wav", "https://93.184.216.34:443/a.png"} {
		require.NoError(t, ValidatePublicURL(valid), valid)
	}
	for _, invalid := range []string{
		"",
		"/etc/passwd",
		"file:///etc/passwd",
		"ftp://93.184.216.34/a.png",
		"http://127.0.0.1/a.png",
		"http://10.0.0.8/a.png",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]/a.png",
		"https://93.184.216.34:6443/a.png",
	} {
		require.Error(t, ValidatePublicURL(invalid), invalid)
	}
}

func TestStripQueryParams_ValidAndMalformed(t *testing.T) {
	tests := []struct {
		name     string
		rawQuery string
		want     string
	}{
		{
			name:     "empty query",
			rawQuery: "",
			want:     "",
		},
		{
			name:     "unrelated valid query preserves original encoding",
			rawQuery: "page=2&search=a%2Fb",
			want:     "page=2&search=a%2Fb",
		},
		{
			name:     "strips jwt and jwt_token from valid query",
			rawQuery: "jwt=secret&keep=1&jwt_token=secret2",
			want:     "keep=1",
		},
		{
			name:     "strips uppercase and percent-encoded auth keys",
			rawQuery: "JWT=secret&%6Awt_token=secret2&keep=1",
			want:     "keep=1",
		},
		{
			name:     "malformed percent escape in sibling param fails closed without leaking jwt",
			rawQuery: "jwt=secret&x=%ZZ&keep=1",
			want:     "keep=1",
		},
		{
			name:     "malformed percent escape inside jwt value fails closed",
			rawQuery: "jwt=secret%&keep=1",
			want:     "keep=1",
		},
		{
			name:     "malformed bare percent in key drops ambiguous segment and strips jwt",
			rawQuery: "jwt%ZZ=secret&jwt_token=secret2&keep=1",
			want:     "keep=1",
		},
		{
			name:     "semicolon separator strips jwt before semicolon",
			rawQuery: "jwt=secret;keep=1",
			want:     "keep=1",
		},
		{
			name:     "semicolon separator strips jwt_token after semicolon",
			rawQuery: "keep=1;jwt_token=secret2",
			want:     "keep=1",
		},
		{
			name:     "mixed ampersand semicolon and percent-encoded key",
			rawQuery: "a=1;%6awt=secret&bad=100%;jwt_token=secret2&b=2",
			want:     "a=1&b=2",
		},
		{
			name:     "completely malformed query fails closed to empty",
			rawQuery: "jwt=secret&%",
			want:     "",
		},
		{
			name:     "malformed unrelated query never passes raw unvalidated query through",
			rawQuery: "x=%ZZ",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := StripQueryParams(tt.rawQuery, "jwt", "jwt_token")
			require.Equal(t, tt.want, got)
			require.NotContains(t, got, "secret")

			u := &url.URL{Path: "/callback", RawQuery: tt.rawQuery}
			StripAuthQueryParams(u)
			require.Equal(t, tt.want, u.RawQuery)
			require.NotContains(t, u.RawQuery, "secret")
		})
	}
}

func TestStripAuthAndUntrustedIdentityHeaders(t *testing.T) {
	header := http.Header{
		"Authorization":            []string{"Bearer caller-jwt"},
		"Proxy-Authorization":      []string{"Basic secret"},
		"Cookie":                   []string{"opencsg_jwt_session=secret"},
		"X-Api-Key":                []string{"x-key"},
		"Api-Key":                  []string{"api-key"},
		"authorization":            []string{"Bearer non-canonical"},
		"User-Id":                  []string{"1"},
		"User-Name":                []string{"forged"},
		"User-Token":               []string{"forged-tok"},
		"User-Email":               []string{"forged@example.com"},
		"User-Uuid":                []string{"forged-uuid"},
		"X-Academy-User-Uuid":      []string{"forged-academy"},
		"Isadmin":                  []string{"true"},
		"X-Admin":                  []string{"true"},
		"X-Admin-Authorized":       []string{"true"},
		"X-Admin-Role":             []string{"superadmin"},
		"X-Admin-User":             []string{"root"},
		"X-Csg-User-Uuid":          []string{"forged-csg-uuid"},
		"X-Csg-User-Name":          []string{"forged-csg-name"},
		"X-Csg-User-Token":         []string{"forged-csg-token"},
		"X-Csg-User-Role":          []string{"superadmin"},
		"X-Csg-Acp-User":           []string{"forged-acp"},
		"X-Csg-Desktop-Credential": []string{"forged-desktop"},
		"X-Csg-Access-Token":       []string{"forged-access"},
		"X-Csghub-Actor-Id":        []string{"forged-actor"},
		"X-Csghub-Actor-Name":      []string{"forged-actor-name"},
		"X-Csghub-Decision-Id":     []string{"forged-decision"},
		"X-Csghub-Policy-Version":  []string{"forged-policy"},
		"X-Csghub-Role":            []string{"forged-role"},
		"X-Csghub-Agent-Auth-Mode": []string{"user-token"},
		"X-Opencsg-User-Uuid":      []string{"forged-opencsg"},
		"X-User-Token":             []string{"forged-x-user"},
		"X-Csg-Agent-Name":         []string{"client-selected-agent"},
		"X-Csg-Session-Id":         []string{"client-session-1"},
		"User-Agent":               []string{"csghub-test-agent/1.0"},
		"X-Csg-Request-Id":         []string{"req-123"},
		"X-Csg-Client-Id":          []string{"client-123"},
		"Content-Type":             []string{"application/json"},
	}

	StripAuthHeaders(header)
	StripUntrustedIdentityHeaders(header)

	for _, stripped := range []string{
		"Authorization", "Proxy-Authorization", "Cookie", "X-Api-Key", "Api-Key",
		"User-Id", "User-Name", "User-Token", "User-Email", "User-UUID",
		"X-Academy-User-Uuid", "isadmin", "X-Admin", "X-Admin-Authorized", "X-Admin-Role", "X-Admin-User",
		"X-CSG-User-UUID", "X-CSG-User-Name", "X-CSG-User-Token", "X-CSG-User-Role",
		"X-CSG-ACP-User", "X-CSG-Desktop-Credential", "X-CSG-Access-Token",
		"X-CSGHub-Actor-ID", "X-CSGHub-Actor-Name", "X-CSGHub-Decision-ID", "X-CSGHub-Policy-Version",
		"X-CSGHub-Role", "X-CSGHub-Agent-Auth-Mode",
		"X-Opencsg-User-Uuid", "X-User-Token",
	} {
		require.Empty(t, header.Get(stripped), stripped)
	}
	require.Empty(t, map[string][]string(header)["authorization"])

	// CodeAdapter reads client-selected X-CSG-Agent-Name and X-CSG-Session-Id
	// after StripUntrustedIdentityHeaders, so they must survive it.
	require.Equal(t, "client-selected-agent", header.Get("X-CSG-Agent-Name"))
	require.Equal(t, "client-session-1", header.Get("X-CSG-Session-Id"))
	require.Equal(t, "csghub-test-agent/1.0", header.Get("User-Agent"))
	require.Equal(t, "req-123", header.Get("X-CSG-Request-Id"))
	require.Equal(t, "client-123", header.Get("X-CSG-Client-ID"))
	require.Equal(t, "application/json", header.Get("Content-Type"))
}

func TestStripAgentContextHeaders(t *testing.T) {
	header := http.Header{
		"X-Csg-Agent-Name":               []string{"forged-agent"},
		"X-Csg-Agent-Protocol":           []string{"2"},
		"X-Csg-Agent-Execution-Id":       []string{"exec-1"},
		"X-Csg-Agent-Runtime-Id":         []string{"rt-1"},
		"X-Csg-Agent-Runtime-Generation": []string{"7"},
		"X-Csg-Agent-Request-Hash":       []string{"hash-1"},
		"X-Csg-Session-Id":               []string{"sess-1"},
		"X-Csghub-Role":                  []string{"admin"},
		"X-Csghub-Agent-Auth-Mode":       []string{"user-token"},
		"X-Csghub-Base-Url":              []string{"https://evil.example"},
		"User-Agent":                     []string{"csghub-test-agent/1.0"},
		"X-Csg-Request-Id":               []string{"req-123"},
		"X-Csg-Client-Id":                []string{"client-123"},
		"Content-Type":                   []string{"application/json"},
	}

	StripAgentContextHeaders(header)

	for _, stripped := range []string{
		"X-CSG-Agent-Name",
		"X-CSG-Agent-Protocol",
		"X-CSG-Agent-Execution-ID",
		"X-CSG-Agent-Runtime-ID",
		"X-CSG-Agent-Runtime-Generation",
		"X-CSG-Agent-Request-Hash",
		"X-CSG-Session-Id",
		"X-CSGHub-Role",
		"X-CSGHub-Agent-Auth-Mode",
		"X-CSGHub-Base-URL",
	} {
		require.Empty(t, header.Get(stripped), stripped)
	}
	require.Equal(t, "csghub-test-agent/1.0", header.Get("User-Agent"))
	require.Equal(t, "req-123", header.Get("X-CSG-Request-Id"))
	require.Equal(t, "client-123", header.Get("X-CSG-Client-ID"))
	require.Equal(t, "application/json", header.Get("Content-Type"))
}

func TestExtractQueryParamFold(t *testing.T) {
	tests := []struct {
		name          string
		rawQuery      string
		key           string
		wantValue     string
		wantPresent   bool
		wantMalformed bool
	}{
		{
			name:     "empty query",
			rawQuery: "",
			key:      "jwt",
		},
		{
			name:     "empty key",
			rawQuery: "jwt=tok",
			key:      "   ",
		},
		{
			name:     "unrelated query and jwt_token does not match jwt",
			rawQuery: "jwt_token=cb&keep=1",
			key:      "jwt",
		},
		{
			name:        "exact lowercase",
			rawQuery:    "jwt=tok1&keep=1",
			key:         "jwt",
			wantValue:   "tok1",
			wantPresent: true,
		},
		{
			name:        "uppercase key",
			rawQuery:    "JWT=tok-upper&keep=1",
			key:         "jwt",
			wantValue:   "tok-upper",
			wantPresent: true,
		},
		{
			name:        "mixed-case key with percent-encoded value",
			rawQuery:    "Jwt=a%2Bb%3Dc&keep=1",
			key:         "jwt",
			wantValue:   "a+b=c",
			wantPresent: true,
		},
		{
			name:        "percent-encoded key",
			rawQuery:    "%6a%77%74=tok-encoded&keep=1",
			key:         "jwt",
			wantValue:   "tok-encoded",
			wantPresent: true,
		},
		{
			name:        "semicolon separator",
			rawQuery:    "keep=1;JWT=tok-semi",
			key:         "jwt",
			wantValue:   "tok-semi",
			wantPresent: true,
		},
		{
			name:        "malformed sibling parameter does not block extraction",
			rawQuery:    "bad=%ZZ&bad%ZZ=1&JWT=tok-sibling&keep=1",
			key:         "jwt",
			wantValue:   "tok-sibling",
			wantPresent: true,
		},
		{
			name:        "duplicate empty then valid closes empty-first bypass",
			rawQuery:    "jwt=&JWT=tok-second&keep=1",
			key:         "jwt",
			wantValue:   "tok-second",
			wantPresent: true,
		},
		{
			name:        "explicit empty value",
			rawQuery:    "JWT=&keep=1",
			key:         "jwt",
			wantValue:   "",
			wantPresent: true,
		},
		{
			name:        "bare key without equals",
			rawQuery:    "jwt&keep=1",
			key:         "jwt",
			wantValue:   "",
			wantPresent: true,
		},
		{
			name:          "malformed value fails closed",
			rawQuery:      "jwt=%ZZ&keep=1",
			key:           "jwt",
			wantPresent:   true,
			wantMalformed: true,
		},
		{
			name:          "valid first then malformed second still marks malformed",
			rawQuery:      "jwt=tok-ok&JWT=%ZZ",
			key:           "jwt",
			wantValue:     "tok-ok",
			wantPresent:   true,
			wantMalformed: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotVal, gotPresent, gotMalformed := ExtractQueryParamFold(tt.rawQuery, tt.key)
			require.Equal(t, tt.wantValue, gotVal)
			require.Equal(t, tt.wantPresent, gotPresent)
			require.Equal(t, tt.wantMalformed, gotMalformed)
		})
	}
}
