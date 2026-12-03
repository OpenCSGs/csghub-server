package types

import (
	"fmt"
	"regexp"
	"strings"
)

// agentSubstrateTemplateNameMaxLen is the k8s-short-name (DNS-1123 label)
// length limit upstream applies to ActorTemplate names.
const agentSubstrateTemplateNameMaxLen = 63

var agentSubstrateTemplateNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// AgentSubstrateTemplateName returns the name of the runner-owned Substrate
// base template for one agent runtime profile version. The API references
// templates by this name and the runner creates them under it, so both sides
// must call this function rather than formatting the name themselves.
//
// prefix is the runner's Substrate ActorNamePrefix (config
// Substrate.ActorNamePrefix, "s-" by default). It is passed in rather than
// applied by the caller so the length and character checks cover the full
// name that lands in the shared atespace.
//
// The name is prefix + agentType + "-" + version, lowercased, with "." turned
// into "-" (versions such as v0.11.0-beta.12 contain dots, which template
// names forbid). The result must be a valid k8s-short-name of at most 63
// characters; anything else is an error, never a silently truncated name.
//
// Example: ("s-", "csgclaw", "v0.11.0-beta.12") -> "s-csgclaw-v0-11-0-beta-12".
// agentSubstrateCloneTemplateSuffix is the longer of the two suffixes the
// runner gives an actor's clone templates ("-tmpl" and "-tmpl-b"; see
// runner/component cloneTemplateNames).
const agentSubstrateCloneTemplateSuffix = "-tmpl-b"

// AgentSubstrateMaxSandboxNameLength is the longest sandbox name whose actor
// (prefix + name) and clone templates (prefix + name + "-tmpl" or "-tmpl-b")
// fit the 63-character limit on Substrate names.
func AgentSubstrateMaxSandboxNameLength(prefix string) int {
	return agentSubstrateTemplateNameMaxLen - len(prefix) - len(agentSubstrateCloneTemplateSuffix)
}

func AgentSubstrateTemplateName(prefix, agentType, version string) (string, error) {
	agentType = strings.TrimSpace(agentType)
	version = strings.TrimSpace(version)
	if agentType == "" || version == "" {
		return "", fmt.Errorf("agent substrate template name: agent type and version are required")
	}
	name := strings.ToLower(prefix + agentType + "-" + version)
	name = strings.ReplaceAll(name, ".", "-")
	if len(name) > agentSubstrateTemplateNameMaxLen {
		return "", fmt.Errorf("agent substrate template name %q is longer than %d characters", name, agentSubstrateTemplateNameMaxLen)
	}
	if !agentSubstrateTemplateNamePattern.MatchString(name) {
		return "", fmt.Errorf("agent substrate template name %q is not a valid k8s-short-name", name)
	}
	return name, nil
}
