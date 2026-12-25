package types

import (
	"encoding/json"
	"errors"
	"time"
)

// A JSON null requests a permanent credential. Reject literal zero dates
// so a malformed timestamp never silently selects an unlimited lifetime.
func decodeExpiringToken(data []byte, request any) (clear bool, err error) {
	var supplied struct {
		Expires json.RawMessage `json:"expired_at"`
	}
	if err := json.Unmarshal(data, &supplied); err != nil {
		return false, err
	}
	clear = string(supplied.Expires) == "null"
	if supplied.Expires != nil && !clear {
		var expiry time.Time
		if err := json.Unmarshal(supplied.Expires, &expiry); err != nil || expiry.IsZero() {
			return false, errors.New("expiration must be a valid timestamp")
		}
	}
	return clear, json.Unmarshal(data, request)
}

func (r *PersonalAccessTokenSettings) UnmarshalJSON(data []byte) error {
	type fields PersonalAccessTokenSettings
	_, err := decodeExpiringToken(data, (*fields)(r))
	return err
}

func (r *CreateUserTokenRequest) UnmarshalJSON(data []byte) error {
	type fields CreateUserTokenRequest
	_, err := decodeExpiringToken(data, (*fields)(r))
	return err
}

func (r *CreateAPIKeyRequest) UnmarshalJSON(data []byte) error {
	type fields CreateAPIKeyRequest
	_, err := decodeExpiringToken(data, (*fields)(r))
	return err
}

func (r *UpdateAPIKeyRequest) UnmarshalJSON(data []byte) error {
	type fields UpdateAPIKeyRequest
	clear, err := decodeExpiringToken(data, (*fields)(r))
	r.ClearExpiration = clear
	return err
}

// PersonalTokenRotation replaces a secret under lock, preserving a live
// deadline unless a new date or explicit permanent expiry is requested.
type PersonalTokenRotation struct {
	Value           string
	RequestedExpiry time.Time
	ClearExpiration bool
}
