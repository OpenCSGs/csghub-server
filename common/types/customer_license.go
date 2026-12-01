package types

import (
	"strings"
	"time"
)

type LicenseProduct string

const (
	LicenseProductCSGHub  LicenseProduct = "CSGHub"
	LicenseProductCSGLite LicenseProduct = "CSGLite"
)

func ParseLicenseProduct(skuType string) (LicenseProduct, bool) {
	for _, product := range []LicenseProduct{LicenseProductCSGLite} {
		if skuType == strings.ToLower(string(product)) {
			return product, true
		}
	}
	return "", false
}

type CustomerLicenseDownloadReq struct {
	UserUUID string
	Product  LicenseProduct
}

// Customer license states returned by the CSGLite status API.
const (
	CustomerLicenseStateNone       = "none"
	CustomerLicenseStateNotStarted = "not_started"
	CustomerLicenseStateActive     = "active"
	CustomerLicenseStateGrace      = "grace"
	CustomerLicenseStateExpired    = "expired"
)

// Customer license activation modes.
const (
	CustomerLicenseActivationModeClaim  = "claim"
	CustomerLicenseActivationModeReport = "report"
)

// CSGLiteMaxDevices is the number of devices one CSGLite license may activate.
// The limit is counted per license key and never released.
const CSGLiteMaxDevices = 5

// CustomerLicenseInfo is the license record needed to evaluate CSGLite status
// and device activations.
type CustomerLicenseInfo struct {
	ID         int64
	Key        string
	UserUUID   string
	Product    string
	Edition    string
	StartTime  time.Time
	ExpireTime time.Time
	Issuer     string
}

type CustomerLicenseStatusReq struct {
	UserUUID string
	Product  LicenseProduct
}

type CustomerLicenseStatusResp struct {
	// HasLicense is true only while the license is usable (active, not started
	// or in the grace period). It is false for an expired license even though
	// State, LicenseKey and ExpireTime still describe the row.
	HasLicense         bool       `json:"has_license"`
	State              string     `json:"state"`
	LicenseKey         string     `json:"license_key"`
	Product            string     `json:"product"`
	Edition            string     `json:"edition"`
	StartTime          *time.Time `json:"start_time,omitempty"`
	ExpireTime         *time.Time `json:"expire_time,omitempty"`
	GraceUntil         string     `json:"grace_until"`
	NotStarted         bool       `json:"not_started"`
	SubscriptionStatus string     `json:"subscription_status"`
	Used               int        `json:"used"`
	Limit              int        `json:"limit"`
}

type CustomerLicenseActivationReq struct {
	License       string `json:"license"`
	DeviceID      string `json:"device_id"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch"`
	ClientVersion string `json:"client_version"`
	Mode          string `json:"mode"`
}

type CustomerLicenseActivationResp struct {
	Recorded  bool `json:"recorded"`
	Used      int  `json:"used"`
	Limit     int  `json:"limit"`
	OverLimit bool `json:"over_limit"`
}

type LicenseDownloadResp struct {
	Data    LicenseDownloadData `json:"data"`
	License string              `json:"license"`
}

type LicenseDownloadData struct {
	ID       int64  `json:"id"`
	Key      string `json:"key"`
	UserUUID string `json:"user_uuid"`
	DataBody
}
