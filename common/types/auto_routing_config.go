package types

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
)

const AutoRoutingMetadataKey = "auto_routing"
const AutoRoutingModelName = "auto"

type AutoRoutingWeights struct {
	Quality float64 `json:"quality"`
	Money   float64 `json:"money"`
	TTFT    float64 `json:"ttft"`
	TPOT    float64 `json:"tpot"`
}
type AutoRoutingTranslation struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type AutoRoutingProfile struct {
	Translations map[string]AutoRoutingTranslation `json:"translations,omitempty"`
	ID           string                            `json:"id"`
	Name         string                            `json:"name"`
	Weights      AutoRoutingWeights                `json:"weights"`
}
type AutoRoutingConfig struct {
	DefaultProfile string               `json:"default_profile"`
	Profiles       []AutoRoutingProfile `json:"profiles"`
}

// IsAutoRoutingConfig identifies reserved configuration rows even when invalid.
func IsAutoRoutingConfig(metadata map[string]any) bool {
	_, ok := metadata[AutoRoutingMetadataKey]
	return ok
}
func (c *AutoRoutingConfig) Profile(id string) (AutoRoutingProfile, bool) {
	if c != nil {
		for _, p := range c.Profiles {
			if p.ID == id {
				return p, true
			}
		}
	}
	return AutoRoutingProfile{}, false
}
func DefaultAutoRoutingConfig() *AutoRoutingConfig {
	return &AutoRoutingConfig{DefaultProfile: "balanced", Profiles: []AutoRoutingProfile{
		{ID: "economy", Name: "Economy", Weights: AutoRoutingWeights{Quality: 3, Money: 5, TTFT: 1, TPOT: 1}},
		{ID: "balanced", Name: "Balanced", Weights: AutoRoutingWeights{Quality: 6, Money: 2, TTFT: 1, TPOT: 1}},
		{ID: "quality", Name: "Quality", Weights: AutoRoutingWeights{Quality: 9, Money: 1, TTFT: 0, TPOT: 0}},
	}}
}

// ParseAutoRoutingConfig validates the shared metadata schema without edition-specific imports.
func ParseAutoRoutingConfig(metadata map[string]any) (*AutoRoutingConfig, error) {
	value, ok := metadata[AutoRoutingMetadataKey]
	if !ok {
		return nil, nil
	}
	fail := func() (*AutoRoutingConfig, error) { return nil, fmt.Errorf("invalid auto_routing configuration") }
	raw, err := json.Marshal(value)
	if err != nil {
		return fail()
	}
	var shape struct {
		DefaultProfile string `json:"default_profile"`
		Profiles       []struct {
			ID           string                     `json:"id"`
			Name         string                     `json:"name"`
			Weights      map[string]json.RawMessage `json:"weights"`
			Translations json.RawMessage            `json:"translations,omitempty"`
		} `json:"profiles"`
	}
	if err = json.Unmarshal(raw, &shape); err != nil || shape.DefaultProfile != "balanced" || len(shape.Profiles) == 0 {
		return fail()
	}
	result := &AutoRoutingConfig{DefaultProfile: shape.DefaultProfile}
	seen := map[string]bool{}
	for _, p := range shape.Profiles {
		if !ValidAutoRoutingProfileID(p.ID) || seen[p.ID] || strings.TrimSpace(p.Name) == "" || len(p.Name) > 128 || len(p.Weights) != 4 {
			return fail()
		}
		seen[p.ID] = true
		vals := make([]float64, 4)
		sum := float64(0)
		for i, key := range []string{"quality", "money", "ttft", "tpot"} {
			v, exists := p.Weights[key]
			if !exists || string(v) == "null" {
				return fail()
			}
			if err = json.Unmarshal(v, &vals[i]); err != nil || math.IsNaN(vals[i]) || math.IsInf(vals[i], 0) || vals[i] < 0 || vals[i] > 1e100 {
				return fail()
			}
			sum += vals[i]
		}
		if sum == 0 {
			return fail()
		}
		result.Profiles = append(result.Profiles, AutoRoutingProfile{ID: p.ID, Name: p.Name, Translations: parseAutoRoutingTranslations(p.Translations), Weights: AutoRoutingWeights{Quality: vals[0], Money: vals[1], TTFT: vals[2], TPOT: vals[3]}})
	}
	if !seen["balanced"] {
		return fail()
	}
	return result, nil
}

// PublicAutoRoutingConfig exposes selectable profiles without server-side weights.
type PublicAutoRoutingConfig struct {
	DefaultProfile string                     `json:"default_profile"`
	Profiles       []PublicAutoRoutingProfile `json:"profiles"`
}
type PublicAutoRoutingProfile struct {
	Translations map[string]AutoRoutingTranslation `json:"translations,omitempty"`
	ID           string                            `json:"id"`
	Name         string                            `json:"name"`
}

var autoProfileIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ValidAutoRoutingProfileID keeps IDs safe for a single HTTP header value.
func ValidAutoRoutingProfileID(id string) bool { return autoProfileIDPattern.MatchString(id) }

// IsAutoRoutingModelID recognizes only the base virtual model.
func IsAutoRoutingModelID(base, id string) bool {
	return base != "" && id == base
}

// Display extensions must never invalidate otherwise valid routing weights.
// Decode locales independently so malformed legacy values do not hide valid ones.
func parseAutoRoutingTranslations(raw json.RawMessage) map[string]AutoRoutingTranslation {
	var locales map[string]json.RawMessage
	if json.Unmarshal(raw, &locales) != nil {
		return nil
	}
	var result map[string]AutoRoutingTranslation
	for locale, value := range locales {
		var translation *AutoRoutingTranslation
		if json.Unmarshal(value, &translation) != nil || translation == nil {
			continue
		}
		if result == nil {
			result = make(map[string]AutoRoutingTranslation)
		}
		result[locale] = *translation
	}
	return result
}
