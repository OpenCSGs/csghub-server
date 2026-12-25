package cache

import (
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/require"
)

func TestNewCache_PingFailureReturnsNilClient(t *testing.T) {
	mr := miniredis.RunT(t)
	mr.SetError("ERR redis unavailable")

	rc, err := NewCache(t.Context(), RedisConfig{Addr: mr.Addr()})
	require.ErrorContains(t, err, "pinging Redis")
	require.Nil(t, rc)

	mr.SetError("")
	rc, err = NewCache(t.Context(), RedisConfig{Addr: mr.Addr()})
	require.NoError(t, err)
	require.NotNil(t, rc)
	require.NoError(t, rc.Set(t.Context(), "k", "v"))
	val, err := rc.Get(t.Context(), "k")
	require.NoError(t, err)
	require.Equal(t, "v", val)
}

func TestNewAutoReconnectCache_RecoversAfterStartupPingFailure(t *testing.T) {
	mr := miniredis.RunT(t)
	mr.SetError("ERR transient startup outage")

	rc, err := NewAutoReconnectCache(t.Context(), RedisConfig{Addr: mr.Addr()})
	require.ErrorContains(t, err, "pinging Redis")
	require.NotNil(t, rc)

	require.Error(t, rc.Set(t.Context(), "k", "v"))

	mr.SetError("")
	require.NoError(t, rc.Set(t.Context(), "k", "v"))
	val, err := rc.Get(t.Context(), "k")
	require.NoError(t, err)
	require.Equal(t, "v", val)
}
