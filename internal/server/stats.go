package server

import (
	"context"
	"database/sql"
	"net/http"
	"sort"
	"time"

	"github.com/banjo/histori/internal/protocol"
)

// StatsDays is how many days of activity the server keeps.
const StatsDays = 366

const dayMS = 24 * 60 * 60 * 1000

func dayString(day int64) string { return time.UnixMilli(day * dayMS).UTC().Format(time.DateOnly) }

// Stats counts a user's chats per host, their daily activity and the
// stored bytes. A chat belongs to the host of its oldest live record, so a
// tag edit from another machine does not count it twice.
func (s *Store) Stats(ctx context.Context, userID, maxBytes int64) (protocol.Stats, error) {
	acc, err := s.Account(ctx, userID)
	if err != nil {
		return protocol.Stats{}, err
	}
	today := ms(s.now()) / dayMS
	out := protocol.Stats{Bytes: acc.Bytes, MaxBytes: maxBytes, Today: dayString(today), Hosts: []protocol.HostStats{}}
	byHost := map[string]*protocol.HostStats{}

	rows, err := s.db.QueryContext(ctx, `SELECT h.host_id, h.updated_at, t.id, t.device, t.description FROM hosts h
		LEFT JOIN tokens t ON t.id = (SELECT id FROM tokens WHERE user_id = h.user_id AND host_id = h.host_id
			AND revoked_at IS NULL ORDER BY id DESC LIMIT 1)
		WHERE h.user_id = ?`, userID)
	if err != nil {
		return protocol.Stats{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var h protocol.HostStats
		var updated int64
		var id sql.NullInt64
		var device, desc sql.NullString
		if err := rows.Scan(&h.HostID, &updated, &id, &device, &desc); err != nil {
			return protocol.Stats{}, err
		}
		h.UpdatedAt, h.DeviceID, h.Device, h.Description = fromMS(updated), id.Int64, device.String, desc.String
		h.Activity = map[string]int{}
		byHost[h.HostID] = &h
	}
	if err := rows.Err(); err != nil {
		return protocol.Stats{}, err
	}

	if err := s.eachRow(ctx, func(r *sql.Rows) error {
		var host string
		var n int
		if err := r.Scan(&host, &n); err != nil {
			return err
		}
		if h := byHost[host]; h != nil {
			h.Chats = n
		}
		out.Chats += n
		return nil
	}, `SELECT host_id, count(*) FROM (SELECT grp, host_id, min(seq) FROM records
		WHERE user_id = ? AND op != 'forget' GROUP BY grp) GROUP BY host_id`, userID); err != nil {
		return protocol.Stats{}, err
	}

	if err := s.eachRow(ctx, func(r *sql.Rows) error {
		var host string
		var day int64
		var n int
		if err := r.Scan(&host, &day, &n); err != nil {
			return err
		}
		if h := byHost[host]; h != nil {
			h.Activity[dayString(day)] = n
		}
		return nil
	}, `SELECT host_id, day, count(*) FROM activity WHERE user_id = ? AND day > ? GROUP BY host_id, day`,
		userID, today-StatsDays); err != nil {
		return protocol.Stats{}, err
	}

	if err := s.db.QueryRowContext(ctx, `SELECT count(DISTINCT grp) FROM activity WHERE user_id = ? AND day > ?`,
		userID, today-7).Scan(&out.Week); err != nil {
		return protocol.Stats{}, err
	}

	for _, h := range byHost {
		if h.Chats == 0 && h.DeviceID == 0 && len(h.Activity) == 0 {
			continue // nothing left to show for a host that is gone
		}
		out.Hosts = append(out.Hosts, *h)
	}
	sort.Slice(out.Hosts, func(i, j int) bool {
		a, b := out.Hosts[i], out.Hosts[j]
		if a.Chats != b.Chats {
			return a.Chats > b.Chats
		}
		return a.HostID < b.HostID
	})
	return out, nil
}

func (s *Store) eachRow(ctx context.Context, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request, p Principal) error {
	st, err := s.store.Stats(r.Context(), p.UserID, s.cfg.MaxBytes)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, st)
	return nil
}
