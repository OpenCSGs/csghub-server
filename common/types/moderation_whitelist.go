package types

import "time"

// ModerationWhitelistInput identifies an exact, case-insensitive exemption.
type ModerationWhitelistInput struct {
	RuleType string `json:"rule_type"`
	Pattern  string `json:"pattern"`
}

type ModerationWhitelistRule struct {
	ID        int64     `json:"id"`
	RuleType  string    `json:"rule_type"`
	Pattern   string    `json:"pattern"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
