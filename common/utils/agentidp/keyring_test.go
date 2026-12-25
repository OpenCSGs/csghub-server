package agentidp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func generateTestEd25519PEM(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return pub, priv, string(pemBytes)
}

func TestKeyRingSignVerifyAndRotation(t *testing.T) {
	_, oldPriv, oldPEM := generateTestEd25519PEM(t)
	oldRing, err := NewKeyRing(Options{
		SigningKeyID:      "idp-old",
		SigningPrivateKey: oldPEM,
	})
	require.NoError(t, err)
	require.Equal(t, "idp-old", oldRing.SigningKeyID())

	// Also confirm JWK and raw base64 private key parsing produce identical public keys.
	oldPubX := base64.RawURLEncoding.EncodeToString(oldPriv.Public().(ed25519.PublicKey))
	oldSeedB64 := base64.RawURLEncoding.EncodeToString(oldPriv.Seed())
	ringFromSeed, err := NewKeyRing(Options{SigningPrivateKey: oldSeedB64})
	require.NoError(t, err)
	require.Equal(t, oldPubX, ringFromSeed.JWKS().Keys[0].X)

	jwkBytes, err := json.Marshal(map[string]string{
		"kty": "OKP",
		"crv": "Ed25519",
		"x":   oldPubX,
		"d":   oldSeedB64,
	})
	require.NoError(t, err)
	ringFromJWK, err := NewKeyRing(Options{SigningPrivateKey: string(jwkBytes)})
	require.NoError(t, err)
	require.Equal(t, oldPubX, ringFromJWK.JWKS().Keys[0].X)

	now := time.Now()
	oldToken, err := oldRing.SignAgentToken(types.AgentJWTClaims{
		OwnerUserUUID:    "user-1",
		CurrentUser:      "alice",
		AgentKeyID:       "agent-kid-1",
		AgentKeyRecordID: 101,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://hub.opencsg.com",
			Subject:   "agt_123",
			Audience:  jwt.ClaimStrings{"csghub-api"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "jti-1",
		},
	})
	require.NoError(t, err)
	require.True(t, HasAgentJWTHeader(oldToken))

	// Rotate to a new active signing key while keeping idp-old in LegacyPublicKeys.
	_, _, newPEM := generateTestEd25519PEM(t)
	legacyJSON, err := json.Marshal(oldRing.JWKS())
	require.NoError(t, err)

	rotatedRing, err := NewKeyRing(Options{
		SigningKeyID:      "idp-new",
		SigningPrivateKey: newPEM,
		LegacyPublicKeys:  string(legacyJSON),
	})
	require.NoError(t, err)
	require.Len(t, rotatedRing.JWKS().Keys, 2)
	require.Equal(t, "idp-new", rotatedRing.JWKS().Keys[0].Kid)
	require.Equal(t, "idp-old", rotatedRing.JWKS().Keys[1].Kid)

	// In-flight token signed by idp-old still verifies after rotation.
	verified, err := rotatedRing.VerifyAgentToken(oldToken, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_123", verified.Subject)
	require.Equal(t, "user-1", verified.OwnerUserUUID)
	require.Equal(t, "alice", verified.CurrentUser)
	require.Equal(t, "agent-kid-1", verified.AgentKeyID)
	require.Equal(t, int64(101), verified.AgentKeyRecordID)

	// Token missing akid or akid_id is rejected.
	noAKidToken, err := rotatedRing.SignAgentToken(types.AgentJWTClaims{
		OwnerUserUUID:    "user-1",
		AgentKeyRecordID: 101,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://hub.opencsg.com",
			Subject:   "agt_123",
			Audience:  jwt.ClaimStrings{"csghub-api"},
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "jti-no-akid",
		},
	})
	require.NoError(t, err)
	_, err = rotatedRing.VerifyAgentToken(noAKidToken, "https://hub.opencsg.com", []string{"csghub-api"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)

	noRecordIDToken, err := rotatedRing.SignAgentToken(types.AgentJWTClaims{
		OwnerUserUUID: "user-1",
		AgentKeyID:    "agent-kid-1",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://hub.opencsg.com",
			Subject:   "agt_123",
			Audience:  jwt.ClaimStrings{"csghub-api"},
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "jti-no-record-id",
		},
	})
	require.NoError(t, err)
	_, err = rotatedRing.VerifyAgentToken(noRecordIDToken, "https://hub.opencsg.com", []string{"csghub-api"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)

	// Wrong audience, wrong issuer, and empty expectedIssuer are all rejected.
	_, err = rotatedRing.VerifyAgentToken(oldToken, "https://hub.opencsg.com", []string{"other-ida"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)
	_, err = rotatedRing.VerifyAgentToken(oldToken, "https://evil.example.com", []string{"csghub-api"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)
	_, err = rotatedRing.VerifyAgentToken(oldToken, "", []string{"csghub-api"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)

	// Strict issuer URL validation.
	require.NoError(t, ValidateIssuer("https://opencsg.com"))
	require.Error(t, ValidateIssuer(""))
	require.Error(t, ValidateIssuer("/relative/path"))
	require.Error(t, ValidateIssuer("https://opencsg.com?foo=bar"))

	// HS256 login JWT is never detected as an Agent JWT and cannot pass verification.
	hsToken, err := jwt.NewWithClaims(jwt.SigningMethodHS256, types.JWTClaims{
		UUID:        "user-1",
		CurrentUser: "alice",
	}).SignedString([]byte("secret"))
	require.NoError(t, err)
	require.False(t, HasAgentJWTHeader(hsToken))
	_, err = rotatedRing.VerifyAgentToken(hsToken, "https://hub.opencsg.com", []string{"csghub-api"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)
}

func TestVerifyOnlyKeyRingAndRemoteJWKSVerifier(t *testing.T) {
	ctx := context.Background()
	_, _, pem1 := generateTestEd25519PEM(t)
	_, _, pem2 := generateTestEd25519PEM(t)

	signer1, err := NewKeyRing(Options{SigningKeyID: "idp-1", SigningPrivateKey: pem1})
	require.NoError(t, err)
	require.True(t, signer1.CanSign())

	signer2, err := NewKeyRing(Options{SigningKeyID: "idp-2", SigningPrivateKey: pem2})
	require.NoError(t, err)

	jwks1, err := json.Marshal(signer1.JWKS())
	require.NoError(t, err)

	// 1. Verify-only KeyRing works without any private key and refuses signing.
	verifyOnly, err := NewKeyRing(Options{LegacyPublicKeys: string(jwks1)})
	require.NoError(t, err)
	require.NotNil(t, verifyOnly)
	require.False(t, verifyOnly.CanSign())

	now := time.Now()
	claims := types.AgentJWTClaims{
		OwnerUserUUID:    "u1",
		CurrentUser:      "alice",
		AgentKeyID:       "agent-kid-1",
		AgentKeyRecordID: 101,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://hub.opencsg.com",
			Subject:   "agt_1",
			Audience:  jwt.ClaimStrings{"csghub-api"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "jti-1",
		},
	}
	_, err = verifyOnly.SignAgentToken(claims)
	require.ErrorIs(t, err, types.ErrAgentIDPNotConfigured)

	tok1, err := signer1.SignAgentToken(claims)
	require.NoError(t, err)
	got, err := verifyOnly.VerifyAgentToken(tok1, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", got.Subject)

	// 2. Remote JWKS Verifier caches keys and refreshes on rotated kid once cooldown elapses.
	var currentJWKS atomic.Value
	currentJWKS.Store(jwks1)
	var fetchCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetchCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(currentJWKS.Load().([]byte))
	}))
	defer srv.Close()

	clock := now
	verifier := NewVerifier(nil, srv.URL)
	verifier.now = func() time.Time { return clock }

	// Two consecutive verifications reuse cache (single HTTP fetch).
	_, err = verifier.VerifyAgentToken(ctx, tok1, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	_, err = verifier.VerifyAgentToken(ctx, tok1, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, int32(1), fetchCount.Load())

	// Rotate IDP server JWKS to include idp-2.
	rotatedJWKS, err := json.Marshal(types.AgentIDPJWKS{
		Keys: append(signer2.JWKS().Keys, signer1.JWKS().Keys...),
	})
	require.NoError(t, err)
	currentJWKS.Store(rotatedJWKS)
	tok2, err := signer2.SignAgentToken(claims)
	require.NoError(t, err)

	// Within cooldown, unknown kid does not hammer JWKS endpoint.
	_, err = verifier.VerifyAgentToken(ctx, tok2, "https://hub.opencsg.com", []string{"csghub-api"})
	require.ErrorIs(t, err, types.ErrAgentAuthUnauthorized)
	require.Equal(t, int32(1), fetchCount.Load())

	// Once cooldown elapses, unknown kid triggers one refresh and verifies immediately.
	clock = clock.Add(jwksMinRefreshInterval + time.Second)
	got2, err := verifier.VerifyAgentToken(ctx, tok2, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", got2.Subject)
	require.Equal(t, int32(2), fetchCount.Load())

	// 3. Static legacy ring + remote JWKS fallback: staticRing verifies idp-1 locally while unknown idp-2 falls through to JWKS.
	hybridVerifier := NewVerifier(verifyOnly, srv.URL)
	gotHybrid1, err := hybridVerifier.VerifyAgentToken(ctx, tok1, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", gotHybrid1.Subject)
	gotHybrid2, err := hybridVerifier.VerifyAgentToken(ctx, tok2, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", gotHybrid2.Subject)

	// 4. Empty remote JWKS ({"keys":[]}) is rejected and preserves the last good cached ring.
	currentJWKS.Store([]byte(`{"keys":[]}`))
	clock = clock.Add(jwksCacheTTL + time.Second)
	gotPreserved, err := verifier.VerifyAgentToken(ctx, tok2, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", gotPreserved.Subject)

	// 5. Caller-canceled context does NOT abort shared JWKS refresh or poison cooldown.
	currentJWKS.Store(rotatedJWKS)
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	freshVerifier := NewVerifier(nil, srv.URL)
	gotDetached, err := freshVerifier.VerifyAgentToken(canceledCtx, tok2, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", gotDetached.Subject)

	// 6. Slow in-flight JWKS refresh does NOT block concurrent reads of already-cached keys.
	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var reqNum atomic.Int32
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reqNum.Add(1) == 2 {
			close(refreshStarted)
			<-releaseRefresh
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks1)
	}))
	defer slowSrv.Close()

	slowClock := now
	slowVerifier := NewVerifier(nil, slowSrv.URL)
	slowVerifier.now = func() time.Time { return slowClock }
	_, err = slowVerifier.VerifyAgentToken(ctx, tok1, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)

	// Advance past cooldown and trigger a slow refresh with unknown kid in background.
	slowClock = slowClock.Add(jwksMinRefreshInterval + time.Second)
	bgDone := make(chan struct{})
	go func() {
		defer close(bgDone)
		_, _ = slowVerifier.VerifyAgentToken(ctx, tok2, "https://hub.opencsg.com", []string{"csghub-api"})
	}()
	<-refreshStarted

	// Cached tok1 must verify immediately without waiting for releaseRefresh.
	fastDone := make(chan error, 1)
	go func() {
		_, verifyErr := slowVerifier.VerifyAgentToken(ctx, tok1, "https://hub.opencsg.com", []string{"csghub-api"})
		fastDone <- verifyErr
	}()
	select {
	case verifyErr := <-fastDone:
		require.NoError(t, verifyErr)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("cached key verification blocked on in-flight JWKS HTTP refresh")
	}
	close(releaseRefresh)
	<-bgDone
}

func TestNewVerifierFromConfigValidation(t *testing.T) {
	// Empty config returns (nil, nil) so unrelated tests and unconfigured setups stay unaffected.
	v, err := NewVerifierFromConfig(&config.Config{})
	require.NoError(t, err)
	require.Nil(t, v)

	// Invalid issuer is rejected immediately at startup.
	badIssuerCfg := &config.Config{}
	badIssuerCfg.AgentIDP.Issuer = "not-a-valid-url"
	_, err = NewVerifierFromConfig(badIssuerCfg)
	require.Error(t, err)

	// Invalid legacy public key is rejected immediately at startup.
	badKeyCfg := &config.Config{}
	badKeyCfg.AgentIDP.Issuer = "https://opencsg.com"
	badKeyCfg.AgentIDP.LegacyPublicKeys = "not-valid-key"
	_, err = NewVerifierFromConfig(badKeyCfg)
	require.Error(t, err)

	// Valid issuer + user service host constructs remote JWKS verifier without any private key.
	remoteCfg := &config.Config{}
	remoteCfg.AgentIDP.Issuer = "https://opencsg.com"
	remoteCfg.User.Host = "http://user-svc"
	remoteCfg.User.Port = 8088
	v, err = NewVerifierFromConfig(remoteCfg)
	require.NoError(t, err)
	require.NotNil(t, v)
}

func TestVerifierColdStartFailureBackoffConcurrencyAndRecovery(t *testing.T) {
	ctx := context.Background()
	_, _, pem1 := generateTestEd25519PEM(t)
	signer, err := NewKeyRing(Options{SigningKeyID: "idp-1", SigningPrivateKey: pem1})
	require.NoError(t, err)

	jwksBody, err := json.Marshal(signer.JWKS())
	require.NoError(t, err)

	now := time.Now()
	tok, err := signer.SignAgentToken(types.AgentJWTClaims{
		OwnerUserUUID:    "u1",
		CurrentUser:      "alice",
		AgentKeyID:       "agent-kid-1",
		AgentKeyRecordID: 101,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "https://hub.opencsg.com",
			Subject:   "agt_1",
			Audience:  jwt.ClaimStrings{"csghub-api"},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute)),
			ID:        "jti-cold-start",
		},
	})
	require.NoError(t, err)

	var upstreamHealthy atomic.Bool
	var fetchCount atomic.Int32
	firstFetchEntered := make(chan struct{})
	releaseFirstFetch := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := fetchCount.Add(1)
		if n == 1 {
			close(firstFetchEntered)
			<-releaseFirstFetch
		}
		if !upstreamHealthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBody)
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	clock := now
	verifier := NewVerifier(nil, srv.URL)
	verifier.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}

	// 1. Cold-start concurrent burst while upstream is down: only ONE HTTP fetch is made,
	//    all waiting callers receive the cached short-lived failure without hammering upstream.
	const burst = 8
	errs := make([]error, burst)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, errs[0] = verifier.VerifyAgentToken(ctx, tok, "https://hub.opencsg.com", []string{"csghub-api"})
	}()
	<-firstFetchEntered

	for i := 1; i < burst; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[idx] = verifier.VerifyAgentToken(ctx, tok, "https://hub.opencsg.com", []string{"csghub-api"})
		}()
	}
	// Give sibling goroutines a brief moment to queue on refreshMu before releasing fetch #1.
	time.Sleep(20 * time.Millisecond)
	close(releaseFirstFetch)
	wg.Wait()

	for i := 0; i < burst; i++ {
		require.Error(t, errs[i], "caller %d should fail while JWKS is unavailable", i)
	}
	require.Equal(t, int32(1), fetchCount.Load(), "cold-start failure backoff must prevent duplicate upstream fetches")

	// 2. Subsequent calls within errorBackoff fast-fail without hitting upstream, even if upstream recovered.
	upstreamHealthy.Store(true)
	clockMu.Lock()
	clock = clock.Add(jwksErrorBackoff / 2)
	clockMu.Unlock()
	_, err = verifier.VerifyAgentToken(ctx, tok, "https://hub.opencsg.com", []string{"csghub-api"})
	require.Error(t, err)
	require.Equal(t, int32(1), fetchCount.Load())

	// 3. Once errorBackoff elapses, verifier retries once, recovers, and caches the fetched keys.
	clockMu.Lock()
	clock = clock.Add(jwksErrorBackoff)
	clockMu.Unlock()
	claims, err := verifier.VerifyAgentToken(ctx, tok, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", claims.Subject)
	require.Equal(t, int32(2), fetchCount.Load())

	// 4. Subsequent verification reuses the recovered cache without additional fetches.
	claims, err = verifier.VerifyAgentToken(ctx, tok, "https://hub.opencsg.com", []string{"csghub-api"})
	require.NoError(t, err)
	require.Equal(t, "agt_1", claims.Subject)
	require.Equal(t, int32(2), fetchCount.Load())
}
