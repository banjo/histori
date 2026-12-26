package protocol

import "time"

// Stats is the body of GET /v1/stats: what the server can count without
// opening a record. A chat is an opaque group; days are UTC.
type Stats struct {
	Chats    int         `json:"chats"`
	Week     int         `json:"week"` // distinct chats pushed to in the last 7 days
	Bytes    int64       `json:"bytes"`
	MaxBytes int64       `json:"max_bytes"`
	Today    string      `json:"today"` // YYYY-MM-DD, UTC
	Hosts    []HostStats `json:"hosts"`
}

// HostStats is one machine's share of Stats. DeviceID is the signed-in
// device token that last pushed as this host, 0 if none is signed in.
type HostStats struct {
	HostID      string    `json:"host_id"`
	DeviceID    int64     `json:"device_id"`
	Device      string    `json:"device"`
	Description string    `json:"description"`
	Chats       int       `json:"chats"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Activity maps a UTC day (YYYY-MM-DD) to the chats pushed to that
	// day; days without any are left out.
	Activity map[string]int `json:"activity"`
}
