package agentidp

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

const (
	jwtVerifyLeeway        = 30 * time.Second
	jwksCacheTTL           = 5 * time.Minute
	jwksMinRefreshInterval = 15 * time.Second
	jwksErrorBackoff       = 2 * time.Second
	jwksFetchTimeout       = 3 * time.Second
	jwksMaxBodyBytes       = 64 << 10
)

// KeyRing holds the active Ed25519 signing key and all active/legacy Ed25519 verification keys
// exposed via /.well-known/agentid-jwks.
type KeyRing struct {
	signingKid string
	signingKey ed25519.PrivateKey
	verifyKeys map[string]ed25519.PublicKey
	jwks       []types.AgentIDPJWK
}

// Options configures a KeyRing independent of the full application config struct.
type Options struct {
	SigningKeyID      string
	SigningPrivateKey string
	LegacyPublicKeys  string
}

// NewKeyRingFromConfig builds a KeyRing from cfg.AgentIDP.
// When SigningPrivateKey is empty, it returns (nil, nil) so callers treat IDP as disabled.
func NewKeyRingFromConfig(cfg *config.Config) (*KeyRing, error) {
	if cfg == nil {
		return nil, nil
	}
	return NewKeyRing(Options{
		SigningKeyID:      cfg.AgentIDP.SigningKeyID,
		SigningPrivateKey: cfg.AgentIDP.SigningPrivateKey,
		LegacyPublicKeys:  cfg.AgentIDP.LegacyPublicKeys,
	})
}

// NewKeyRing parses the optional active Ed25519 private key and optional public keys.
// When SigningPrivateKey is empty but LegacyPublicKeys is provided, it returns a
// verify-only KeyRing (suitable for services that verify Agent JWTs without holding
// the IDP signing private key). When both are empty, it returns (nil, nil).
func NewKeyRing(opts Options) (*KeyRing, error) {
	rawPriv := strings.TrimSpace(opts.SigningPrivateKey)
	rawLegacy := strings.TrimSpace(opts.LegacyPublicKeys)
	if rawPriv == "" && rawLegacy == "" {
		return nil, nil
	}

	ring := &KeyRing{
		verifyKeys: make(map[string]ed25519.PublicKey),
	}

	if rawPriv != "" {
		priv, err := parseEd25519PrivateKey(rawPriv)
		if err != nil {
			return nil, fmt.Errorf("parse agent idp signing private key: %w", err)
		}
		pub := priv.Public().(ed25519.PublicKey)
		xEncoded := base64.RawURLEncoding.EncodeToString(pub)

		kid := strings.TrimSpace(opts.SigningKeyID)
		if kid == "" {
			kid = computeEd25519Thumbprint(xEncoded)
		}

		ring.signingKid = kid
		ring.signingKey = priv
		ring.verifyKeys[kid] = pub
		ring.jwks = append(ring.jwks, types.AgentIDPJWK{
			Kty: "OKP",
			Crv: "Ed25519",
			Kid: kid,
			X:   xEncoded,
			Use: "sig",
			Alg: types.AgentJWTSigningAlg,
		})
	}

	if rawLegacy != "" {
		legacyKeys, err := parseLegacyPublicKeys(rawLegacy)
		if err != nil {
			return nil, fmt.Errorf("parse agent idp legacy public keys: %w", err)
		}
		for _, item := range legacyKeys {
			if _, exists := ring.verifyKeys[item.Kid]; exists {
				continue
			}
			pubBytes, err := decodeEd25519Coordinate(item.X)
			if err != nil {
				return nil, fmt.Errorf("invalid legacy public key %q: %w", item.Kid, err)
			}
			ring.verifyKeys[item.Kid] = ed25519.PublicKey(pubBytes)
			ring.jwks = append(ring.jwks, types.AgentIDPJWK{
				Kty: "OKP",
				Crv: "Ed25519",
				Kid: item.Kid,
				X:   item.X,
				Use: "sig",
				Alg: types.AgentJWTSigningAlg,
			})
		}
	}

	return ring, nil
}

// CanSign reports whether this KeyRing holds an active Ed25519 private key for minting tokens.
func (r *KeyRing) CanSign() bool {
	return r != nil && len(r.signingKey) == ed25519.PrivateKeySize
}

// SigningKeyID returns the kid used for newly minted Agent JWTs.
func (r *KeyRing) SigningKeyID() string {
	if r == nil {
		return ""
	}
	return r.signingKid
}

// JWKS returns a copy of all active and legacy public keys for /.well-known/agentid-jwks.
func (r *KeyRing) JWKS() types.AgentIDPJWKS {
	if r == nil || len(r.jwks) == 0 {
		return types.AgentIDPJWKS{Keys: []types.AgentIDPJWK{}}
	}
	out := make([]types.AgentIDPJWK, len(r.jwks))
	copy(out, r.jwks)
	return types.AgentIDPJWKS{Keys: out}
}

// SignAgentToken signs claims with the active Ed25519 private key and sets header typ="agent+jwt" and kid.
func (r *KeyRing) SignAgentToken(claims types.AgentJWTClaims) (string, error) {
	if r == nil || len(r.signingKey) != ed25519.PrivateKeySize {
		return "", types.ErrAgentIDPNotConfigured
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["typ"] = types.AgentJWTHeaderTyp
	token.Header["kid"] = r.signingKid
	signed, err := token.SignedString(r.signingKey)
	if err != nil {
		return "", fmt.Errorf("sign agent jwt: %w", err)
	}
	return signed, nil
}

// VerifyAgentToken verifies an EdDSA Agent JWT against this KeyRing, issuer, and accepted audiences.
func (r *KeyRing) VerifyAgentToken(tokenString, expectedIssuer string, acceptedAudiences []string) (*types.AgentJWTClaims, error) {
	if r == nil || len(r.verifyKeys) == 0 {
		return nil, types.ErrAgentIDPNotConfigured
	}
	expectedIssuer = strings.TrimRight(strings.TrimSpace(expectedIssuer), "/")
	if expectedIssuer == "" {
		return nil, types.ErrAgentAuthUnauthorized
	}
	parserOpts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(jwtVerifyLeeway),
		jwt.WithIssuer(expectedIssuer),
	}

	claims := &types.AgentJWTClaims{}
	parsed, err := jwt.ParseWithClaims(tokenString, claims, func(tok *jwt.Token) (any, error) {
		if tok.Method == nil || tok.Method.Alg() != types.AgentJWTSigningAlg {
			return nil, fmt.Errorf("unexpected signing alg")
		}
		typ, _ := tok.Header["typ"].(string)
		if typ != types.AgentJWTHeaderTyp {
			return nil, fmt.Errorf("unexpected token typ")
		}
		kid, _ := tok.Header["kid"].(string)
		kid = strings.TrimSpace(kid)
		if kid == "" {
			return nil, fmt.Errorf("missing kid header")
		}
		pub, ok := r.verifyKeys[kid]
		if !ok {
			return nil, fmt.Errorf("unknown kid")
		}
		return pub, nil
	}, parserOpts...)
	if err != nil || !parsed.Valid {
		return nil, types.ErrAgentAuthUnauthorized
	}
	if strings.TrimSpace(claims.Subject) == "" ||
		strings.TrimSpace(claims.OwnerUserUUID) == "" ||
		strings.TrimSpace(claims.AgentKeyID) == "" ||
		claims.AgentKeyRecordID <= 0 ||
		strings.TrimSpace(claims.ID) == "" {
		return nil, types.ErrAgentAuthUnauthorized
	}
	if len(acceptedAudiences) > 0 && !matchesAnyAudience(claims.Audience, acceptedAudiences) {
		return nil, types.ErrAgentAuthUnauthorized
	}
	return claims, nil
}

// HasAgentJWTHeader inspects only the unverified JWT header to route EdDSA agent+jwt tokens
// without touching legacy HS256 login JWT verification.
func HasAgentJWTHeader(tokenString string) bool {
	dot := strings.IndexByte(tokenString, '.')
	if dot <= 0 || strings.Count(tokenString, ".") != 2 {
		return false
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(tokenString[:dot])
	if err != nil {
		return false
	}
	var hdr struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return false
	}
	return hdr.Alg == types.AgentJWTSigningAlg && hdr.Typ == types.AgentJWTHeaderTyp
}

// ResolveIssuer returns the canonical IDP issuer URL without trailing slash.
func ResolveIssuer(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	if iss := strings.TrimRight(strings.TrimSpace(cfg.AgentIDP.Issuer), "/"); iss != "" {
		return iss
	}
	return strings.TrimRight(strings.TrimSpace(cfg.APIServer.PublicDomain), "/")
}

// ValidateIssuer ensures an Agent IDP issuer is an absolute http(s) URL with a host and no query/fragment.
func ValidateIssuer(issuer string) error {
	trimmed := strings.TrimSpace(issuer)
	if trimmed == "" {
		return errors.New("agent idp issuer is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid agent idp issuer URL: %w", err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("agent idp issuer must be an absolute http(s) URL with host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return errors.New("agent idp issuer must not contain query or fragment")
	}
	return nil
}

// ResolveAPIAudiences returns the accepted audience values when CSGHub's own API verifies Agent JWTs.
func ResolveAPIAudiences(cfg *config.Config) []string {
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, existing := range out {
			if existing == v {
				return
			}
		}
		out = append(out, v)
	}
	if cfg != nil {
		add(cfg.AgentIDP.APIAudience)
		add(ResolveIssuer(cfg))
	}
	if len(out) == 0 {
		add(types.AgentIDPDefaultAPIAudience)
	}
	return out
}

func matchesAnyAudience(tokenAud jwt.ClaimStrings, accepted []string) bool {
	for _, a := range tokenAud {
		for _, want := range accepted {
			if a == want {
				return true
			}
		}
	}
	return false
}

func computeEd25519Thumbprint(x string) string {
	canonical := fmt.Sprintf(`{"crv":"Ed25519","kty":"OKP","x":%q}`, x)
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func parseEd25519PrivateKey(raw string) (ed25519.PrivateKey, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\n`, "\n")

	// 1. PKCS#8 PEM format
	if block, _ := pem.Decode([]byte(normalized)); block != nil {
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS#8 private key: %w", err)
		}
		edKey, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("PKCS#8 key is not Ed25519")
		}
		return edKey, nil
	}

	// 2. Private JWK JSON format ({"kty":"OKP","crv":"Ed25519","d":"..."})
	if strings.HasPrefix(normalized, "{") {
		var jwk struct {
			Kty string `json:"kty"`
			Crv string `json:"crv"`
			D   string `json:"d"`
		}
		if err := json.Unmarshal([]byte(normalized), &jwk); err != nil {
			return nil, fmt.Errorf("parse JWK private key: %w", err)
		}
		if jwk.Kty != "OKP" || jwk.Crv != "Ed25519" || strings.TrimSpace(jwk.D) == "" {
			return nil, errors.New("JWK must be OKP Ed25519 with private field d")
		}
		seed, err := decodeEd25519Coordinate(jwk.D)
		if err != nil {
			return nil, fmt.Errorf("decode JWK d: %w", err)
		}
		return ed25519.NewKeyFromSeed(seed), nil
	}

	// 3. Raw base64 / base64url encoded 32-byte seed or 64-byte private key
	decoded, err := decodeFlexibleBase64(normalized)
	if err != nil {
		return nil, fmt.Errorf("decode base64 private key: %w", err)
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	default:
		return nil, fmt.Errorf("unexpected Ed25519 key length %d", len(decoded))
	}
}

func parseLegacyPublicKeys(raw string) ([]types.AgentIDPJWK, error) {
	raw = strings.TrimSpace(raw)
	var keys []types.AgentIDPJWK
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &keys); err != nil {
			return nil, err
		}
	} else {
		var jwks types.AgentIDPJWKS
		if err := json.Unmarshal([]byte(raw), &jwks); err != nil {
			return nil, err
		}
		keys = jwks.Keys
	}
	for i := range keys {
		keys[i].Kty = strings.TrimSpace(keys[i].Kty)
		keys[i].Crv = strings.TrimSpace(keys[i].Crv)
		keys[i].Kid = strings.TrimSpace(keys[i].Kid)
		keys[i].X = strings.TrimSpace(keys[i].X)
		if keys[i].Kty != "OKP" || keys[i].Crv != "Ed25519" || keys[i].X == "" {
			return nil, fmt.Errorf("legacy key #%d must be OKP Ed25519 with x", i)
		}
		if keys[i].Kid == "" {
			keys[i].Kid = computeEd25519Thumbprint(keys[i].X)
		}
	}
	return keys, nil
}

func decodeEd25519Coordinate(encoded string) ([]byte, error) {
	if strings.Contains(encoded, "=") {
		return nil, errors.New("coordinate must be unpadded base64url")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("expected %d bytes, got %d", ed25519.PublicKeySize, len(raw))
	}
	return raw, nil
}

func decodeFlexibleBase64(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
	} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64 encoding")
}

// Verifier validates EdDSA Agent JWTs using either local public keys (KeyRing)
// or a cached remote JWKS endpoint (such as the user service's /.well-known/agentid-jwks)
// so verifier services like api never need access to the IDP private signing key.
type Verifier struct {
	staticRing         *KeyRing
	jwksURL            string
	httpClient         *http.Client
	cacheTTL           time.Duration
	minRefreshInterval time.Duration
	errorBackoff       time.Duration
	now                func() time.Time

	cacheMu       sync.RWMutex
	refreshMu     sync.Mutex
	cachedRing    *KeyRing
	lastFetchedAt time.Time
	lastFailedAt  time.Time
	lastFetchErr  error
}

// NewVerifier creates a Verifier backed by staticRing (when non-nil) and/or remote jwksURL.
func NewVerifier(staticRing *KeyRing, jwksURL string) *Verifier {
	return &Verifier{
		staticRing:         staticRing,
		jwksURL:            strings.TrimSpace(jwksURL),
		httpClient:         &http.Client{Timeout: jwksFetchTimeout},
		cacheTTL:           jwksCacheTTL,
		minRefreshInterval: jwksMinRefreshInterval,
		errorBackoff:       jwksErrorBackoff,
		now:                time.Now,
	}
}

// NewVerifierFromConfig builds a Verifier from cfg: if local keys (private or legacy public)
// are configured they are checked first, with remote JWKS fallback from the user service's
// /.well-known/agentid-jwks endpoint when a kid is not present locally.
func NewVerifierFromConfig(cfg *config.Config) (*Verifier, error) {
	if cfg == nil {
		return nil, nil
	}
	if iss := ResolveIssuer(cfg); iss != "" {
		if err := ValidateIssuer(iss); err != nil {
			return nil, err
		}
	}
	staticRing, err := NewKeyRingFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	var jwksURL string
	if host := strings.TrimRight(strings.TrimSpace(cfg.User.Host), "/"); host != "" && cfg.User.Port > 0 {
		jwksURL = fmt.Sprintf("%s:%d%s", host, cfg.User.Port, types.AgentIDPJWKSPath)
	}
	if staticRing == nil && jwksURL == "" {
		return nil, nil
	}
	return NewVerifier(staticRing, jwksURL), nil
}

// VerifyAgentToken verifies an EdDSA Agent JWT against local keys and/or cached remote JWKS.
// On an unknown kid, it triggers at most one cooldown-guarded JWKS refresh to pick up rotated keys.
func (v *Verifier) VerifyAgentToken(ctx context.Context, tokenString, expectedIssuer string, acceptedAudiences []string) (*types.AgentJWTClaims, error) {
	if v == nil {
		return nil, types.ErrAgentIDPNotConfigured
	}
	kid := extractUnverifiedKid(tokenString)
	if v.staticRing != nil {
		claims, err := v.staticRing.VerifyAgentToken(tokenString, expectedIssuer, acceptedAudiences)
		if err == nil {
			return claims, nil
		}
		// If remote JWKS is configured and the token's kid is not in staticRing (e.g. api holds
		// only legacy public keys while the active signing key lives in user's JWKS), fall through.
		if v.jwksURL == "" || kid == "" || v.staticRing.hasKid(kid) {
			return nil, err
		}
	}
	if v.jwksURL == "" {
		return nil, types.ErrAgentIDPNotConfigured
	}

	ring, err := v.getRemoteRing(ctx, false)
	if err != nil {
		return nil, err
	}
	if ring != nil {
		if claims, verifyErr := ring.VerifyAgentToken(tokenString, expectedIssuer, acceptedAudiences); verifyErr == nil {
			return claims, nil
		}
		// Only force-refresh when the token's kid is absent from the cached ring and cooldown elapsed.
		if kid != "" && !ring.hasKid(kid) {
			refreshed, refreshErr := v.getRemoteRing(ctx, true)
			if refreshErr == nil && refreshed != nil {
				return refreshed.VerifyAgentToken(tokenString, expectedIssuer, acceptedAudiences)
			}
		}
	}
	return nil, types.ErrAgentAuthUnauthorized
}

func (r *KeyRing) hasKid(kid string) bool {
	if r == nil {
		return false
	}
	_, ok := r.verifyKeys[kid]
	return ok
}

func (v *Verifier) getRemoteRing(ctx context.Context, forceRefresh bool) (*KeyRing, error) {
	if cached, cachedErr, ok := v.cachedRingIfUsable(v.now(), forceRefresh); ok {
		return cached, cachedErr
	}

	// Serialize network refreshes with refreshMu without holding cacheMu across HTTP I/O,
	// so concurrent readers using cached keys never stall while a refresh is in flight.
	v.refreshMu.Lock()
	defer v.refreshMu.Unlock()

	if cached, cachedErr, ok := v.cachedRingIfUsable(v.now(), forceRefresh); ok {
		return cached, cachedErr
	}

	// Detach from caller cancellation so an aborting client cannot poison the shared refresh.
	timeout := jwksFetchTimeout
	if v.httpClient != nil && v.httpClient.Timeout > 0 {
		timeout = v.httpClient.Timeout
	}
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	fetched, err := v.fetchJWKS(fetchCtx)
	finishedAt := v.now()

	v.cacheMu.Lock()
	defer v.cacheMu.Unlock()
	if err != nil {
		v.lastFailedAt = finishedAt
		v.lastFetchErr = err
		if v.cachedRing != nil {
			return v.cachedRing, nil
		}
		return nil, err
	}
	v.cachedRing = fetched
	v.lastFetchedAt = finishedAt
	v.lastFailedAt = time.Time{}
	v.lastFetchErr = nil
	return fetched, nil
}

func (v *Verifier) cachedRingIfUsable(now time.Time, forceRefresh bool) (*KeyRing, error, bool) {
	v.cacheMu.RLock()
	cached := v.cachedRing
	lastFetched := v.lastFetchedAt
	lastFailed := v.lastFailedAt
	lastErr := v.lastFetchErr
	v.cacheMu.RUnlock()

	if !lastFailed.IsZero() && now.Sub(lastFailed) < v.errorBackoff {
		if cached != nil {
			return cached, nil, true
		}
		if lastErr != nil {
			return nil, lastErr, true
		}
	}
	if !forceRefresh && cached != nil && now.Sub(lastFetched) < v.cacheTTL {
		return cached, nil, true
	}
	if forceRefresh && !lastFetched.IsZero() && now.Sub(lastFetched) < v.minRefreshInterval {
		return cached, nil, true
	}
	return nil, nil, false
}

func (v *Verifier) fetchJWKS(ctx context.Context) (*KeyRing, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build jwks request: %w", err)
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch agent idp jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch agent idp jwks: unexpected status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, jwksMaxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read agent idp jwks: %w", err)
	}
	ring, err := NewKeyRing(Options{LegacyPublicKeys: string(body)})
	if err != nil {
		return nil, fmt.Errorf("parse remote agent idp jwks: %w", err)
	}
	if ring == nil || len(ring.verifyKeys) == 0 {
		return nil, errors.New("remote agent idp jwks returned no keys")
	}
	return ring, nil
}

func extractUnverifiedKid(tokenString string) string {
	dot := strings.IndexByte(tokenString, '.')
	if dot <= 0 {
		return ""
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(tokenString[:dot])
	if err != nil {
		return ""
	}
	var hdr struct {
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return ""
	}
	return strings.TrimSpace(hdr.Kid)
}
