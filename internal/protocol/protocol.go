// Package protocol defines the histori sync protocol shared by the server
// (internal/server) and the client (internal/syncclient): routes, headers,
// wire types and error codes. docs/sync-protocol.md is the prose version.
//
// Every /v1 request carries the Histori-Protocol header with the client's
// major version; a server that does not speak it answers 426. The server
// stores only sealed records: it sees sizes, timing, host IDs, opaque
// group IDs and a GC hint (append/replace/forget), never plaintext.
package protocol

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/banjo/histori/internal/brand"
)

// Version is the protocol major version this build speaks.
const Version = 1

// HeaderProtocol carries the protocol major version.
const HeaderProtocol = brand.ProtocolHeader

// QueryProtocol may carry the version instead of the header (EventSource).
const QueryProtocol = "protocol"

// ParseVersion reads "1" or "1.x" and returns the major version.
func ParseVersion(v string) (int, error) {
	major, _, _ := strings.Cut(strings.TrimSpace(v), ".")
	return strconv.Atoi(major)
}

// Limits.
const (
	MaxPushRecords = 500
	MaxPushBytes   = 8 << 20
	DefaultPull    = 500
	MaxPull        = 5000
	PairingTTL     = 10 * time.Minute
	PairingClaims  = 5
)

// Error is every non-2xx response body.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Supported []int  `json:"supported,omitempty"`
	// Interval is the poll interval of a device-code slow_down.
	Interval int `json:"interval,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Error codes.
const (
	CodeUnsupportedProtocol = "unsupported_protocol"
	CodeUnauthorized        = "unauthorized"
	CodeNotFound            = "not_found"
	CodeExists              = "exists"
	CodeBadRequest          = "bad_request"
	CodeTooLarge            = "too_large"
	CodeQuota               = "quota_exceeded"
	CodeInternal            = "internal"
	CodeKeyVersion          = "key_version"
	CodeRateLimited         = "rate_limited"
)

// Record is one sealed record as pushed and pulled.
type Record struct {
	ID         string `json:"id"`
	HostID     string `json:"host_id"`
	HostSeq    int64  `json:"host_seq"`
	Group      string `json:"group"`
	KeyVersion int    `json:"key_version"`
	// Op is the GC hint: "append", "replace" (supersedes earlier records
	// of the group) or "forget" (tombstone: delete the group, keep this).
	Op         string `json:"op"`
	Nonce      []byte `json:"nonce"`
	Ciphertext []byte `json:"ciphertext"`
	// Seq is the server-assigned account sequence (pull responses only).
	Seq int64 `json:"seq,omitempty"`
}

// PushRequest is the body of POST /v1/records.
type PushRequest struct {
	Records []Record `json:"records"`
}

// PushResponse reports what the server stored.
type PushResponse struct {
	Accepted   int   `json:"accepted"`
	Duplicates int   `json:"duplicates"`
	Cursor     int64 `json:"cursor"`
}

// PullResponse is the body of GET /v1/records?since=&limit=.
type PullResponse struct {
	Records []Record `json:"records"`
	Cursor  int64    `json:"cursor"`
	More    bool     `json:"more"`
}

// HostInfo is one host's push resume point.
type HostInfo struct {
	HostID     string `json:"host_id"`
	MaxHostSeq int64  `json:"max_host_seq"`
}

// HostsResponse is the body of GET /v1/hosts.
type HostsResponse struct {
	Hosts []HostInfo `json:"hosts"`
}

// KeyCheck is the sealed check value of one key version.
type KeyCheck struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Check   []byte `json:"check"`
}

// KeysResponse is the body of GET /v1/keys. Current is 0 before setup.
type KeysResponse struct {
	Current int        `json:"current"`
	Keys    []KeyCheck `json:"keys"`
}

// PutKeyRequest is the body of PUT /v1/keys: store a version's key check
// and make it current. Creating version 1 fails with 409 once it exists.
type PutKeyRequest struct {
	KeyCheck
}

// PairingRequest is the body of POST /v1/pairing.
type PairingRequest struct {
	ID      string `json:"id"`
	Nonce   []byte `json:"nonce"`
	Wrapped []byte `json:"wrapped"`
}

// PairingResponse is the body of POST /v1/pairing.
type PairingResponse struct {
	ExpiresAt time.Time `json:"expires_at"`
}

// ClaimResponse is the body of POST /v1/pairing/{id}/claim.
type ClaimResponse struct {
	Nonce   []byte `json:"nonce"`
	Wrapped []byte `json:"wrapped"`
}

// ChangeEvent is the data of an SSE "change" event.
type ChangeEvent struct {
	Cursor int64 `json:"cursor"`
}
