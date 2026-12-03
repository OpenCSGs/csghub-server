package types

const HeaderAuthorization = "Authorization"
const HeaderBearerPrefix = "Bearer "
const HeaderBasicPrefix = "Basic "
const HeaderOAuthPrefix = "OAuth "

// OAuthAuthorizationStatus identifies the persisted local state of an OAuth grant.
type OAuthAuthorizationStatus int

const (
	// OAuthAuthorizationStatusValid permits use of the grant while its credentials are usable.
	OAuthAuthorizationStatusValid OAuthAuthorizationStatus = 1 + iota
	// OAuthAuthorizationStatusInvalid requires the user to establish a new grant.
	OAuthAuthorizationStatusInvalid
	// OAuthAuthorizationStatusActivelyRevoked records an explicit local revocation.
	OAuthAuthorizationStatusActivelyRevoked
	// OAuthAuthorizationStatusPassivelyRevoked records a refresh credential rejected by the issuer.
	OAuthAuthorizationStatusPassivelyRevoked
)
