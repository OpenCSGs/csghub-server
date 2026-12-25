package types

import (
	"encoding/json"
	"errors"
	"time"
)

// PersonalAccessTokenSettings describes the metadata for a new personal access token.
// Omitting expired_at or passing null creates a permanent token.
type PersonalAccessTokenSettings struct {
	Name      string     `json:"name"`
	ExpiredAt *time.Time `json:"expired_at,omitempty"`
}

// GetSensitiveFields identifies the token name for the existing text moderation policy.
func (s *PersonalAccessTokenSettings) GetSensitiveFields() []SensitiveField {
	return []SensitiveField{{Name: "name", Value: func() string { return s.Name }, Scenario: "nickname_detection"}}
}

// PersonalAccessTokenEdit updates only fields present in the request.
// An explicit null removes the expiration of a live token.
type PersonalAccessTokenEdit struct {
	Name               *string    `json:"name,omitempty"`
	ExpiredAt          *time.Time `json:"expired_at,omitempty"`
	ExpirationProvided bool       `json:"-"`
}

// UnmarshalJSON distinguishes an omitted expiry from an explicit null and
// rejects a timestamp that would be read back as Go's zero time.
func (e *PersonalAccessTokenEdit) UnmarshalJSON(data []byte) error {
	var fields struct {
		Name      json.RawMessage `json:"name"`
		ExpiredAt json.RawMessage `json:"expired_at"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var edit PersonalAccessTokenEdit
	if fields.Name != nil {
		edit.Name = new(string)
		if err := json.Unmarshal(fields.Name, edit.Name); err != nil {
			return err
		}
	}
	if fields.ExpiredAt != nil {
		edit.ExpirationProvided = true
		if err := json.Unmarshal(fields.ExpiredAt, &edit.ExpiredAt); err != nil {
			return err
		}
		if edit.ExpiredAt != nil && edit.ExpiredAt.IsZero() {
			return errors.New("expiration must be a valid timestamp")
		}
	}
	*e = edit
	return nil
}

// PersonalAccessTokenStatus requests an explicit enabled or disabled state.
type PersonalAccessTokenStatus struct {
	Active *bool `json:"is_active" binding:"required"`
}

// PersonalAccessToken is the management list projection. Token is always masked.
type PersonalAccessToken struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Token     string     `json:"token"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiredAt *time.Time `json:"expired_at"`
	IsActive  bool       `json:"is_active"`
}

// PersonalAccessTokenSecret is returned once after successful issuance or rotation.
type PersonalAccessTokenSecret struct {
	Token string `json:"token"`
}
