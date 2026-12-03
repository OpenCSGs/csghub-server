package agentruntime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// The profiles are built into the binary, so they load from any working
// directory.
func TestEmbeddedReadsTheShippedProfiles(t *testing.T) {
	t.Chdir(t.TempDir())
	profiles, err := Embedded()
	require.NoError(t, err)
	require.Len(t, profiles, 2)

	byType := map[string]*Profile{}
	for _, profile := range profiles {
		byType[profile.AgentType] = profile
	}
	for _, agentType := range []string{"csgclaw", "csgclaw-workspace"} {
		profile := byType[agentType]
		require.NotNil(t, profile, agentType)
		require.True(t, validDigest(profile.ImageDigest), "%s image_digest %q", agentType, profile.ImageDigest)
		require.Equal(t, 8888, profile.ReadinessProbe.Port, agentType)
		require.Len(t, profile.ContentSHA, 64, agentType)
	}
}

func TestValidateImageDigest(t *testing.T) {
	valid := func() *Profile {
		return &Profile{AgentType: "csgclaw", Version: "v1", Image: "opencsghq/app:1", Port: 18080}
	}
	require.NoError(t, Validate(valid(), "csgclaw"), "no digest")

	profile := valid()
	profile.ImageDigest = "sha256:e763ccae6f421ae93cf1db096b9381fa58fe05fde0aa125cd33dc2955d6102f2"
	require.NoError(t, Validate(profile, "csgclaw"))

	for _, digest := range []string{"e763ccae6f421ae93cf1db096b9381fa58fe05fde0aa125cd33dc2955d6102f2", "sha256:abc", "sha256:" + string(make([]byte, 64))} {
		profile := valid()
		profile.ImageDigest = digest
		require.ErrorContains(t, Validate(profile, "csgclaw"), "image_digest", digest)
	}
}

func TestEmbeddedProfile(t *testing.T) {
	t.Chdir(t.TempDir())
	profile, err := EmbeddedProfile("csgclaw.json")
	require.NoError(t, err)
	require.Equal(t, "csgclaw", profile.AgentType)
	_, err = EmbeddedProfile("missing.json")
	require.ErrorContains(t, err, "missing.json")
}

func TestParseFileUsesTheFileNameAsAgentType(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "csgclaw.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"agent_type":"other","version":"v1","image":"a/b:1","port":1}`), 0o600))
	_, err := ParseFile(path)
	require.ErrorContains(t, err, "invalid csgclaw runtime profile")
}
