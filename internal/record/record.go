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
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"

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

// Payload encodings. A sealed record's plaintext is one of:
//
//	v1: a gzip stream of the JSON payload (starts with 0x1f 0x8b)
//	v2: CodecZstd followed by a zstd frame of the JSON payload
//
// Encode writes v2; Decode reads both, so records pushed by older
// versions stay readable.
const (
	CodecZstd byte = 0x02
)

// ZstdLevel is the encoder level. On a 1 MiB synthetic session part
// (BenchmarkCodecs) "default" output is 7% smaller than "fastest" for
// 1.4x its CPU, and still 12% smaller and faster than the gzip
// BestSpeed it replaces (see docs/storage.md).
const ZstdLevel = zstd.SpeedDefault

var (
	zenc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(ZstdLevel), zstd.WithEncoderConcurrency(1))
	zdec, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(MaxDecoded),
		zstd.WithDecoderMaxWindow(MaxDecoded))
)

// Encode serializes and compresses a payload (format v2, zstd).
func Encode(p Payload) ([]byte, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	return zenc.EncodeAll(b, []byte{CodecZstd}), nil
}

// EncodeV1 is the v1 (gzip) encoding older versions push. It is kept for
// compatibility tests; new records use Encode.
func EncodeV1(p Payload) ([]byte, error) {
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

// Decode reverses Encode, for both payload formats.
func Decode(b []byte) (Payload, error) {
	var r io.Reader
	switch {
	case len(b) > 0 && b[0] == CodecZstd:
		zr, err := zdecReader(b[1:])
		if err != nil {
			return Payload{}, fmt.Errorf("record: %w", err)
		}
		r = zr
	case len(b) > 1 && b[0] == 0x1f && b[1] == 0x8b:
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return Payload{}, fmt.Errorf("record: %w", err)
		}
		r = io.LimitReader(zr, MaxDecoded)
	default:
		return Payload{}, errors.New("record: unknown payload encoding")
	}
	var p Payload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return Payload{}, fmt.Errorf("record: %w", err)
	}
	return p, nil
}

// zdecReader decompresses a zstd frame of at most MaxDecoded bytes.
func zdecReader(b []byte) (io.Reader, error) {
	out, err := zdec.DecodeAll(b, nil)
	if err != nil {
		return nil, err
	}
	if len(out) > MaxDecoded {
		return nil, errors.New("payload too large")
	}
	return bytes.NewReader(out), nil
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
