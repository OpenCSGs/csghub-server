package wrapper

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckRawResult(t *testing.T) {
	body := make([]byte, 9)

	// The limit only applies when the client asked for the raw response.
	assert.Nil(t, checkRawResult(body, false, 8))

	// Exactly at the limit passes; one byte over fails.
	assert.Nil(t, checkRawResult(body[:8], true, 8))
	err := checkRawResult(body, true, 8)
	require.NotNil(t, err)
	assert.Equal(t, 8, err.Limit)
	assert.Equal(t, 9, err.Actual)
	assert.Contains(t, err.Error(), "limit=8")
	assert.Contains(t, err.Error(), "actual=9")
}
