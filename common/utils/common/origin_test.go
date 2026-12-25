package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseNormalizedOrigin(t *testing.T) {
	t.Run("normalizes valid origins and round-trips canonical output", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			raw           string
			opts          OriginParseOptions
			wantScheme    string
			wantHost      string
			wantFormatted string
			wantPort      string
			wantEffective string
			wantIsIP      bool
		}{
			{
				name:          "standard https default port",
				raw:           "HTTPS://Hub.Example.COM/",
				opts:          OriginParseOptions{RequireHTTPOrHTTPS: true, RequireOriginOnly: true},
				wantScheme:    "https",
				wantHost:      "hub.example.com",
				wantFormatted: "hub.example.com",
				wantPort:      "",
				wantEffective: "443",
			},
			{
				name:          "explicit port normalized",
				raw:           "http://hub.example.com:0080",
				opts:          OriginParseOptions{RequireHTTPOrHTTPS: true, RequireOriginOnly: true},
				wantScheme:    "http",
				wantHost:      "hub.example.com",
				wantFormatted: "hub.example.com:80",
				wantPort:      "80",
				wantEffective: "80",
			},
			{
				name:          "ipv6 canonicalized and bracketed",
				raw:           "https://[2001:0DB8:0000:0000:0000:0000:0000:0001]:8443",
				opts:          OriginParseOptions{RequireHTTPOrHTTPS: true, RequireOriginOnly: true},
				wantScheme:    "https",
				wantHost:      "2001:db8::1",
				wantFormatted: "[2001:db8::1]:8443",
				wantPort:      "8443",
				wantEffective: "8443",
				wantIsIP:      true,
			},
			{
				name:          "ipv4-mapped ipv6 stays distinct from ipv4",
				raw:           "https://[::ffff:127.0.0.1]",
				opts:          OriginParseOptions{RequireHTTPOrHTTPS: true, RequireOriginOnly: true},
				wantScheme:    "https",
				wantHost:      "::ffff:127.0.0.1",
				wantFormatted: "[::ffff:127.0.0.1]",
				wantPort:      "",
				wantEffective: "443",
				wantIsIP:      true,
			},
			{
				name:          "idna punycode and unicode dot separator",
				raw:           "https://münchen\u3002example.com",
				opts:          OriginParseOptions{RequireHTTPOrHTTPS: true, RequireOriginOnly: true},
				wantScheme:    "https",
				wantHost:      "xn--mnchen-3ya.example.com",
				wantFormatted: "xn--mnchen-3ya.example.com",
				wantPort:      "",
				wantEffective: "443",
			},
			{
				name:          "wildcard pattern with idna label",
				raw:           "https://*.münchen.example.com:8443",
				opts:          OriginParseOptions{RequireHTTPOrHTTPS: true, RequireOriginOnly: true, AllowWildcard: true},
				wantScheme:    "https",
				wantHost:      "*.xn--mnchen-3ya.example.com",
				wantFormatted: "*.xn--mnchen-3ya.example.com:8443",
				wantPort:      "8443",
				wantEffective: "8443",
			},
			{
				name:          "url with path allowed when RequireOriginOnly is false",
				raw:           "https://casdoor.example.com:443/tenant-a/sub",
				opts:          OriginParseOptions{},
				wantScheme:    "https",
				wantHost:      "casdoor.example.com",
				wantFormatted: "casdoor.example.com:443",
				wantPort:      "443",
				wantEffective: "443",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, ok := ParseNormalizedOrigin(tc.raw, tc.opts)
				require.True(t, ok)
				assert.Equal(t, tc.wantScheme, got.Scheme)
				assert.Equal(t, tc.wantHost, got.Host)
				assert.Equal(t, tc.wantFormatted, got.FormattedHost())
				assert.Equal(t, tc.wantPort, got.Port)
				assert.Equal(t, tc.wantEffective, got.EffectivePort)
				assert.Equal(t, tc.wantIsIP, got.IsIP)

				rt, rtOK := ParseNormalizedOrigin(got.OriginString(), OriginParseOptions{
					RequireHTTPOrHTTPS: tc.opts.RequireHTTPOrHTTPS,
					RequireOriginOnly:  true,
					AllowWildcard:      tc.opts.AllowWildcard,
				})
				require.True(t, rtOK)
				assert.Equal(t, got.OriginString(), rt.OriginString())
				assert.Equal(t, got.EffectivePort, rt.EffectivePort)
				assert.Equal(t, got.IsIP, rt.IsIP)
			})
		}
	})

	t.Run("rejects malformed hosts, zones, bracketing, wildcards, and ports", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			raw  string
			opts OriginParseOptions
		}{
			{name: "empty", raw: ""},
			{name: "userinfo", raw: "https://user:pass@hub.example.com"},
			{name: "non-http when required", raw: "ftp://hub.example.com", opts: OriginParseOptions{RequireHTTPOrHTTPS: true}},
			{name: "path when origin-only", raw: "https://hub.example.com/path", opts: OriginParseOptions{RequireOriginOnly: true}},
			{name: "query when origin-only", raw: "https://hub.example.com?a=1", opts: OriginParseOptions{RequireOriginOnly: true}},
			{name: "fragment when origin-only", raw: "https://hub.example.com#frag", opts: OriginParseOptions{RequireOriginOnly: true}},
			{name: "trailing colon", raw: "https://hub.example.com:"},
			{name: "port zero", raw: "https://hub.example.com:0"},
			{name: "port overflow", raw: "https://hub.example.com:65536"},
			{name: "signed port", raw: "https://hub.example.com:+443"},
			{name: "bracketed ipv4", raw: "https://[127.0.0.1]"},
			{name: "bracketed hostname", raw: "https://[hub.example.com]"},
			{name: "unbracketed ipv6", raw: "https://2001:db8::1:443"},
			{name: "zoned ipv6", raw: "https://[fe80::1%25eth0]"},
			{name: "malformed ipv4", raw: "https://999.999.999.999"},
			{name: "abbreviated ipv4", raw: "https://127.1"},
			{name: "decimal ipv4", raw: "https://2130706433"},
			{name: "hex ipv4", raw: "https://0x7f000001"},
			{name: "wildcard rejected when disallowed", raw: "https://*.example.com"},
			{name: "partial wildcard rejected even when allowed", raw: "https://a*.example.com", opts: OriginParseOptions{AllowWildcard: true}},
			{name: "underscore label", raw: "https://bad_host.example.com"},
			{name: "leading hyphen label", raw: "https://-bad.example.com"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, ok := ParseNormalizedOrigin(tc.raw, tc.opts)
				assert.False(t, ok, "expected invalid origin: %s", tc.raw)
			})
		}
	})

	t.Run("validates ports", func(t *testing.T) {
		for _, bad := range []string{"", "0", "00", "65536", "+80", "-80", " 80", "80 ", "abc", "999999999999999999999"} {
			_, ok := ParseValidOriginPort(bad)
			assert.False(t, ok, "expected invalid port: %q", bad)
		}
		for _, tc := range []struct {
			raw  string
			want int
		}{
			{"1", 1}, {"80", 80}, {"443", 443}, {"8443", 8443}, {"65535", 65535},
		} {
			got, ok := ParseValidOriginPort(tc.raw)
			require.True(t, ok)
			assert.Equal(t, tc.want, got)
		}
	})
}
