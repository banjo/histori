// Package record defines the plaintext of a sync record: what a device
// emits for each ingested change, before it is sealed for the server.
package record

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/banjo/histori/internal/model"
)

// Kind is the record type.
type Kind string

// Record kinds.
const (
	KindMeta    Kind = "session.meta"
	KindAppend  Kind = "messages.append"
	KindReplace Kind = "session.replace"
	KindForget  Kind = "session.forget"
)

// Op is the cleartext hint the server uses for garbage collection. It is
// the only thing the server learns about a record's content.
type Op string

// Ops.
const (
	OpAppend  Op = "append"  // keep alongside earlier records in the group
	OpReplace Op = "replace" // supersedes earlier records in the group
	OpForget  Op = "forget"  // tombstone: delete the group, keep this forever
)

// Payload is a record's plaintext.
type Payload struct {
	Kind        Kind            `json:"kind"`
	SessionUID  string          `json:"session_uid"`
	Session     *model.Session  `json:"session,omitempty"`
	Messages    []model.Message `json:"messages,omitempty"`
	Part        int             `json:"part,omitempty"`
	Parts       int             `json:"parts,omitempty"`
	ContentHash string          `json:"content_hash,omitempty"`
}

// Op returns the GC hint for this payload. Only the first part of a
// replace supersedes; later parts append to it.
func (p Payload) Op() Op {
	switch {
	case p.Kind == KindForget:
		return OpForget
	case p.Kind == KindReplace && p.Part <= 1:
		return OpReplace
	default:
		return OpAppend
	}
}

// Encode serializes and gzips a payload.
func Encode(p Payload) ([]byte, error) {
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err := json.NewEncoder(zw).Encode(p); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// MaxDecoded bounds a decompressed payload (zip-bomb guard).
const MaxDecoded = 64 << 20

// Decode reverses Encode.
func Decode(b []byte) (Payload, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return Payload{}, fmt.Errorf("record: %w", err)
	}
	var p Payload
	dec := json.NewDecoder(io.LimitReader(zr, MaxDecoded))
	if err := dec.Decode(&p); err != nil {
		return Payload{}, fmt.Errorf("record: %w", err)
	}
	return p, nil
}

// ID is the deterministic record ID: HMAC-SHA256(kid, kind‖uid‖hash),
// truncated to 16 bytes, hex. Re-ingesting the same content on any device
// produces the same ID, which the server dedupes on.
func ID(kid []byte, kind Kind, sessionUID, contentHash string, part, parts int) string {
	m := hmac.New(sha256.New, kid)
	fmt.Fprintf(m, "%s\x00%s\x00%s\x00%d/%d", kind, sessionUID, contentHash, part, parts)
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// Group is the opaque per-session group the server can delete by.
func Group(kgrp []byte, sessionUID string) string {
	m := hmac.New(sha256.New, kgrp)
	m.Write([]byte(sessionUID))
	return hex.EncodeToString(m.Sum(nil)[:16])
}

// ChunkBytes is the target plaintext size of one replace part.
const ChunkBytes = 1 << 20

// Chunk splits messages into parts of roughly ChunkBytes of JSON each. It
// always returns at least one (possibly empty) part.
func Chunk(msgs []model.Message, limit int) [][]model.Message {
	if limit <= 0 {
		limit = ChunkBytes
	}
	var out [][]model.Message
	var cur []model.Message
	size := 0
	for _, m := range msgs {
		b, _ := json.Marshal(m)
		if len(cur) > 0 && size+len(b) > limit {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, m)
		size += len(b)
	}
	if len(cur) > 0 || len(out) == 0 {
		out = append(out, cur)
	}
	return out
}
