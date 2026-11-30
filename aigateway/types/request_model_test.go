package types

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRequestModelContext(t *testing.T) {
	require.Empty(t, RequestModelFromContext(context.Background()))
	var missing context.Context
	require.Empty(t, RequestModelFromContext(missing))

	ctx := WithRequestModel(context.Background(), "auto")
	require.Equal(t, "auto", RequestModelFromContext(ctx))

	// A cancellation-free copy keeps the value, like the async post-process
	// path taken by token usage recording.
	copied, cancel := context.WithCancel(ctx)
	defer cancel()
	require.Equal(t, "auto", RequestModelFromContext(copied))
}
