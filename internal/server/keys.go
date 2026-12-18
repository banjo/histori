package server

import (
	"context"
	"net/http"

	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/protocol"
)

// Keys returns the account's key checks and current version.
func (s *Store) Keys(ctx context.Context, userID int64) (protocol.KeysResponse, error) {
	acc, err := s.Account(ctx, userID)
	if err != nil {
		return protocol.KeysResponse{}, err
	}
	out := protocol.KeysResponse{Current: acc.KeyVersion, Keys: []protocol.KeyCheck{}}
	rows, err := s.db.QueryContext(ctx, `SELECT version, nonce, check_ct FROM keys WHERE user_id = ? ORDER BY version`, userID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k protocol.KeyCheck
		if err := rows.Scan(&k.Version, &k.Nonce, &k.Check); err != nil {
			return out, err
		}
		out.Keys = append(out.Keys, k)
	}
	return out, rows.Err()
}

// PutKey stores the key check of the next key version and makes it
// current. Only current+1 is accepted, so two devices racing to set up
// the first key cannot both win.
func (s *Store) PutKey(ctx context.Context, userID int64, k protocol.KeyCheck) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	acc, err := ensureAccount(ctx, tx, userID)
	if err != nil {
		return err
	}
	if k.Version != acc.KeyVersion+1 {
		return &apiErr{http.StatusConflict, protocol.Error{Code: protocol.CodeExists,
			Message: "the account key is already set up; use histori setup --code or --recovery on this device"}}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO keys (user_id, version, nonce, check_ct, created_at) VALUES (?, ?, ?, ?, ?)`,
		userID, k.Version, k.Nonce, k.Check, ms(s.now())); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET key_version = ? WHERE user_id = ?`, k.Version, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) getKeys(w http.ResponseWriter, r *http.Request, p Principal) error {
	out, err := s.store.Keys(r.Context(), p.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) putKey(w http.ResponseWriter, r *http.Request, p Principal) error {
	var req protocol.PutKeyRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if req.Version < 1 || len(req.Nonce) != crypto.NonceSize || len(req.Check) == 0 || len(req.Check) > 1024 {
		return badRequest("give version >= 1, a %d-byte nonce and the sealed check", crypto.NonceSize)
	}
	if err := s.store.PutKey(r.Context(), p.UserID, req.KeyCheck); err != nil {
		return err
	}
	info(r).attrs = append(info(r).attrs, "key_version", req.Version)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
