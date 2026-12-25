package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTokenExpirationJSON(t *testing.T) {
	for _, request := range []any{
		&PersonalAccessTokenSettings{}, &PersonalAccessTokenEdit{},
		&CreateUserTokenRequest{}, &CreateAPIKeyRequest{}, &UpdateAPIKeyRequest{},
	} {
		require.NoError(t, json.Unmarshal([]byte(`{}`), request))
		require.NoError(t, json.Unmarshal([]byte(`{"expired_at":null}`), request))
		for _, invalid := range []string{`""`, `"invalid"`, `"0001-01-01T00:00:00Z"`} {
			require.Error(t, json.Unmarshal([]byte(`{"expired_at":`+invalid+"}"), request), "%T accepts %s", request, invalid)
		}
		require.NoError(t, json.Unmarshal([]byte(`{"expired_at":"2030-01-01T00:00:00Z"}`), request))
	}
}

func TestTokenExpirationEmptyEdit(t *testing.T) {
	var edit UpdateAPIKeyRequest
	require.NoError(t, json.Unmarshal([]byte(`{"expired_at":null}`), &edit))
	require.True(t, edit.ClearExpiration)
	require.Nil(t, edit.ExpiredAt)
	require.NoError(t, json.Unmarshal([]byte(`{"name":"rename"}`), &edit))
	require.False(t, edit.ClearExpiration)
}
