package server

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/protocol"
)

// account is a user's record-log state.
type account struct {
	Seq        int64
	Bytes      int64
	KeyVersion int
}

func ensureAccount(ctx context.Context, tx *sql.Tx, userID int64) (account, error) {
	if _, err := tx.ExecContext(ctx, `INSERT INTO accounts (user_id) VALUES (?) ON CONFLICT DO NOTHING`, userID); err != nil {
		return account{}, err
	}
	var a account
	err := tx.QueryRowContext(ctx, `SELECT seq, bytes, key_version FROM accounts WHERE user_id = ?`, userID).
		Scan(&a.Seq, &a.Bytes, &a.KeyVersion)
	return a, err
}

// Account returns the record-log state of a user (zero before first use).
func (s *Store) Account(ctx context.Context, userID int64) (account, error) {
	var a account
	err := s.db.QueryRowContext(ctx, `SELECT seq, bytes, key_version FROM accounts WHERE user_id = ?`, userID).
		Scan(&a.Seq, &a.Bytes, &a.KeyVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return account{}, nil
	}
	return a, err
}

func validHex(s string, n int) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == n
}

func checkRecord(r protocol.Record) error {
	switch {
	case !validHex(r.ID, 16):
		return badRequest("record id must be 32 hex characters")
	case !validHex(r.Group, 16):
		return badRequest("record group must be 32 hex characters")
	case r.HostID == "" || len(r.HostID) > 64:
		return badRequest("record host_id must be 1-64 characters")
	case r.HostSeq <= 0:
		return badRequest("record host_seq must be positive")
	case r.Op != "append" && r.Op != "replace" && r.Op != "forget":
		return badRequest("record op must be append, replace or forget")
	case len(r.Nonce) != crypto.NonceSize:
		return badRequest("record nonce must be %d bytes", crypto.NonceSize)
	case len(r.Ciphertext) == 0:
		return badRequest("record ciphertext is empty")
	}
	return nil
}

// PushResult is what Push did.
type PushResult = protocol.PushResponse

// Push stores records in one transaction. Known IDs are duplicates (their
// seq is unchanged); a replace deletes earlier records of its group, a
// forget deletes the whole group except itself, and records for a group
// that has a tombstone are ignored as duplicates. Each accepted record
// marks its group active on today's activity row; tokenID, when set, is
// linked to the host it pushes as.
func (s *Store) Push(ctx context.Context, userID, tokenID int64, recs []protocol.Record, maxBytes int64) (PushResult, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PushResult{}, err
	}
	defer tx.Rollback()
	acc, err := ensureAccount(ctx, tx, userID)
	if err != nil {
		return PushResult{}, err
	}
	if acc.KeyVersion == 0 {
		return PushResult{}, &apiErr{http.StatusConflict, protocol.Error{Code: protocol.CodeKeyVersion,
			Message: "the account key is not set up; run histori setup"}}
	}
	now := ms(s.now())
	day := now / dayMS
	if _, err := tx.ExecContext(ctx, `DELETE FROM activity WHERE user_id = ? AND day <= ?`, userID, day-StatsDays); err != nil {
		return PushResult{}, err
	}
	if tokenID != 0 && len(recs) > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE tokens SET host_id = ? WHERE id = ? AND user_id = ?`, recs[0].HostID, tokenID, userID); err != nil {
			return PushResult{}, err
		}
	}
	var res PushResult
	for _, r := range recs {
		if r.KeyVersion != acc.KeyVersion {
			return PushResult{}, &apiErr{http.StatusConflict, protocol.Error{Code: protocol.CodeKeyVersion,
				Message: fmt.Sprintf("record key_version %d is not the account's current version %d; key rotated, run histori setup --code|--recovery", r.KeyVersion, acc.KeyVersion)}}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO hosts (user_id, host_id, max_host_seq, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (user_id, host_id) DO UPDATE SET max_host_seq = max(max_host_seq, excluded.max_host_seq), updated_at = excluded.updated_at`,
			userID, r.HostID, r.HostSeq, now); err != nil {
			return PushResult{}, err
		}
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM records WHERE user_id = ? AND (id = ? OR (grp = ? AND op = 'forget')) LIMIT 1`,
			userID, r.ID, r.Group).Scan(&one)
		if err == nil {
			res.Duplicates++
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return PushResult{}, err
		}
		size := int64(len(r.Ciphertext) + len(r.Nonce))
		if acc.Bytes+size > maxBytes {
			return PushResult{}, &apiErr{http.StatusRequestEntityTooLarge, protocol.Error{Code: protocol.CodeQuota,
				Message: fmt.Sprintf("account quota of %d bytes exceeded", maxBytes)}}
		}
		acc.Seq++
		if _, err := tx.ExecContext(ctx, `INSERT INTO records (user_id, seq, id, host_id, host_seq, grp, key_version, op, nonce, ct, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, userID, acc.Seq, r.ID, r.HostID, r.HostSeq, r.Group, r.KeyVersion, r.Op,
			r.Nonce, r.Ciphertext, now); err != nil {
			return PushResult{}, err
		}
		acc.Bytes += size
		if r.Op == "forget" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM activity WHERE user_id = ? AND grp = ?`, userID, r.Group); err != nil {
				return PushResult{}, err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO activity (user_id, day, host_id, grp) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			userID, day, r.HostID, r.Group); err != nil {
			return PushResult{}, err
		}
		if r.Op == "replace" || r.Op == "forget" {
			var freed sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT sum(length(ct) + length(nonce)) FROM records
				WHERE user_id = ? AND grp = ? AND seq < ? AND op != 'forget'`, userID, r.Group, acc.Seq).Scan(&freed); err != nil {
				return PushResult{}, err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM records WHERE user_id = ? AND grp = ? AND seq < ? AND op != 'forget'`,
				userID, r.Group, acc.Seq); err != nil {
				return PushResult{}, err
			}
			acc.Bytes -= freed.Int64
		}
		res.Accepted++
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET seq = ?, bytes = ? WHERE user_id = ?`, acc.Seq, acc.Bytes, userID); err != nil {
		return PushResult{}, err
	}
	res.Cursor = acc.Seq
	return res, tx.Commit()
}

// Pull returns records after since, in seq order.
func (s *Store) Pull(ctx context.Context, userID, since int64, limit int) (protocol.PullResponse, error) {
	acc, err := s.Account(ctx, userID)
	if err != nil {
		return protocol.PullResponse{}, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, id, host_id, host_seq, grp, key_version, op, nonce, ct FROM records
		WHERE user_id = ? AND seq > ? ORDER BY seq LIMIT ?`, userID, since, limit+1)
	if err != nil {
		return protocol.PullResponse{}, err
	}
	defer rows.Close()
	out := protocol.PullResponse{Records: []protocol.Record{}, Cursor: since}
	for rows.Next() {
		var r protocol.Record
		if err := rows.Scan(&r.Seq, &r.ID, &r.HostID, &r.HostSeq, &r.Group, &r.KeyVersion, &r.Op, &r.Nonce, &r.Ciphertext); err != nil {
			return out, err
		}
		if len(out.Records) == limit {
			out.More = true
			break
		}
		out.Records = append(out.Records, r)
		out.Cursor = r.Seq
	}
	if !out.More {
		// Garbage-collected seqs past the last record are skipped too.
		out.Cursor = max(out.Cursor, acc.Seq)
	}
	return out, rows.Err()
}

// Hosts lists each host's highest pushed host_seq.
func (s *Store) Hosts(ctx context.Context, userID int64) ([]protocol.HostInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT host_id, max_host_seq FROM hosts WHERE user_id = ? ORDER BY host_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.HostInfo{}
	for rows.Next() {
		var h protocol.HostInfo
		if err := rows.Scan(&h.HostID, &h.MaxHostSeq); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// DeleteKeyVersionsBelow deletes records sealed under older key versions
// (key rotation).
func (s *Store) DeleteKeyVersionsBelow(ctx context.Context, userID int64, version int) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM records WHERE user_id = ? AND key_version < ?`, userID, version)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET bytes = COALESCE((SELECT sum(length(ct) + length(nonce))
		FROM records WHERE user_id = ?), 0) WHERE user_id = ?`, userID, userID); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

func (s *Server) pushRecords(w http.ResponseWriter, r *http.Request, p Principal) error {
	body := http.MaxBytesReader(w, r.Body, protocol.MaxPushBytes*2) // base64 grows the JSON
	var req protocol.PushRequest
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return &apiErr{http.StatusRequestEntityTooLarge, protocol.Error{Code: protocol.CodeTooLarge,
				Message: fmt.Sprintf("a push is limited to %d bytes", protocol.MaxPushBytes)}}
		}
		return badRequest("bad JSON: %v", err)
	}
	_, _ = io.Copy(io.Discard, body)
	if len(req.Records) > protocol.MaxPushRecords {
		return &apiErr{http.StatusRequestEntityTooLarge, protocol.Error{Code: protocol.CodeTooLarge,
			Message: fmt.Sprintf("a push is limited to %d records", protocol.MaxPushRecords)}}
	}
	var total int
	for _, rec := range req.Records {
		if err := checkRecord(rec); err != nil {
			return err
		}
		total += len(rec.Ciphertext) + len(rec.Nonce)
	}
	if total > protocol.MaxPushBytes {
		return &apiErr{http.StatusRequestEntityTooLarge, protocol.Error{Code: protocol.CodeTooLarge,
			Message: fmt.Sprintf("a push is limited to %d bytes of ciphertext", protocol.MaxPushBytes)}}
	}
	res, err := s.store.Push(r.Context(), p.UserID, p.TokenID, req.Records, s.cfg.MaxBytes)
	if err != nil {
		return err
	}
	info(r).attrs = append(info(r).attrs, "accepted", res.Accepted, "duplicates", res.Duplicates, "cursor", res.Cursor)
	if res.Accepted > 0 {
		s.broker.publish(brokerKey(p.UserID), res.Cursor)
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

func queryInt(r *http.Request, name string, def int64) (int64, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, badRequest("%s must be a non-negative integer", name)
	}
	return n, nil
}

func (s *Server) pullRecords(w http.ResponseWriter, r *http.Request, p Principal) error {
	since, err := queryInt(r, "since", 0)
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit", protocol.DefaultPull)
	if err != nil {
		return err
	}
	if limit == 0 {
		limit = protocol.DefaultPull
	}
	limit = min(limit, protocol.MaxPull)
	res, err := s.store.Pull(r.Context(), p.UserID, since, int(limit))
	if err != nil {
		return err
	}
	info(r).attrs = append(info(r).attrs, "since", since, "records", len(res.Records), "cursor", res.Cursor)
	writeJSON(w, http.StatusOK, res)
	return nil
}

func (s *Server) deleteRecords(w http.ResponseWriter, r *http.Request, p Principal) error {
	v, err := queryInt(r, "key_version_lt", 0)
	if err != nil || v == 0 {
		return badRequest("give key_version_lt")
	}
	acc, err := s.store.Account(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	if int(v) > acc.KeyVersion {
		return badRequest("key_version_lt must not exceed the current key version %d", acc.KeyVersion)
	}
	n, err := s.store.DeleteKeyVersionsBelow(r.Context(), p.UserID, int(v))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": n})
	return nil
}

func (s *Server) hosts(w http.ResponseWriter, r *http.Request, p Principal) error {
	hs, err := s.store.Hosts(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, protocol.HostsResponse{Hosts: hs})
	return nil
}

// events streams "change" nudges with the account cursor: one at once,
// then one per accepted push, with a keepalive comment every KeepAlive.
func (s *Server) events(w http.ResponseWriter, r *http.Request, p Principal) error {
	acc, err := s.store.Account(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	ch, cancel := s.broker.subscribe(brokerKey(p.UserID))
	defer cancel()
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(c int64) error {
		data, _ := json.Marshal(protocol.ChangeEvent{Cursor: c})
		if _, err := fmt.Fprintf(w, "event: change\ndata: %s\n\n", data); err != nil {
			return err
		}
		return rc.Flush()
	}
	if send(acc.Seq) != nil {
		return nil
	}
	tick := time.NewTicker(s.cfg.KeepAlive)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-s.broker.done:
			return nil
		case c := <-ch:
			if send(c) != nil {
				return nil
			}
		case <-tick.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil || rc.Flush() != nil {
				return nil
			}
		}
	}
}
