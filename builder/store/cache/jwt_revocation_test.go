package cache

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/errorx"
)

func TestJWTRevocationCompatibilityAndTTL(t *testing.T) {
	ctx := t.Context()
	mr := miniredis.RunT(t)
	rc, err := NewCache(ctx, RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)
	const token = "issued-sample"
	require.NoError(t, rc.SAdd(ctx, "jwt_blacklist", token))
	require.ErrorIs(t, CheckJWTRevocation(ctx, rc, token), errorx.ErrInvalidJWT)
	require.NoError(t, rc.SRem(ctx, "jwt_blacklist", token))
	require.NoError(t, CheckJWTRevocation(ctx, rc, token))
	require.NoError(t, ConsumeJWT(ctx, rc, token, time.Minute))
	require.ErrorIs(t, ConsumeJWT(ctx, rc, token, time.Minute), errorx.ErrInvalidJWT)
	digest := JWTDigest(token)
	require.Equal(t, []string{jwtRevocationPrefix + digest}, mr.Keys())
	mr.FastForward(time.Minute)
	require.ErrorIs(t, CheckJWTSession(ctx, rc, digest), errorx.ErrInvalidJWT)
	require.ErrorIs(t, CheckJWTRevocation(ctx, rc, token), errorx.ErrInvalidJWT)
	mr.FastForward(time.Second)
	require.Empty(t, mr.Keys())
}

func TestJWTRevocationUnavailable(t *testing.T) {
	ctx := t.Context()
	mr := miniredis.RunT(t)
	rc, err := NewCache(ctx, RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)
	const token = "issued-sample"
	mr.SetError("dependency details")
	require.Equal(t, ErrJWTRevocationUnavailable, CheckJWTSession(ctx, rc, JWTDigest(token)))
	for _, client := range []RedisClient{rc, nil} {
		require.Equal(t, ErrJWTRevocationUnavailable, CheckJWTRevocation(ctx, client, token))
		require.Equal(t, ErrJWTRevocationUnavailable, ConsumeJWT(ctx, client, token, time.Minute))
	}
}
