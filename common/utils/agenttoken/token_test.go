package agenttoken

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func mustDeriveKey(t *testing.T, signingKey string) []byte {
	t.Helper()
	key, err := DeriveKey(signingKey)
	require.NoError(t, err)
	return key
}

func testClaims(now time.Time) Claims {
	return Claims{
		Username:  "alice",
		NSUUID:    "ns-uuid-1",
		AuthTime:  now.Add(-2 * time.Minute).Unix(),
		ClientID:  ClientID,
		ActorUID:  "actor-uid-1",
		ActorName: "alice",
		Atespace:  "ate-space-1",
		AgentName: "agent-1",
		TokenUse:  TokenUse,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    Issuer,
			Subject:   "subject-1",
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(DefaultTTL)),
			ID:        "jti-1",
		},
	}
}

func signRaw(t *testing.T, method jwt.SigningMethod, key any, claims Claims, typ string) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	if typ != "" {
		token.Header["typ"] = typ
	}
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

func tamperSignature(t *testing.T, token string) string {
	t.Helper()
	sigStart := strings.LastIndexByte(token, '.') + 1
	require.Greater(t, sigStart, 0)
	require.Greater(t, len(token), sigStart)
	replacement := byte('A')
	if token[sigStart] == replacement {
		replacement = 'B'
	}
	return token[:sigStart] + string(replacement) + token[sigStart+1:]
}

func encodedHeader(headerJSON string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(headerJSON))
}

func tokenWithHeader(headerJSON string) string {
	return encodedHeader(headerJSON) + ".e30.c2ln"
}

func TestDeriveKey(t *testing.T) {
	t.Run("rejects empty or whitespace signing key", func(t *testing.T) {
		cases := []struct {
			name       string
			signingKey string
		}{
			{name: "empty", signingKey: ""},
			{name: "spaces", signingKey: "   "},
			{name: "tabs and newlines", signingKey: "\t\n "},
			{name: "public development default", signingKey: "signing-key"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				key, err := DeriveKey(tc.signingKey)
				require.Error(t, err)
				require.Nil(t, key)
			})
		}
	})

	t.Run("derives deterministic 32-byte key distinct from raw key", func(t *testing.T) {
		raw := "test-signing-key"
		key1, err := DeriveKey(raw)
		require.NoError(t, err)
		require.Len(t, key1, 32)
		require.NotEqual(t, []byte(raw), key1)

		key2, err := DeriveKey(raw)
		require.NoError(t, err)
		require.Equal(t, key1, key2)

		other, err := DeriveKey(raw + "-other")
		require.NoError(t, err)
		require.NotEqual(t, key1, other)
	})
}

func TestSignAndParseRoundTrip(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	key := mustDeriveKey(t, "round-trip-key")

	cases := []struct {
		name         string
		mutate       func(*Claims)
		wantTokenUse string
		wantClientID string
	}{
		{
			name:         "all claims preserved",
			mutate:       func(*Claims) {},
			wantTokenUse: TokenUse,
			wantClientID: ClientID,
		},
		{
			name: "defaults applied to empty token use and client id",
			mutate: func(c *Claims) {
				c.TokenUse = ""
				c.ClientID = ""
			},
			wantTokenUse: TokenUse,
			wantClientID: ClientID,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := testClaims(now)
			tc.mutate(&want)

			tokenString, err := Sign(key, want)
			require.NoError(t, err)

			parsedToken, _, err := jwt.NewParser().ParseUnverified(tokenString, jwt.MapClaims{})
			require.NoError(t, err)
			require.Equal(t, signingAlg, parsedToken.Header["alg"])
			require.Equal(t, HeaderType, parsedToken.Header["typ"])

			got, err := Parse(key, tokenString)
			require.NoError(t, err)
			require.NotNil(t, got)

			require.Equal(t, want.Username, got.Username)
			require.Equal(t, want.NSUUID, got.NSUUID)
			require.Equal(t, want.AuthTime, got.AuthTime)
			require.Equal(t, tc.wantClientID, got.ClientID)
			require.Equal(t, want.ActorUID, got.ActorUID)
			require.Equal(t, want.ActorName, got.ActorName)
			require.Equal(t, want.Atespace, got.Atespace)
			require.Equal(t, want.AgentName, got.AgentName)
			require.Equal(t, tc.wantTokenUse, got.TokenUse)
			require.Equal(t, Issuer, got.Issuer)
			require.Equal(t, want.Subject, got.Subject)
			require.Equal(t, jwt.ClaimStrings{Audience}, got.Audience)
			require.Equal(t, want.ID, got.ID)
			require.NotNil(t, got.IssuedAt)
			require.Equal(t, want.IssuedAt.Unix(), got.IssuedAt.Unix())
			require.NotNil(t, got.ExpiresAt)
			require.Equal(t, want.ExpiresAt.Unix(), got.ExpiresAt.Unix())
		})
	}
}

func TestParseRejectsInvalidTokens(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	key := mustDeriveKey(t, "primary-key")
	otherKey := mustDeriveKey(t, "other-key")

	wrongIssuerClaims := testClaims(now)
	wrongIssuerClaims.Issuer = "not-" + Issuer
	wrongAudienceClaims := testClaims(now)
	wrongAudienceClaims.Audience = jwt.ClaimStrings{"not-" + Audience}
	expiredClaims := testClaims(now)
	expiredClaims.IssuedAt = jwt.NewNumericDate(now.Add(-10 * time.Minute))
	expiredClaims.ExpiresAt = jwt.NewNumericDate(now.Add(-5 * time.Minute))

	cases := []struct {
		name  string
		build func(t *testing.T) string
	}{
		{
			name: "different signing key rejected",
			build: func(t *testing.T) string {
				t.Helper()
				token, err := Sign(otherKey, testClaims(now))
				require.NoError(t, err)
				return token
			},
		},
		{
			name: "tampered signature rejected",
			build: func(t *testing.T) string {
				t.Helper()
				token, err := Sign(key, testClaims(now))
				require.NoError(t, err)
				return tamperSignature(t, token)
			},
		},
		{
			name: "wrong alg HS384 rejected",
			build: func(t *testing.T) string {
				t.Helper()
				return signRaw(t, jwt.SigningMethodHS384, key, testClaims(now), HeaderType)
			},
		},
		{
			name: "wrong typ rejected",
			build: func(t *testing.T) string {
				t.Helper()
				return signRaw(t, jwt.SigningMethodHS256, key, testClaims(now), "JWT")
			},
		},
		{
			name: "wrong issuer rejected",
			build: func(t *testing.T) string {
				t.Helper()
				token, err := Sign(key, wrongIssuerClaims)
				require.NoError(t, err)
				return token
			},
		},
		{
			name: "wrong audience rejected",
			build: func(t *testing.T) string {
				t.Helper()
				token, err := Sign(key, wrongAudienceClaims)
				require.NoError(t, err)
				return token
			},
		},
		{
			name: "expired token rejected",
			build: func(t *testing.T) string {
				t.Helper()
				token, err := Sign(key, expiredClaims)
				require.NoError(t, err)
				return token
			},
		},
		{
			name: "malformed token rejected",
			build: func(t *testing.T) string {
				t.Helper()
				return "not-a-jwt"
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(key, tc.build(t))
			require.Nil(t, got)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

func TestParseRejectsMissingOrEmptyClaims(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	key := mustDeriveKey(t, "required-claims-key")

	cases := []struct {
		name   string
		mutate func(*Claims)
	}{
		{name: "missing jti", mutate: func(c *Claims) { c.ID = "" }},
		{name: "missing sub", mutate: func(c *Claims) { c.Subject = "" }},
		{name: "empty username", mutate: func(c *Claims) { c.Username = "" }},
		{name: "empty ns_uuid", mutate: func(c *Claims) { c.NSUUID = "" }},
		{name: "zero auth_time", mutate: func(c *Claims) { c.AuthTime = 0 }},
		{name: "negative auth_time", mutate: func(c *Claims) { c.AuthTime = -1 }},
		{name: "empty actor_uid", mutate: func(c *Claims) { c.ActorUID = "" }},
		{name: "empty actor_name", mutate: func(c *Claims) { c.ActorName = "" }},
		{name: "empty atespace", mutate: func(c *Claims) { c.Atespace = "" }},
		{name: "empty token_use", mutate: func(c *Claims) { c.TokenUse = "" }},
		{name: "wrong token_use", mutate: func(c *Claims) { c.TokenUse = "other_use" }},
		{name: "empty client_id", mutate: func(c *Claims) { c.ClientID = "" }},
		{name: "wrong client_id", mutate: func(c *Claims) { c.ClientID = "other-client" }},
		{name: "missing iat", mutate: func(c *Claims) { c.IssuedAt = nil }},
		{name: "missing exp", mutate: func(c *Claims) { c.ExpiresAt = nil }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			claims := testClaims(now)
			tc.mutate(&claims)
			// Sign directly with jwt so empty token_use/client_id are not defaulted by Sign.
			token := signRaw(t, jwt.SigningMethodHS256, key, claims, HeaderType)
			got, err := Parse(key, token)
			require.Nil(t, got)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

func TestSignAndParseRequireKey(t *testing.T) {
	emptyKeys := []struct {
		name string
		key  []byte
	}{
		{name: "nil key", key: nil},
		{name: "empty key", key: []byte{}},
	}

	for _, tc := range emptyKeys {
		t.Run("sign rejects "+tc.name, func(t *testing.T) {
			token, err := Sign(tc.key, testClaims(time.Now()))
			require.Empty(t, token)
			require.Error(t, err)
		})
		t.Run("parse rejects "+tc.name, func(t *testing.T) {
			got, err := Parse(tc.key, "a.b.c")
			require.Nil(t, got)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

func TestIsAgentAccessToken(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	key := mustDeriveKey(t, "detect-key")

	validToken, err := Sign(key, testClaims(now))
	require.NoError(t, err)
	tamperedToken := tamperSignature(t, validToken)

	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	edDSAgentToken := signRaw(t, jwt.SigningMethodEdDSA, edPriv, testClaims(now), HeaderType)

	userToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"uuid":     "user-1",
		"username": "alice",
		"exp":      now.Add(time.Hour).Unix(),
	}).SignedString(key)
	require.NoError(t, err)

	validHeader := encodedHeader(`{"alg":"HS256","typ":"agent+jwt"}`)

	cases := []struct {
		name  string
		token string
		want  bool
	}{
		{name: "hs256 agent+jwt token", token: validToken, want: true},
		{name: "hs256 agent+jwt ignores invalid signature", token: tamperedToken, want: true},
		{name: "crafted hs256 agent header", token: tokenWithHeader(`{"alg":"HS256","typ":"agent+jwt"}`), want: true},
		{name: "eddsa agent+jwt token", token: edDSAgentToken, want: false},
		{name: "crafted eddsa agent header", token: tokenWithHeader(`{"alg":"EdDSA","typ":"agent+jwt"}`), want: false},
		{name: "user jwt", token: userToken, want: false},
		{name: "crafted hs256 user header", token: tokenWithHeader(`{"alg":"HS256","typ":"JWT"}`), want: false},
		{name: "crafted hs256 missing typ", token: tokenWithHeader(`{"alg":"HS256"}`), want: false},
		{name: "crafted missing alg", token: tokenWithHeader(`{"typ":"agent+jwt"}`), want: false},
		{name: "garbage", token: "garbage", want: false},
		{name: "empty", token: "", want: false},
		{name: "two segments", token: validHeader + ".e30", want: false},
		{name: "four segments", token: validHeader + ".e30.c2ln.extra", want: false},
		{name: "invalid base64 header", token: "!!!.e30.c2ln", want: false},
		{name: "empty header", token: ".e30.c2ln", want: false},
		{name: "header is not json", token: encodedHeader("not-json") + ".e30.c2ln", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, IsAgentAccessToken(tc.token))
		})
	}
}

func TestDeriveKeyTrimsSigningKey(t *testing.T) {
	trimmed, err := DeriveKey("test-signing-key")
	require.NoError(t, err)
	padded, err := DeriveKey("  test-signing-key\n")
	require.NoError(t, err)
	require.Equal(t, trimmed, padded)
}

func TestParseRejectsTTLAboveMax(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	key := mustDeriveKey(t, "ttl-cap-key")
	claims := testClaims(now)
	claims.ExpiresAt = jwt.NewNumericDate(now.Add(MaxTTL + time.Second))
	token := signRaw(t, jwt.SigningMethodHS256, key, claims, HeaderType)
	got, err := Parse(key, token)
	require.Nil(t, got)
	require.ErrorIs(t, err, ErrInvalidToken)
}
