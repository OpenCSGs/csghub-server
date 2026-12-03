package types

import (
	"encoding/json"
	"fmt"
	"slices"
)

// ReasoningEffortOrder orders gateway effort levels, independently of token budgets.
func ReasoningEffortOrder(level string) int {
	switch level {
	case "minimal":
		return 5
	case "low":
		return 10
	case "medium":
		return 20
	case "high":
		return 30
	case "xhigh":
		return 40
	case "max":
		return 50
	}
	return 0
}

// UnmarshalJSON retains structurally invalid stored configuration so unrelated
// model reads and updates do not fail or overwrite an operator's original data.
// API writes still reject it via Validate before persistence.
func (c *UpstreamReasoningConfig) UnmarshalJSON(data []byte) error {
	type wireConfig UpstreamReasoningConfig
	var value wireConfig
	if err := json.Unmarshal(data, &value); err != nil {
		*c = UpstreamReasoningConfig{invalidRaw: append(json.RawMessage(nil), data...), invalidReason: err.Error()}
		return nil
	}
	*c = UpstreamReasoningConfig(value)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	delete(fields, "levels")
	delete(fields, "disable")
	delete(fields, "requests")
	if len(fields) > 0 {
		c.extraFields = fields
	}
	return nil
}

// MarshalJSON preserves an invalid stored value across unrelated updates.
func (c UpstreamReasoningConfig) MarshalJSON() ([]byte, error) {
	if len(c.invalidRaw) > 0 {
		return c.invalidRaw, nil
	}
	type wireConfig UpstreamReasoningConfig
	base, err := json.Marshal(wireConfig(c))
	if err != nil || len(c.extraFields) == 0 {
		return base, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(base, &fields); err != nil {
		return nil, err
	}
	for key, value := range c.extraFields {
		if _, exists := fields[key]; !exists {
			fields[key] = value
		}
	}
	return json.Marshal(fields)
}

// Validate checks an operator-supplied upstream reasoning capability. An empty
// configuration is allowed and makes the upstream ineligible for explicit thinking.
func (c *UpstreamReasoningConfig) Validate() error {
	if c == nil {
		return nil
	}
	if c.invalidReason != "" {
		return fmt.Errorf("invalid reasoning configuration: %s", c.invalidReason)
	}
	previous := 0
	for _, level := range c.Levels {
		n := ReasoningEffortOrder(level)
		if n <= previous {
			return fmt.Errorf("reasoning levels must be known, unique, and ordered")
		}
		previous = n
	}
	for protocol, levels := range c.Requests {
		switch protocol {
		case "chat", "responses", "messages", "gemini":
		default:
			return fmt.Errorf("unknown reasoning protocol %q", protocol)
		}
		for level, fields := range levels {
			if level != "enabled" && level != "disabled" && !slices.Contains(c.Levels, level) {
				return fmt.Errorf("reasoning mapping %s/%s requires %q in levels", protocol, level, level)
			}
			if fields == nil {
				return fmt.Errorf("reasoning mapping %s/%s must be an object", protocol, level)
			}
		}
	}
	return nil
}

// ValidateForGatewayWrite also checks that the management API can activate the
// supplied protocols. Historical templates may retain Gemini mappings for reference.
func (c *UpstreamReasoningConfig) ValidateForGatewayWrite() error {
	if err := c.Validate(); err != nil {
		return err
	}
	if c != nil {
		if _, ok := c.Requests["gemini"]; ok {
			return fmt.Errorf("Gemini reasoning mappings require a native Gemini transport, which the gateway does not currently support")
		}
	}
	return nil
}
