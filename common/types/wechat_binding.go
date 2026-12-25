package types

// WechatBindingRequest never accepts an account selector from the browser.
type WechatBindingRequest struct {
	Action           string `json:"action"`
	AttemptID        string `json:"attempt_id,omitempty"`
	Purpose          string `json:"purpose,omitempty"`
	Method           string `json:"method,omitempty"`
	VerificationCode string `json:"verification_code,omitempty"`
}

type WechatBindingResult struct {
	Enabled          bool   `json:"enabled"`
	Bound            bool   `json:"bound"`
	CanUnlink        bool   `json:"can_unlink"`
	HasPhone         bool   `json:"has_phone"`
	MaskedPhone      string `json:"masked_phone"`
	AttemptID        string `json:"attempt_id,omitempty"`
	AuthorizationURL string `json:"authorization_url,omitempty"`
	QRURL            string `json:"qr_url,omitempty"`
	ExpiresAt        int64  `json:"expires_at,omitempty"`
	Status           string `json:"status,omitempty"`
}

type WechatBindingError struct {
	Code  string
	Cause error `json:"-"`
}

func (e *WechatBindingError) Error() string { return e.Code }
func (e *WechatBindingError) Unwrap() error { return e.Cause }
