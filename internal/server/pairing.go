package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/protocol"
)

// CreatePairing stores a wrapped account key under a pairing id for
// protocol.PairingTTL. Expired offers are removed on the way.
func (s *Store) CreatePairing(ctx context.Context, userID int64, req protocol.PairingRequest) (protocol.PairingResponse, error) {
	now := s.now()
	exp := now.Add(protocol.PairingTTL)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pairings WHERE expires_at <= ?`, ms(now)); err != nil {
		return protocol.PairingResponse{}, err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO pairings (id, user_id, nonce, wrapped, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		req.ID, userID, req.Nonce, req.Wrapped, ms(now), ms(exp))
	if err != nil {
		return protocol.PairingResponse{}, err
	}
	return protocol.PairingResponse{ExpiresAt: fromMS(ms(exp))}, nil
}

// ClaimPairing returns and deletes a pairing offer of the user: it works
// once. An expired offer is deleted and reported as not found.
func (s *Store) ClaimPairing(ctx context.Context, userID int64, id string) (protocol.ClaimResponse, error) {
	var out protocol.ClaimResponse
	var exp int64
	err := s.db.QueryRowContext(ctx, `DELETE FROM pairings WHERE id = ? AND user_id = ? RETURNING nonce, wrapped, expires_at`,
		id, userID).Scan(&out.Nonce, &out.Wrapped, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, err
	}
	if !s.now().Before(fromMS(exp)) {
		return protocol.ClaimResponse{}, ErrNotFound
	}
	return out, nil
}

func (s *Server) createPairing(w http.ResponseWriter, r *http.Request, p Principal) error {
	var req protocol.PairingRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if !validHex(req.ID, 16) || len(req.Nonce) != crypto.NonceSize || len(req.Wrapped) == 0 || len(req.Wrapped) > 256 {
		return badRequest("give a 32-hex id, a %d-byte nonce and the wrapped key", crypto.NonceSize)
	}
	res, err := s.store.CreatePairing(r.Context(), p.UserID, req)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// claimPairing needs a device token of the same account; each account may
// make protocol.PairingClaims attempts per window, so a code cannot be
// brute-forced even if the 128-bit secret were weak.
func (s *Server) claimPairing(w http.ResponseWriter, r *http.Request, p Principal) error {
	if ok, _ := s.claimLimit.allow("claim:" + brokerKey(p.UserID)); !ok {
		return &apiErr{http.StatusTooManyRequests, protocol.Error{Code: protocol.CodeRateLimited,
			Message: "too many pairing attempts; run histori device add again later"}}
	}
	id := r.PathValue("id")
	if !validHex(id, 16) {
		return badRequest("bad pairing id")
	}
	res, err := s.store.ClaimPairing(r.Context(), p.UserID, id)
	if errors.Is(err, ErrNotFound) {
		return &apiErr{http.StatusNotFound, protocol.Error{Code: protocol.CodeNotFound,
			Message: "no pairing offer for this code: it was already used, has expired (10 minutes) or was mistyped"}}
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
