package trigger

import (
	"bytes"
	"log/slog"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	commonlog "opencsg.com/csghub-server/common/log"
)

func TestSetDefaultRedactingJSONLogger(t *testing.T) {
	origLogger := slog.Default()
	t.Cleanup(func() { slog.SetDefault(origLogger) })

	origStdout := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	t.Cleanup(func() {
		os.Stdout = origStdout
		_ = r.Close()
		_ = w.Close()
	})

	setDefaultRedactingJSONLogger()

	_, isRedacting := slog.Default().Handler().(*commonlog.RedactingHandler)
	require.True(t, isRedacting, "trigger default logger must be wrapped with commonlog.RedactingHandler")

	slog.Info("trigger secret check",
		slog.String("access_token", "raw-token-secret"),
		slog.Any("env", corev1.EnvVar{Name: "S3_ACCESS_SECRET", Value: "raw-s3-secret"}),
	)
	require.NoError(t, w.Close())

	var buf bytes.Buffer
	_, err = buf.ReadFrom(r)
	require.NoError(t, err)
	output := buf.String()
	require.NotContains(t, output, "raw-token-secret")
	require.NotContains(t, output, "raw-s3-secret")
	require.Contains(t, output, "[REDACTED]")
}
