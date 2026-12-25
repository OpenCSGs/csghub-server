package agenttoken

import (
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func benchmarkClaims(now time.Time) Claims {
	return Claims{
		Username:  "alice",
		NSUUID:    "11111111-1111-1111-1111-111111111111",
		AuthTime:  now.Add(-time.Hour).Unix(),
		ClientID:  ClientID,
		ActorUID:  "actor-uid",
		ActorName: "s-agent",
		Atespace:  "csghub-sandbox",
		AgentName: "Agent",
		TokenUse:  TokenUse,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    Issuer,
			Subject:   "11111111-1111-1111-1111-111111111111",
			Audience:  jwt.ClaimStrings{Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(DefaultTTL)),
			ID:        "jti-benchmark",
		},
	}
}

func BenchmarkDeriveKey(b *testing.B) {
	for i := 0; i < b.N; i++ {
		if _, err := DeriveKey("benchmark-signing-key"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSign(b *testing.B) {
	key, err := DeriveKey("benchmark-signing-key")
	if err != nil {
		b.Fatal(err)
	}
	claims := benchmarkClaims(time.Now())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Sign(key, claims); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParse(b *testing.B) {
	key, err := DeriveKey("benchmark-signing-key")
	if err != nil {
		b.Fatal(err)
	}
	token, err := Sign(key, benchmarkClaims(time.Now()))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Parse(key, token); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIsAgentAccessToken(b *testing.B) {
	key, err := DeriveKey("benchmark-signing-key")
	if err != nil {
		b.Fatal(err)
	}
	token, err := Sign(key, benchmarkClaims(time.Now()))
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !IsAgentAccessToken(token) {
			b.Fatal("not detected")
		}
	}
}
