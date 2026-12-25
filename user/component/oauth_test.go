package component

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "github.com/uptrace/bun/driver/sqliteshim"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"
)

type fakeOAuthRedis struct {
	cache.RedisClient
	mu   sync.Mutex
	data map[string]string
}

func newFakeOAuthRedis() *fakeOAuthRedis {
	return &fakeOAuthRedis{data: make(map[string]string)}
}

func (f *fakeOAuthRedis) SetEx(_ context.Context, key, value string, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[key] = value
	return nil
}

func (f *fakeOAuthRedis) SetNX(_ context.Context, key, value string, _ time.Duration) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data[key]; ok {
		return false, nil
	}
	f.data[key] = value
	return true, nil
}

func (f *fakeOAuthRedis) Get(_ context.Context, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.data[key]
	if !ok {
		return "", redis.Nil
	}
	return v, nil
}

func (f *fakeOAuthRedis) Exists(_ context.Context, key string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data[key]; ok {
		return 1, nil
	}
	return 0, nil
}

func (f *fakeOAuthRedis) RunScript(_ context.Context, _ string, keys []string, args ...any) (any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := keys[0]
	v, ok := f.data[key]
	if !ok {
		return []any{"missing", ""}, nil
	}
	if strings.HasPrefix(v, "used:") {
		return []any{"replayed", strings.TrimPrefix(v, "used:")}, nil
	}
	sid, _ := args[0].(string)
	f.data[key] = "used:" + sid
	return []any{"ok", v}, nil
}

type fakeOAuthStore struct {
	mu                    sync.Mutex
	clients               map[string]*database.OAuthClient
	sessions              map[string]*database.OAuthSession
	tokens                map[string]*database.OAuthRefreshToken
	nextID                int64
	now                   func() time.Time
	onBeforeCreateSession func(sessionID string)
}

func newFakeOAuthStore(now func() time.Time) *fakeOAuthStore {
	return &fakeOAuthStore{
		clients:  make(map[string]*database.OAuthClient),
		sessions: make(map[string]*database.OAuthSession),
		tokens:   make(map[string]*database.OAuthRefreshToken),
		nextID:   1,
		now:      now,
	}
}

func (s *fakeOAuthStore) FindClientByClientID(_ context.Context, clientID string) (*database.OAuthClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clients[clientID]
	if !ok {
		return nil, errorx.ErrDatabaseNoRows
	}
	cp := *c
	return &cp, nil
}

func (s *fakeOAuthStore) ListClients(_ context.Context, keyword string, per, page int) ([]database.OAuthClient, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kw := strings.ToLower(strings.TrimSpace(keyword))
	var out []database.OAuthClient
	for _, c := range s.clients {
		if kw != "" && !strings.Contains(strings.ToLower(c.ClientID), kw) && !strings.Contains(strings.ToLower(c.Name), kw) {
			continue
		}
		out = append(out, *c)
	}
	return out, len(out), nil
}

func (s *fakeOAuthStore) CreateClient(_ context.Context, client *database.OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.clients[client.ClientID]; exists {
		return errorx.ErrDatabaseDuplicateKey
	}
	cp := *client
	cp.ID = s.nextID
	s.nextID++
	s.clients[cp.ClientID] = &cp
	client.ID = cp.ID
	return nil
}

func (s *fakeOAuthStore) UpdateClient(_ context.Context, client *database.OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.clients[client.ClientID]
	if !ok {
		return errorx.ErrDatabaseNoRows
	}
	existing.Name = client.Name
	existing.RedirectURIs = append([]string(nil), client.RedirectURIs...)
	existing.AllowedScopes = append([]string(nil), client.AllowedScopes...)
	existing.IsActive = client.IsActive
	return nil
}

func (s *fakeOAuthStore) UpdateClientSecretHash(_ context.Context, clientID, secretHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.clients[clientID]
	if !ok {
		return errorx.ErrDatabaseNoRows
	}
	existing.ClientSecretHash = secretHash
	return nil
}

func (s *fakeOAuthStore) CreateSessionWithRefreshToken(_ context.Context, session *database.OAuthSession, refresh *database.OAuthRefreshToken) error {
	if s.onBeforeCreateSession != nil {
		s.onBeforeCreateSession(session.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sc := *session
	s.sessions[session.ID] = &sc
	rc := *refresh
	rc.ID = s.nextID
	s.nextID++
	s.tokens[rc.TokenHash] = &rc
	return nil
}

func (s *fakeOAuthStore) FindSessionByID(_ context.Context, sessionID string) (*database.OAuthSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return nil, errorx.ErrDatabaseNoRows
	}
	cp := *sess
	return &cp, nil
}

func (s *fakeOAuthStore) FindRefreshTokenByHash(_ context.Context, tokenHash string) (*database.OAuthRefreshToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, ok := s.tokens[tokenHash]
	if !ok {
		return nil, errorx.ErrDatabaseNoRows
	}
	cp := *tok
	return &cp, nil
}

type fakeRefreshOps struct {
	store   *fakeOAuthStore
	session *database.OAuthSession
	token   *database.OAuthRefreshToken
	now     time.Time
}

func (o *fakeRefreshOps) CommitRotation(_ context.Context, params database.OAuthRefreshCommitParams) error {
	orig := o.store.tokens[o.token.TokenHash]
	orig.Status = types.OAuthRefreshTokenStatusRotated
	orig.RotatedAt = o.now
	orig.UsedAt = o.now
	orig.IdempPayload = append([]byte(nil), params.IdempPayload...)
	orig.IdempExpiresAt = params.IdempExpiresAt

	if orig.ParentID > 0 {
		for _, tok := range o.store.tokens {
			if tok.ID == orig.ParentID {
				tok.IdempPayload = nil
				tok.IdempExpiresAt = time.Time{}
			}
		}
	}
	next := &database.OAuthRefreshToken{
		ID:        o.store.nextID,
		TokenHash: params.NewTokenHash,
		SessionID: o.session.ID,
		ParentID:  orig.ID,
		Status:    types.OAuthRefreshTokenStatusActive,
		ExpiresAt: params.NewExpiresAt,
		CreatedAt: o.now,
	}
	o.store.nextID++
	o.store.tokens[next.TokenHash] = next
	o.store.sessions[o.session.ID].LastUsedAt = o.now
	return nil
}

func (o *fakeRefreshOps) RevokeSession(_ context.Context, reason string) error {
	sess := o.store.sessions[o.session.ID]
	sess.Status = types.OAuthSessionStatusRevoked
	sess.RevokedReason = reason
	for _, tok := range o.store.tokens {
		if tok.SessionID == o.session.ID {
			tok.Status = types.OAuthRefreshTokenStatusRevoked
			tok.IdempPayload = nil
			tok.IdempExpiresAt = time.Time{}
		}
	}
	return nil
}

func (s *fakeOAuthStore) RunRefreshTx(ctx context.Context, tokenHash string, fn func(ctx context.Context, state *database.OAuthRefreshRotationState, ops database.OAuthRefreshTxOps) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, ok := s.tokens[tokenHash]
	if !ok {
		return errorx.ErrDatabaseNoRows
	}
	sess, ok := s.sessions[tok.SessionID]
	if !ok {
		return errorx.ErrDatabaseNoRows
	}
	now := s.now().UTC()
	state := &database.OAuthRefreshRotationState{
		Now:     now,
		Session: &database.OAuthSession{},
		Token:   &database.OAuthRefreshToken{},
	}
	*state.Session = *sess
	*state.Token = *tok
	if tok.Status == types.OAuthRefreshTokenStatusRotated {
		for _, cand := range s.tokens {
			if cand.SessionID == sess.ID && cand.ParentID == tok.ID {
				if cand.Status == types.OAuthRefreshTokenStatusActive {
					state.LatestActiveTokenID = cand.ID
				} else {
					state.ChildUsed = true
				}
			}
		}
	}
	// Snapshot store maps so a non-nil callback error rolls back mutations just like bun.DB.RunInTx.
	sessionsSnap := make(map[string]*database.OAuthSession, len(s.sessions))
	for k, v := range s.sessions {
		cp := *v
		sessionsSnap[k] = &cp
	}
	tokensSnap := make(map[string]*database.OAuthRefreshToken, len(s.tokens))
	for k, v := range s.tokens {
		cp := *v
		cp.IdempPayload = append([]byte(nil), v.IdempPayload...)
		tokensSnap[k] = &cp
	}
	nextIDSnap := s.nextID

	ops := &fakeRefreshOps{store: s, session: sess, token: tok, now: now}
	if err := fn(ctx, state, ops); err != nil {
		s.sessions = sessionsSnap
		s.tokens = tokensSnap
		s.nextID = nextIDSnap
		return err
	}
	return nil
}

func (s *fakeOAuthStore) RevokeSession(_ context.Context, sessionID, reason string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		return false, nil
	}
	sess.Status = types.OAuthSessionStatusRevoked
	sess.RevokedReason = reason
	for _, tok := range s.tokens {
		if tok.SessionID == sessionID {
			tok.Status = types.OAuthRefreshTokenStatusRevoked
			tok.IdempPayload = nil
			tok.IdempExpiresAt = time.Time{}
		}
	}
	return true, nil
}

func (s *fakeOAuthStore) RevokeUserSessions(_ context.Context, userUUID, reason string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for id, sess := range s.sessions {
		if sess.UserUUID == userUUID && sess.Status == types.OAuthSessionStatusActive {
			sess.Status = types.OAuthSessionStatusRevoked
			sess.RevokedReason = reason
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *fakeOAuthStore) CleanupExpiredRefreshTokens(_ context.Context, _ time.Duration) error {
	return nil
}

func makePKCEPair() (verifier, challenge string) {
	verifier = "abcdefghijklmnopqrstuvwxyz0123456789-._~ABCD1234"
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

func newTestOAuthEnv(t *testing.T) (*oauthComponentImpl, *fakeOAuthStore, *mockdb.MockUserStore, *fakeOAuthRedis, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	cfg.Frontend.URL = "https://portal.example.com"

	store := newFakeOAuthStore(nowFn)
	store.clients["csghub-opencode"] = &database.OAuthClient{
		ClientID:      "csghub-opencode",
		Name:          "OpenCode CLI",
		ClientType:    types.OAuthClientTypePublic,
		RedirectURIs:  []string{"http://127.0.0.1/callback"},
		AllowedScopes: []string{"*"},
		IsActive:      true,
	}
	store.clients["partner-web"] = &database.OAuthClient{
		ClientID:         "partner-web",
		Name:             "Partner Web",
		ClientType:       types.OAuthClientTypeConfidential,
		ClientSecretHash: sha256Hex("super-secret-value"),
		RedirectURIs:     []string{"https://partner.example.com/cb"},
		AllowedScopes:    []string{"*"},
		IsActive:         true,
	}

	userStore := mockdb.NewMockUserStore(t)
	rc := newFakeOAuthRedis()
	comp := NewOAuthComponentWithDeps(cfg, store, userStore, rc).(*oauthComponentImpl)
	comp.now = nowFn
	return comp, store, userStore, rc, &now
}

func TestOAuthComponent_MetadataAndAuthorizeValidation(t *testing.T) {
	comp, _, _, _, _ := newTestOAuthEnv(t)
	ctx := context.Background()

	meta, err := comp.Metadata(ctx)
	require.NoError(t, err)
	require.Equal(t, "https://hub.example.com", meta.Issuer)
	require.True(t, meta.AuthorizationResponseIssParameterSupported)
	require.Equal(t, []string{"S256"}, meta.CodeChallengeMethodsSupported)

	_, challenge := makePKCEPair()
	// Invalid redirect_uri must NOT produce a RedirectURL (anti-Open Redirect).
	_, err = comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "https://evil.example.com/cb",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Empty(t, protoErr.RedirectURL)

	// Valid loopback dynamic port without optional state succeeds (OAuth 2.1 §4.1.1).
	res, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:54321/callback",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, err := url.Parse(res.RedirectURL)
	require.NoError(t, err)
	flowToken := u.Query().Get("flow_token")
	require.NotEmpty(t, flowToken)

	// Valid client + redirect with invalid PKCE redirects error with iss (RFC 9207).
	_, err = comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:54321/callback",
		CodeChallenge:       "short",
		CodeChallengeMethod: "plain",
		State:               "st-1",
	})
	require.ErrorAs(t, err, &protoErr)
	require.Contains(t, protoErr.RedirectURL, "error=invalid_request")
	require.Contains(t, protoErr.RedirectURL, "state=st-1")
	require.Contains(t, protoErr.RedirectURL, "iss=https%3A%2F%2Fhub.example.com")
}

func TestOAuthComponent_CodeExchangeReplayAndRefreshGraceAndReuse(t *testing.T) {
	comp, store, userStore, rc, now := newTestOAuthEnv(t)
	ctx := context.Background()

	alice := &database.User{UUID: "user-uuid-1", Username: "alice", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(alice, nil)
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-1", now.Unix()).Return(nil)

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:54321/callback",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
		State:               "s-123",
	})
	require.NoError(t, err)
	u, _ := url.Parse(authRes.RedirectURL)
	flowToken := u.Query().Get("flow_token")

	// Context works before decision.
	ctxResp, err := comp.AuthorizeContext(ctx, flowToken)
	require.NoError(t, err)
	require.Equal(t, "OpenCode CLI", ctxResp.ClientName)
	require.Equal(t, "http://127.0.0.1:54321", ctxResp.RedirectOrigin)

	// Decision succeeds once and rejects replay.
	decResp, err := comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{
		FlowToken: flowToken,
		Approved:  true,
	})
	require.NoError(t, err)
	cbURL, err := url.Parse(decResp.RedirectURL)
	require.NoError(t, err)
	code := cbURL.Query().Get("code")
	require.NotEmpty(t, code)
	require.Equal(t, "s-123", cbURL.Query().Get("state"))
	require.Equal(t, "https://hub.example.com", cbURL.Query().Get("iss"))

	_, err = comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{
		FlowToken: flowToken,
		Approved:  true,
	})
	require.Error(t, err)

	// Exchange code for initial token pair.
	tok1, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		Code:            code,
		RedirectURI:     "http://127.0.0.1:54321/callback",
		CodeVerifier:    verifier,
	})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.AccessToken)
	require.True(t, strings.HasPrefix(tok1.RefreshToken, oauthRefreshTokenPrefix))
	require.Equal(t, "*", tok1.Scope)

	// Advance 5 minutes and rotate refresh token -> RT2.
	*now = now.Add(5 * time.Minute)
	tok2, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok1.RefreshToken,
	})
	require.NoError(t, err)
	require.NotEqual(t, tok1.RefreshToken, tok2.RefreshToken)

	// Concurrent/dropped-response retry of RT1 within 10s grace window returns identical tok2!
	*now = now.Add(3 * time.Second)
	tok2Retry, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok1.RefreshToken,
	})
	require.NoError(t, err)
	require.Equal(t, tok2.AccessToken, tok2Retry.AccessToken)
	require.Equal(t, tok2.RefreshToken, tok2Retry.RefreshToken)

	// Reuse of RT1 AFTER 10s grace window revokes the entire session family!
	*now = now.Add(15 * time.Second)
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok1.RefreshToken,
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, "invalid_grant", protoErr.Code)

	// Subsequent attempt with RT2 must also fail because the session was revoked.
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok2.RefreshToken,
	})
	require.Error(t, err)
	for sid, sess := range store.sessions {
		require.Equal(t, types.OAuthSessionStatusRevoked, sess.Status)
		cached, cErr := rc.Get(ctx, types.OAuthSessionActiveKeyPrefix+sid)
		require.NoError(t, cErr)
		require.Equal(t, types.OAuthSessionStatusRevoked, cached)
	}
}

func TestOAuthComponent_AuthCodeReplayRevokesSessionAndCutoffBlocksRefresh(t *testing.T) {
	comp, store, userStore, _, now := newTestOAuthEnv(t)
	ctx := context.Background()

	alice := &database.User{UUID: "user-uuid-2", Username: "bob", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-2").Return(alice, nil)
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-2", now.Unix()).Return(nil).Once()

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:40000/callback",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, _ := url.Parse(authRes.RedirectURL)
	decResp, err := comp.AuthorizeDecision(ctx, "user-uuid-2", types.OAuthAuthorizeDecisionReq{
		FlowToken: u.Query().Get("flow_token"),
		Approved:  true,
	})
	require.NoError(t, err)
	cbURL, _ := url.Parse(decResp.RedirectURL)
	code := cbURL.Query().Get("code")

	tok, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		Code:            code,
		RedirectURI:     "http://127.0.0.1:40000/callback",
		CodeVerifier:    verifier,
	})
	require.NoError(t, err)
	require.NotEmpty(t, tok.RefreshToken)

	// Replaying the exact same authorization code MUST revoke the session issued from it!
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		Code:            code,
		RedirectURI:     "http://127.0.0.1:40000/callback",
		CodeVerifier:    verifier,
	})
	require.Error(t, err)
	require.Len(t, store.sessions, 1)
	for _, sess := range store.sessions {
		require.Equal(t, types.OAuthSessionStatusRevoked, sess.Status)
		require.Equal(t, "authorization_code_replay", sess.RevokedReason)
	}

	// Test global revocation cutoff blocking refresh_token.
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-2", now.Unix()).Return(errorx.ErrInvalidJWT).Once()
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-2", now.Add(time.Second).Unix()).Return(nil).Once()
	authRes2, _ := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType: "code", ClientID: "csghub-opencode", RedirectURI: "http://127.0.0.1:40001/callback",
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	})
	u2, _ := url.Parse(authRes2.RedirectURL)
	dec2, _ := comp.AuthorizeDecision(ctx, "user-uuid-2", types.OAuthAuthorizeDecisionReq{FlowToken: u2.Query().Get("flow_token"), Approved: true})
	cb2, _ := url.Parse(dec2.RedirectURL)
	tok2, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "authorization_code", OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"}, Code: cb2.Query().Get("code"),
		RedirectURI: "http://127.0.0.1:40001/callback", CodeVerifier: verifier,
	})
	require.NoError(t, err)

	// Now global revocation cutoff rejects the session's auth_time on refresh!
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-2", now.Add(time.Second).Unix()).Return(errorx.ErrInvalidJWT).Once()
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token", OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"}, RefreshToken: tok2.RefreshToken,
	})
	require.Error(t, err)
}

func TestOAuthComponent_RevokeSplitSemanticsAndConfidentialAuth(t *testing.T) {
	comp, store, userStore, rc, now := newTestOAuthEnv(t)
	ctx := context.Background()

	// Multiple auth methods (Basic + Body) rejected with 400 invalid_request.
	_, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{
			UsedBasicAuth:         true,
			UsedBodyAuth:          true,
			BasicAuthClientID:     "partner-web",
			BasicAuthClientSecret: "super-secret-value",
			ClientSecret:          "super-secret-value",
		},
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, http.StatusBadRequest, protoErr.HTTPStatus)
	require.Equal(t, "invalid_request", protoErr.Code)

	// Conflicting Basic client_id and body client_id rejected with 400 invalid_request.
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{
			UsedBasicAuth:         true,
			BasicAuthClientID:     "partner-web",
			BasicAuthClientSecret: "super-secret-value",
			ClientID:              "other-client",
		},
	})
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, http.StatusBadRequest, protoErr.HTTPStatus)
	require.Equal(t, "invalid_request", protoErr.Code)

	// Invalid Basic auth returns 401 + BasicAuthChallenge.
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{
			UsedBasicAuth:         true,
			BasicAuthClientID:     "partner-web",
			BasicAuthClientSecret: "wrong",
		},
	})
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, http.StatusUnauthorized, protoErr.HTTPStatus)
	require.True(t, protoErr.BasicAuthChallenge)

	// Issue a valid session for partner-web and test access_token vs refresh_token revocation.
	alice := &database.User{UUID: "user-uuid-3", Username: "carol", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-3").Return(alice, nil)
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-3", now.Unix()).Return(nil)

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType: "code", ClientID: "partner-web", RedirectURI: "https://partner.example.com/cb",
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, _ := url.Parse(authRes.RedirectURL)
	dec, _ := comp.AuthorizeDecision(ctx, "user-uuid-3", types.OAuthAuthorizeDecisionReq{FlowToken: u.Query().Get("flow_token"), Approved: true})
	cb, _ := url.Parse(dec.RedirectURL)
	partnerBasic := types.OAuthClientAuth{UsedBasicAuth: true, BasicAuthClientID: "partner-web", BasicAuthClientSecret: "super-secret-value"}
	tok, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "authorization_code", Code: cb.Query().Get("code"), RedirectURI: "https://partner.example.com/cb",
		CodeVerifier: verifier, OAuthClientAuth: partnerBasic,
	})
	require.NoError(t, err)

	var sid string
	for id := range store.sessions {
		sid = id
	}

	// Revoking an unexpired access_token blacklists only its jti and keeps the 90-day session active!
	err = comp.Revoke(ctx, types.OAuthRevokeReq{
		Token: tok.AccessToken, TokenTypeHint: "access_token", OAuthClientAuth: partnerBasic,
	})
	require.NoError(t, err)
	require.Equal(t, types.OAuthSessionStatusActive, store.sessions[sid].Status)
	hasATRevoked := false
	for k := range rc.data {
		if strings.HasPrefix(k, types.OAuthATRevokedKeyPrefix) {
			hasATRevoked = true
		}
	}
	require.True(t, hasATRevoked)

	// Advance past access_token expiry: revoking expired access_token MUST NOT revoke session (anti-DoS)!
	*now = now.Add(35 * time.Minute)
	err = comp.Revoke(ctx, types.OAuthRevokeReq{
		Token: tok.AccessToken, TokenTypeHint: "access_token", OAuthClientAuth: partnerBasic,
	})
	require.NoError(t, err)
	require.Equal(t, types.OAuthSessionStatusActive, store.sessions[sid].Status)

	// Revoking refresh_token revokes the entire session.
	err = comp.Revoke(ctx, types.OAuthRevokeReq{
		Token: tok.RefreshToken, TokenTypeHint: "refresh_token", OAuthClientAuth: partnerBasic,
	})
	require.NoError(t, err)
	require.Equal(t, types.OAuthSessionStatusRevoked, store.sessions[sid].Status)
	require.False(t, errors.Is(err, errorx.ErrForbidden))
}

func TestOAuthComponent_SQLiteTablesAndRefreshRevocationCommit(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()

	core := bun.NewDB(sqlDB, sqlitedialect.New())
	for _, model := range []any{(*database.OAuthClient)(nil), (*database.OAuthSession)(nil), (*database.OAuthRefreshToken)(nil)} {
		_, err := core.NewCreateTable().Model(model).IfNotExists().Exec(ctx)
		require.NoError(t, err)
	}
	// Verify explicit table names match migration index and subquery targets.
	for _, idx := range []string{
		`CREATE INDEX IF NOT EXISTS idx_oauth_sessions_user_status ON oauth_sessions (user_uuid, status)`,
		`CREATE INDEX IF NOT EXISTS idx_oauth_refresh_tokens_session_status ON oauth_refresh_tokens (session_id, status)`,
	} {
		_, err := core.ExecContext(ctx, idx)
		require.NoError(t, err)
	}

	store := database.NewOAuthStoreWithDB(&database.DB{Core: core})
	_, err = core.NewInsert().Model(&database.OAuthClient{
		ClientID:      "sqlite-cli",
		Name:          "SQLite CLI",
		ClientType:    types.OAuthClientTypePublic,
		RedirectURIs:  []string{"http://127.0.0.1/callback/"},
		AllowedScopes: []string{"*"},
		IsActive:      true,
	}).Exec(ctx)
	require.NoError(t, err)

	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	cfg.Frontend.URL = "https://portal.example.com"
	rc := newFakeOAuthRedis()
	userStore := mockdb.NewMockUserStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	comp := NewOAuthComponentWithDeps(cfg, store, userStore, rc).(*oauthComponentImpl)
	comp.now = func() time.Time { return now }

	alice := &database.User{UUID: "sqlite-user-1", Username: "alice", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "sqlite-user-1").Return(alice, nil)
	userStore.EXPECT().CheckTokenIdentity(ctx, "sqlite-user-1", now.Unix()).Return(nil)

	// Trailing slash redirect_uri is accepted; empty-port colon is rejected.
	verifier, challenge := makePKCEPair()
	_, err = comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType: "code", ClientID: "sqlite-cli", RedirectURI: "http://127.0.0.1:/callback/",
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	})
	require.Error(t, err)

	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType: "code", ClientID: "sqlite-cli", RedirectURI: "http://127.0.0.1:43210/callback/",
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, _ := url.Parse(authRes.RedirectURL)
	dec, err := comp.AuthorizeDecision(ctx, "sqlite-user-1", types.OAuthAuthorizeDecisionReq{
		FlowToken: u.Query().Get("flow_token"), Approved: true,
	})
	require.NoError(t, err)
	cb, _ := url.Parse(dec.RedirectURL)
	tok1, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "authorization_code", OAuthClientAuth: types.OAuthClientAuth{ClientID: "sqlite-cli"},
		Code: cb.Query().Get("code"), RedirectURI: "http://127.0.0.1:43210/callback/", CodeVerifier: verifier,
	})
	require.NoError(t, err)

	// Rotate RT1 -> RT2 in SQLite.
	tok2, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token", OAuthClientAuth: types.OAuthClientAuth{ClientID: "sqlite-cli"}, RefreshToken: tok1.RefreshToken,
	})
	require.NoError(t, err)
	require.NotEqual(t, tok1.RefreshToken, tok2.RefreshToken)

	// Replay RT1 after RT2 is used -> must detect reuse AND commit revocation in SQLite!
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token", OAuthClientAuth: types.OAuthClientAuth{ClientID: "sqlite-cli"}, RefreshToken: tok2.RefreshToken,
	})
	require.NoError(t, err)

	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType: "refresh_token", OAuthClientAuth: types.OAuthClientAuth{ClientID: "sqlite-cli"}, RefreshToken: tok1.RefreshToken,
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, "invalid_grant", protoErr.Code)

	rt1Row, err := store.FindRefreshTokenByHash(ctx, sha256Hex(tok1.RefreshToken))
	require.NoError(t, err)
	sess, err := store.FindSessionByID(ctx, rt1Row.SessionID)
	require.NoError(t, err)
	require.Equal(t, types.OAuthSessionStatusRevoked, sess.Status)
	require.Equal(t, "refresh_token_reuse", sess.RevokedReason)

	// Verify RevokeUserSessions raw subquery against oauth_sessions works cleanly.
	_, err = store.RevokeUserSessions(ctx, "sqlite-user-1", "admin_revoke")
	require.NoError(t, err)
}

func TestOAuthComponent_VerifySessionDetachesSingleflightContext(t *testing.T) {
	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	oauthStore := mockdb.NewMockOAuthStore(t)
	oauthStore.EXPECT().FindSessionByID(mock.Anything, "sid-sf").RunAndReturn(func(ctx context.Context, _ string) (*database.OAuthSession, error) {
		require.NoError(t, ctx.Err())
		_, hasDeadline := ctx.Deadline()
		require.True(t, hasDeadline)
		return &database.OAuthSession{
			ID:        "sid-sf",
			UserUUID:  "u1",
			Status:    types.OAuthSessionStatusActive,
			ExpiresAt: now.Add(time.Hour),
		}, nil
	}).Once()

	userStore := mockdb.NewMockUserStore(t)
	userStore.EXPECT().CheckTokenIdentity(mock.Anything, "u1", mock.AnythingOfType("int64")).Return(nil).Once()

	rc := newFakeOAuthRedis()
	comp := NewOAuthComponentWithDeps(cfg, oauthStore, userStore, rc).(*oauthComponentImpl)
	comp.now = func() time.Time { return now }

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	resp, err := comp.VerifySession(canceledCtx, "sid-sf")
	require.NoError(t, err)
	require.True(t, resp.Active)
	require.Equal(t, "u1", resp.UserUUID)
}

func TestOAuthComponent_AdminClientCRUDAndSecretRotation(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := sql.Open("sqliteshim", ":memory:")
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()

	core := bun.NewDB(sqlDB, sqlitedialect.New())
	// Mirror the real migration DDL (including is_active DEFAULT true) so this test verifies
	// explicit is_active=false overrides the column default on read-back.
	type oauthClientDDL struct {
		bun.BaseModel    `bun:"table:oauth_clients"`
		ID               int64     `bun:",pk,autoincrement"`
		ClientID         string    `bun:",notnull,unique"`
		Name             string    `bun:",notnull"`
		ClientType       string    `bun:",notnull,default:'public'"`
		ClientSecretHash string    `bun:",nullzero"`
		RedirectURIs     []string  `bun:"redirect_uris,type:jsonb,notnull,default:'[]'"`
		AllowedScopes    []string  `bun:"allowed_scopes,type:jsonb,notnull,default:'[]'"`
		IsActive         bool      `bun:",notnull,default:true"`
		CreatedAt        time.Time `bun:",notnull,default:current_timestamp"`
		UpdatedAt        time.Time `bun:",notnull,default:current_timestamp"`
	}
	_, err = core.NewCreateTable().Model((*oauthClientDDL)(nil)).IfNotExists().Exec(ctx)
	require.NoError(t, err)

	store := database.NewOAuthStoreWithDB(&database.DB{Core: core})
	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	comp := NewOAuthComponentWithDeps(cfg, store, mockdb.NewMockUserStore(t), newFakeOAuthRedis())

	// Create a public client with omitted is_active (defaults to active) and confirm DB read-back.
	pubResp, err := comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		Name:         "My CLI",
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
	})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(pubResp.Client.ClientID, oauthClientIDPrefix))
	require.Empty(t, pubResp.ClientSecret)
	require.True(t, pubResp.Client.IsActive)
	storedPub, err := store.FindClientByClientID(ctx, pubResp.Client.ClientID)
	require.NoError(t, err)
	require.True(t, storedPub.IsActive)

	// Create a client with explicit is_active=true and confirm DB read-back.
	trueVal := true
	activeResp, err := comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "explicit-active-app",
		Name:         "Explicit Active App",
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
		IsActive:     &trueVal,
	})
	require.NoError(t, err)
	require.True(t, activeResp.Client.IsActive)
	storedActive, err := store.FindClientByClientID(ctx, "explicit-active-app")
	require.NoError(t, err)
	require.True(t, storedActive.IsActive)

	// Create a client with explicit is_active=false and confirm DB read-back preserves false.
	falseVal := false
	disabledResp, err := comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "explicit-disabled-app",
		Name:         "Explicit Disabled App",
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
		IsActive:     &falseVal,
	})
	require.NoError(t, err)
	require.False(t, disabledResp.Client.IsActive)
	storedDisabled, err := store.FindClientByClientID(ctx, "explicit-disabled-app")
	require.NoError(t, err)
	require.False(t, storedDisabled.IsActive)

	// Reject unsafe non-loopback http redirect_uri.
	_, err = comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		Name:         "Bad App",
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://evil.example.com/cb"},
	})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

	// Create a confidential client with explicit client_id and restricted allowed_scopes.
	confResp, err := comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:      "partner-app",
		Name:          "Partner App",
		ClientType:    types.OAuthClientTypeConfidential,
		RedirectURIs:  []string{"https://partner.example.com/callback"},
		AllowedScopes: []string{"read"},
	})
	require.NoError(t, err)
	require.Equal(t, "partner-app", confResp.Client.ClientID)
	require.Equal(t, []string{"read"}, confResp.Client.AllowedScopes)
	require.True(t, strings.HasPrefix(confResp.ClientSecret, oauthClientSecretPrefix))

	// Duplicate client_id is rejected.
	_, err = comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "partner-app",
		Name:         "Duplicate",
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/cb"},
	})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

	// List with keyword filter.
	listResp, err := comp.AdminListClients(ctx, "partner", 20, 1)
	require.NoError(t, err)
	require.Equal(t, 1, listResp.Total)
	require.Equal(t, "partner-app", listResp.Items[0].ClientID)

	// Update client name, redirect_uris, and disable it without omitting existing allowed_scopes.
	updated, err := comp.AdminUpdateClient(ctx, "partner-app", types.AdminUpdateOAuthClientReq{
		Name:         "Partner App v2",
		RedirectURIs: []string{"https://partner.example.com/cb2"},
		IsActive:     false,
	})
	require.NoError(t, err)
	require.Equal(t, "Partner App v2", updated.Name)
	require.False(t, updated.IsActive)
	require.Equal(t, []string{"read"}, updated.AllowedScopes)

	// Rotate secret succeeds for confidential client and rejects public client.
	rotResp, err := comp.AdminRotateClientSecret(ctx, "partner-app")
	require.NoError(t, err)
	require.NotEqual(t, confResp.ClientSecret, rotResp.ClientSecret)
	require.True(t, strings.HasPrefix(rotResp.ClientSecret, oauthClientSecretPrefix))

	_, err = comp.AdminRotateClientSecret(ctx, pubResp.Client.ClientID)
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

	// Name length boundary checks: counted in Unicode runes (128 allowed, 129 rejected) for both ASCII and CJK.
	ascii128 := strings.Repeat("a", 128)
	ascii129 := strings.Repeat("a", 129)
	cjk128 := strings.Repeat("中", 128)
	cjk129 := strings.Repeat("中", 129)

	cjkCreateResp, err := comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "cjk-128-app",
		Name:         cjk128,
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
	})
	require.NoError(t, err)
	require.Equal(t, cjk128, cjkCreateResp.Client.Name)

	asciiCreateResp, err := comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "ascii-128-app",
		Name:         ascii128,
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
	})
	require.NoError(t, err)
	require.Equal(t, ascii128, asciiCreateResp.Client.Name)

	_, err = comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "cjk-129-app",
		Name:         cjk129,
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
	})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

	_, err = comp.AdminCreateClient(ctx, types.AdminCreateOAuthClientReq{
		ClientID:     "ascii-129-app",
		Name:         ascii129,
		ClientType:   types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
	})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

	updatedCJK, err := comp.AdminUpdateClient(ctx, "ascii-128-app", types.AdminUpdateOAuthClientReq{
		Name:         cjk128,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
		IsActive:     true,
	})
	require.NoError(t, err)
	require.Equal(t, cjk128, updatedCJK.Name)

	_, err = comp.AdminUpdateClient(ctx, "ascii-128-app", types.AdminUpdateOAuthClientReq{
		Name:         cjk129,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
		IsActive:     true,
	})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)

	_, err = comp.AdminUpdateClient(ctx, "ascii-128-app", types.AdminUpdateOAuthClientReq{
		Name:         ascii129,
		RedirectURIs: []string{"http://127.0.0.1/callback"},
		IsActive:     true,
	})
	require.ErrorIs(t, err, errorx.ErrReqParamInvalid)
}

func TestOAuthComponent_AuthCodeConcurrentReplayRevokesSession(t *testing.T) {
	comp, store, userStore, rc, now := newTestOAuthEnv(t)
	ctx := context.Background()

	alice := &database.User{UUID: "user-uuid-1", Username: "alice", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(alice, nil)
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-1", now.Unix()).Return(nil)

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:54321/callback",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, err := url.Parse(authRes.RedirectURL)
	require.NoError(t, err)
	flowToken := u.Query().Get("flow_token")

	decRes, err := comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{
		FlowToken: flowToken,
		Approved:  true,
	})
	require.NoError(t, err)
	cbURL, err := url.Parse(decRes.RedirectURL)
	require.NoError(t, err)
	code := cbURL.Query().Get("code")
	require.NotEmpty(t, code)

	var createdSessionID string
	var replayErr error
	// Simulate concurrent replay request B arriving after A consumes the code in Redis
	// and before A commits the new session row into Postgres.
	store.onBeforeCreateSession = func(sessionID string) {
		createdSessionID = sessionID
		_, replayErr = comp.Token(ctx, types.OAuthTokenReq{
			GrantType:       "authorization_code",
			OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
			Code:            code,
			RedirectURI:     "http://127.0.0.1:54321/callback",
			CodeVerifier:    verifier,
		})
	}

	resp, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		Code:            code,
		RedirectURI:     "http://127.0.0.1:54321/callback",
		CodeVerifier:    verifier,
	})
	require.Nil(t, resp)

	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, "invalid_grant", protoErr.Code)

	var replayProtoErr *OAuthProtocolError
	require.ErrorAs(t, replayErr, &replayProtoErr)
	require.Equal(t, "invalid_grant", replayProtoErr.Code)

	// Session must be revoked in BOTH DB and Redis (must not survive as "active").
	require.NotEmpty(t, createdSessionID)
	sess, findErr := store.FindSessionByID(ctx, createdSessionID)
	require.NoError(t, findErr)
	require.Equal(t, types.OAuthSessionStatusRevoked, sess.Status)

	cachedStatus, getErr := rc.Get(ctx, types.OAuthSessionActiveKeyPrefix+createdSessionID)
	require.NoError(t, getErr)
	require.Equal(t, types.OAuthSessionStatusRevoked, cachedStatus)
}

func TestOAuthComponent_RefreshTransientDBErrorPreservesSession(t *testing.T) {
	comp, store, userStore, _, now := newTestOAuthEnv(t)
	ctx := context.Background()

	alice := &database.User{UUID: "user-uuid-1", Username: "alice", AccountStatus: types.AccountStatusActive}

	// Issue an initial session + refresh token.
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(alice, nil).Twice()
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-1", now.Unix()).Return(nil).Once()

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:54321/callback",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, err := url.Parse(authRes.RedirectURL)
	require.NoError(t, err)
	decRes, err := comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{
		FlowToken: u.Query().Get("flow_token"),
		Approved:  true,
	})
	require.NoError(t, err)
	cbURL, err := url.Parse(decRes.RedirectURL)
	require.NoError(t, err)

	tok1, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		Code:            cbURL.Query().Get("code"),
		RedirectURI:     "http://127.0.0.1:54321/callback",
		CodeVerifier:    verifier,
	})
	require.NoError(t, err)

	var sessionID string
	for id := range store.sessions {
		sessionID = id
	}
	require.NotEmpty(t, sessionID)

	// 1. Transient DB error in FindByUUID must return 500 server_error and NOT revoke session.
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(nil, context.DeadlineExceeded).Once()
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok1.RefreshToken,
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, http.StatusInternalServerError, protoErr.HTTPStatus)
	require.Equal(t, "server_error", protoErr.Code)

	sess, err := store.FindSessionByID(ctx, sessionID)
	require.NoError(t, err)
	require.Equal(t, types.OAuthSessionStatusActive, sess.Status)

	// 2. Transient DB error in CheckTokenIdentity must return 500 server_error and NOT revoke session.
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(alice, nil).Once()
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-1", now.Unix()).Return(errors.New("read credential validity: connection reset")).Once()
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok1.RefreshToken,
	})
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, http.StatusInternalServerError, protoErr.HTTPStatus)
	require.Equal(t, "server_error", protoErr.Code)

	sess, err = store.FindSessionByID(ctx, sessionID)
	require.NoError(t, err)
	require.Equal(t, types.OAuthSessionStatusActive, sess.Status)

	// 3. Once DB recovers, the original refresh token still rotates cleanly.
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(alice, nil).Once()
	userStore.EXPECT().CheckTokenIdentity(ctx, "user-uuid-1", now.Unix()).Return(nil).Once()
	tok2, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "refresh_token",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		RefreshToken:    tok1.RefreshToken,
	})
	require.NoError(t, err)
	require.NotEmpty(t, tok2.AccessToken)
	require.NotEqual(t, tok1.RefreshToken, tok2.RefreshToken)
}

func TestOAuthComponent_MiniredisRealLuaAuthCodeConsumeAndReplay(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rc, err := cache.NewCache(ctx, cache.RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	cfg.Frontend.URL = "https://portal.example.com"

	store := newFakeOAuthStore(func() time.Time { return now })
	store.clients["cli"] = &database.OAuthClient{
		ClientID: "cli", Name: "CLI", ClientType: types.OAuthClientTypePublic,
		RedirectURIs: []string{"http://127.0.0.1/cb"}, AllowedScopes: []string{"*"}, IsActive: true,
	}
	userStore := mockdb.NewMockUserStore(t)
	alice := &database.User{UUID: "u-lua", Username: "alice", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "u-lua").Return(alice, nil)
	userStore.EXPECT().CheckTokenIdentity(ctx, "u-lua", now.Unix()).Return(nil)

	comp := NewOAuthComponentWithDeps(cfg, store, userStore, rc).(*oauthComponentImpl)
	comp.now = func() time.Time { return now }

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType: "code", ClientID: "cli", RedirectURI: "http://127.0.0.1:50000/cb",
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, _ := url.Parse(authRes.RedirectURL)
	decRes, err := comp.AuthorizeDecision(ctx, "u-lua", types.OAuthAuthorizeDecisionReq{
		FlowToken: u.Query().Get("flow_token"), Approved: true,
	})
	require.NoError(t, err)
	cbURL, _ := url.Parse(decRes.RedirectURL)
	code := cbURL.Query().Get("code")

	// First exchange runs real Lua in miniredis and issues a session.
	tok, err := comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "cli"},
		Code:            code,
		RedirectURI:     "http://127.0.0.1:50000/cb",
		CodeVerifier:    verifier,
	})
	require.NoError(t, err)
	require.NotEmpty(t, tok.AccessToken)

	// Second exchange runs real Lua in miniredis -> returns "replayed" with sessionID and revokes session!
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "cli"},
		Code:            code,
		RedirectURI:     "http://127.0.0.1:50000/cb",
		CodeVerifier:    verifier,
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, "invalid_grant", protoErr.Code)
	for sid, sess := range store.sessions {
		require.Equal(t, types.OAuthSessionStatusRevoked, sess.Status)
		val, gErr := mr.Get(types.OAuthSessionActiveKeyPrefix + sid)
		require.NoError(t, gErr)
		require.Equal(t, types.OAuthSessionStatusRevoked, val)
	}
}

func TestOAuthComponent_RevalidatesClientAndRedirectURIAcrossStages(t *testing.T) {
	comp, store, userStore, _, _ := newTestOAuthEnv(t)
	ctx := context.Background()

	// 1. Percent-encoded path (/a%2fb) must NOT match /a/b, and confidential clients must NOT get dynamic loopback ports.
	require.False(t, matchesRegisteredRedirectURI("https://partner.example.com/a%2fb", []string{"https://partner.example.com/a/b"}, false))
	require.False(t, matchesRegisteredRedirectURI("http://127.0.0.1:54321/cb", []string{"http://127.0.0.1/cb"}, false))
	require.True(t, matchesRegisteredRedirectURI("http://127.0.0.1:54321/cb", []string{"http://127.0.0.1/cb"}, true))

	verifier, challenge := makePKCEPair()
	authRes, err := comp.Authorize(ctx, types.OAuthAuthorizeReq{
		ResponseType:        "code",
		ClientID:            "csghub-opencode",
		RedirectURI:         "http://127.0.0.1:54321/callback",
		CodeChallenge:       challenge,
		CodeChallengeMethod: "S256",
	})
	require.NoError(t, err)
	u, _ := url.Parse(authRes.RedirectURL)
	flowToken := u.Query().Get("flow_token")

	// 2. Disabling client blocks AuthorizeContext and AuthorizeDecision even with an unexpired flow_token.
	store.clients["csghub-opencode"].IsActive = false
	_, err = comp.AuthorizeContext(ctx, flowToken)
	require.Error(t, err)
	_, err = comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{FlowToken: flowToken, Approved: true})
	require.Error(t, err)
	store.clients["csghub-opencode"].IsActive = true

	// 3. Removing redirect_uri from client config blocks AuthorizeContext and AuthorizeDecision.
	store.clients["csghub-opencode"].RedirectURIs = []string{"http://127.0.0.1/other"}
	_, err = comp.AuthorizeContext(ctx, flowToken)
	require.Error(t, err)
	_, err = comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{FlowToken: flowToken, Approved: true})
	require.Error(t, err)

	// 4. Restore redirect_uri to issue code, then remove redirect_uri before /token exchange -> rejected!
	store.clients["csghub-opencode"].RedirectURIs = []string{"http://127.0.0.1/callback"}
	alice := &database.User{UUID: "user-uuid-1", Username: "alice", AccountStatus: types.AccountStatusActive}
	userStore.EXPECT().FindByUUID(ctx, "user-uuid-1").Return(alice, nil).Once()
	decRes, err := comp.AuthorizeDecision(ctx, "user-uuid-1", types.OAuthAuthorizeDecisionReq{FlowToken: flowToken, Approved: true})
	require.NoError(t, err)
	cbURL, _ := url.Parse(decRes.RedirectURL)

	store.clients["csghub-opencode"].RedirectURIs = []string{"http://127.0.0.1/other"}
	_, err = comp.Token(ctx, types.OAuthTokenReq{
		GrantType:       "authorization_code",
		OAuthClientAuth: types.OAuthClientAuth{ClientID: "csghub-opencode"},
		Code:            cbURL.Query().Get("code"),
		RedirectURI:     "http://127.0.0.1:54321/callback",
		CodeVerifier:    verifier,
	})
	var protoErr *OAuthProtocolError
	require.ErrorAs(t, err, &protoErr)
	require.Equal(t, "invalid_grant", protoErr.Code)
}

func TestOAuthComponent_VerifySessionRevokesStaleAccountCredentials(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	cfg.APIServer.PublicDomain = "https://hub.example.com"
	cfg.JWT.SigningKey = "test-oauth-root-secret-32-bytes!!"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	oauthStore := mockdb.NewMockOAuthStore(t)
	sess := &database.OAuthSession{
		ID:        "sid-closed-user",
		UserUUID:  "u-closed",
		Status:    types.OAuthSessionStatusActive,
		ExpiresAt: now.Add(time.Hour),
	}
	sess.CreatedAt = now.Add(-time.Minute)
	oauthStore.EXPECT().FindSessionByID(mock.Anything, "sid-closed-user").Return(sess, nil).Once()
	oauthStore.EXPECT().RevokeSession(mock.Anything, "sid-closed-user", "account_credential_revoked").Return(true, nil).Once()

	userStore := mockdb.NewMockUserStore(t)
	userStore.EXPECT().CheckTokenIdentity(mock.Anything, "u-closed", sess.CreatedAt.Unix()).Return(errorx.ErrInvalidJWT).Once()

	rc := newFakeOAuthRedis()
	comp := NewOAuthComponentWithDeps(cfg, oauthStore, userStore, rc).(*oauthComponentImpl)
	comp.now = func() time.Time { return now }

	resp, err := comp.VerifySession(ctx, "sid-closed-user")
	require.NoError(t, err)
	require.False(t, resp.Active)
	cached, gErr := rc.Get(ctx, types.OAuthSessionActiveKeyPrefix+"sid-closed-user")
	require.NoError(t, gErr)
	require.Equal(t, types.OAuthSessionStatusRevoked, cached)
}

func TestUserComponent_RevokeDeletedUserOAuthSessions(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rc, err := cache.NewCache(ctx, cache.RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)

	oauthStore := mockdb.NewMockOAuthStore(t)
	oauthStore.EXPECT().RevokeUserSessions(ctx, "u-del", "account_deleted").Return([]string{"sid-a", "sid-b"}, nil).Once()

	uc := &userComponentImpl{
		oauthStore: oauthStore,
		cache:      rc,
	}
	uc.revokeDeletedUserOAuthSessions(ctx, "u-del", "account_deleted")

	for _, sid := range []string{"sid-a", "sid-b"} {
		val, gErr := mr.Get(types.OAuthSessionActiveKeyPrefix + sid)
		require.NoError(t, gErr)
		require.Equal(t, types.OAuthSessionStatusRevoked, val)
	}
}
