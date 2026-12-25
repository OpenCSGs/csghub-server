// Package agentruntime reads the agent runtime profiles in
// configs/agent_runtime, which are built into the binary. The API stores them
// as agent configs and builds Sandbox V2 requests from them; the runner builds
// Agent Substrate base templates from the same copy.
package agentruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"opencsg.com/csghub-server/common/types"
	agentruntimeconfig "opencsg.com/csghub-server/configs/agent_runtime"
)

type Profile struct {
	AgentType string `json:"agent_type"`
	Version   string `json:"version"`
	Image     string `json:"image"`
	// ImageDigest pins Image's repository for Agent Substrate, whose
	// templates take only digest references ("sha256:..."). Sandbox V2 keeps
	// using Image.
	ImageDigest    string                      `json:"image_digest,omitempty"`
	Port           int                         `json:"port"`
	Command        []string                    `json:"command"`
	ReadinessProbe types.SandboxReadinessProbe `json:"readiness_probe"`
	DefaultEnv     map[string]string           `json:"default_env"`
	CustomUI       *CustomUI                   `json:"custom_ui,omitempty"`
	ContentSHA     string                      `json:"content_sha"`
}

// CustomUI pins the custom UI framework bundle used to scaffold agent UI
// spaces. URL must point to a tar.gz archive whose content hashes to SHA256.
type CustomUI struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	SDK    string `json:"sdk"`
}

// Embedded parses every profile built into the binary.
func Embedded() ([]*Profile, error) {
	return ParseFS(agentruntimeconfig.Profiles)
}

// EmbeddedProfile parses one profile built into the binary, by file name
// ("csgclaw.json").
func EmbeddedProfile(name string) (*Profile, error) {
	raw, err := fs.ReadFile(agentruntimeconfig.Profiles, name)
	if err != nil {
		return nil, fmt.Errorf("read %s runtime profile: %w", name, err)
	}
	return Parse(name, raw)
}

// ParseFS parses every *.json profile at the root of fsys.
func ParseFS(fsys fs.FS) ([]*Profile, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read agent runtime profiles: %w", err)
	}
	var profiles []*Profile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read %s runtime profile: %w", entry.Name(), err)
		}
		profile, err := Parse(entry.Name(), raw)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, profile)
	}
	return profiles, nil
}

// ParseFile reads and parses one profile file.
func ParseFile(path string) (*Profile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s runtime profile: %w", filepath.Base(path), err)
	}
	return Parse(filepath.Base(path), raw)
}

// Parse validates one profile. The agent type is the file name without
// ".json", and ContentSHA is the SHA-256 of raw.
func Parse(fileName string, raw []byte) (*Profile, error) {
	var profile Profile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return nil, fmt.Errorf("parse %s runtime profile: %w", fileName, err)
	}
	if err := Validate(&profile, strings.TrimSuffix(fileName, ".json")); err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	profile.ContentSHA = hex.EncodeToString(hash[:])
	return &profile, nil
}

func Validate(profile *Profile, expectedAgentType string) error {
	if profile == nil {
		return fmt.Errorf("invalid %s runtime profile", expectedAgentType)
	}
	if profile.AgentType != expectedAgentType || strings.TrimSpace(profile.Image) == "" || strings.TrimSpace(profile.Version) == "" || profile.Port <= 0 {
		return fmt.Errorf("invalid %s runtime profile", expectedAgentType)
	}
	for _, arg := range profile.Command {
		if strings.TrimSpace(arg) == "" {
			return fmt.Errorf("%s runtime profile command cannot contain empty arguments", expectedAgentType)
		}
	}
	if profile.ReadinessProbe.Protocol != "" || profile.ReadinessProbe.Path != "" {
		if profile.ReadinessProbe.Protocol != "http" {
			return fmt.Errorf("csgclaw runtime profile readiness_probe.protocol must be http")
		}
		if !strings.HasPrefix(profile.ReadinessProbe.Path, "/") {
			return fmt.Errorf("csgclaw runtime profile readiness_probe.path must start with /")
		}
	}
	if profile.ImageDigest != "" && !validDigest(profile.ImageDigest) {
		return fmt.Errorf("%s runtime profile image_digest must be sha256:<64 hex chars>", expectedAgentType)
	}
	return validateCustomUI(profile.CustomUI)
}

func validDigest(digest string) bool {
	hexPart, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexPart) != 64 {
		return false
	}
	_, err := hex.DecodeString(hexPart)
	return err == nil
}

var customUISDKs = map[string]bool{
	types.GRADIO.Name:    true,
	types.STREAMLIT.Name: true,
}

func validateCustomUI(customUI *CustomUI) error {
	if customUI == nil {
		return nil
	}
	if !strings.HasPrefix(customUI.URL, "https://") && !strings.HasPrefix(customUI.URL, "http://") {
		return fmt.Errorf("csgclaw custom_ui.url must be an http or https URL")
	}
	if len(customUI.SHA256) != 64 {
		return fmt.Errorf("csgclaw custom_ui.sha256 must be a 64-char hex digest")
	}
	if _, err := hex.DecodeString(customUI.SHA256); err != nil {
		return fmt.Errorf("csgclaw custom_ui.sha256 must be a 64-char hex digest")
	}
	if !customUISDKs[customUI.SDK] {
		return fmt.Errorf("csgclaw custom_ui.sdk must be one of gradio, streamlit")
	}
	return nil
}
