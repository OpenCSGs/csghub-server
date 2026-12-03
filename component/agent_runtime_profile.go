package component

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/agentruntime"
	"opencsg.com/csghub-server/common/types"
)

const (
	csgclawRuntimeProfileName          = "sandbox_runtime.csgclaw"
	csgclawWorkspaceRuntimeProfileName = "sandbox_runtime.csgclaw-workspace"
	sandboxRuntimeProfileNamePrefix    = "sandbox_runtime."
)

type CSGClawRuntimeProfile = agentruntime.Profile

type CSGClawCustomUI = agentruntime.CustomUI

type SandboxRuntimeReadinessProbe = types.SandboxReadinessProbe

func sandboxRuntimeProfileName(agentType string) string {
	return sandboxRuntimeProfileNamePrefix + agentType
}

func initAgentRuntimeProfiles(ctx context.Context) error {
	return syncAgentRuntimeProfiles(ctx, database.NewAgentConfigStore())
}

// syncAgentRuntimeProfiles stores the profiles built into the binary as
// agent configs, so requests read the same copy the runner builds base
// templates from.
func syncAgentRuntimeProfiles(ctx context.Context, store database.AgentConfigStore) error {
	profiles, err := agentruntime.Embedded()
	if err != nil {
		return err
	}
	for _, profile := range profiles {
		if err := syncAgentRuntimeProfile(ctx, store, profile); err != nil {
			return err
		}
	}
	return nil
}

func syncAgentRuntimeProfile(ctx context.Context, store database.AgentConfigStore, profile *CSGClawRuntimeProfile) error {
	configName := sandboxRuntimeProfileName(profile.AgentType)
	config := map[string]any{}
	encoded, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(encoded, &config); err != nil {
		return err
	}
	existing, err := store.GetByName(ctx, configName)
	if err != nil {
		return fmt.Errorf("get %s runtime profile: %w", profile.AgentType, err)
	}
	if existing == nil {
		return store.Create(ctx, &database.AgentConfig{Name: configName, Config: config})
	}
	if existing.Config["content_sha"] == profile.ContentSHA {
		return nil
	}
	existing.Config = config
	return store.Update(ctx, existing)
}

func GetCSGClawRuntimeProfile(ctx context.Context, store database.AgentConfigStore) (*CSGClawRuntimeProfile, error) {
	return GetSandboxRuntimeProfile(ctx, store, csgclawRuntimeProfileName)
}

func GetSandboxRuntimeProfile(ctx context.Context, store database.AgentConfigStore, name string) (*CSGClawRuntimeProfile, error) {
	config, err := store.GetByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if config == nil {
		return nil, fmt.Errorf("%s runtime profile is not initialized", name)
	}
	raw, err := json.Marshal(config.Config)
	if err != nil {
		return nil, err
	}
	var profile CSGClawRuntimeProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return nil, fmt.Errorf("parse stored %s runtime profile: %w", name, err)
	}
	expectedType := strings.TrimPrefix(name, sandboxRuntimeProfileNamePrefix)
	if err := validateSandboxRuntimeProfile(&profile, expectedType); err != nil {
		return nil, err
	}
	return &profile, nil
}

func validateSandboxRuntimeProfile(profile *CSGClawRuntimeProfile, expectedAgentType string) error {
	return agentruntime.Validate(profile, expectedAgentType)
}
