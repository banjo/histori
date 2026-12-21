package protocol

import "time"

// Wire types of the CLI sign-in (device code, RFC 8628 style), ported
// from Nota: `histori login` asks for a device code (POST /v1/auth/device),
// shows the user code and link, and polls POST /v1/auth/token until the
// user approved it in a browser signed in with a passkey.

// GrantDeviceCode is the grant type of POST /v1/auth/token.
const GrantDeviceCode = "urn:ietf:params:oauth:grant-type:device_code"

// Error codes of POST /v1/auth/token, as in OAuth.
const (
	CodeAuthorizationPending = "authorization_pending"
	CodeSlowDown             = "slow_down"
	CodeExpiredToken         = "expired_token"
	CodeAccessDenied         = "access_denied"
	CodeInvalidGrant         = "invalid_grant"
)

// DeviceAuthRequest is the body of POST /v1/auth/device.
type DeviceAuthRequest struct {
	Device string `json:"device"`
}

// DeviceAuthorization is the response of POST /v1/auth/device.
type DeviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// TokenRequest is the body of POST /v1/auth/token.
type TokenRequest struct {
	GrantType  string `json:"grant_type"`
	DeviceCode string `json:"device_code,omitempty"`
}

// TokenResponse is a newly issued device token.
type TokenResponse struct {
	Token     string `json:"token"`
	TokenType string `json:"token_type"`
	TokenID   int64  `json:"token_id"`
	Device    string `json:"device"`
	Email     string `json:"email"`
}

// Device is one device token of the signed-in user.
type Device struct {
	ID          int64      `json:"id"`
	Device      string     `json:"device"`
	Description string     `json:"description"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	Current     bool       `json:"current"`
}

// DeviceUpdate is the body of PATCH /v1/devices/{id} and
// PATCH /v1/devices/current. An empty description clears it.
type DeviceUpdate struct {
	Description string `json:"description"`
}

// DeviceList is the body of GET /v1/devices.
type DeviceList struct {
	Devices []Device `json:"devices"`
}
