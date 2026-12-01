package database_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
)

func TestAIGatewayReasoningProfileStoreRejectsUninitializedDB(t *testing.T) {
	store := database.NewAIGatewayReasoningProfileStoreWithDB(nil)
	_, err := store.List(context.Background())
	require.ErrorContains(t, err, "not initialized")
}
