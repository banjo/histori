package server

import (
	"testing"
	"time"

	"github.com/banjo/histori/internal/protocol"
)

func (e *env) stats(tok string) protocol.Stats {
	e.t.Helper()
	var out protocol.Stats
	if st, perr := e.json(tok, "GET", "/v1/stats", nil, &out); st != 200 {
		e.t.Fatalf("stats: %d %+v", st, perr)
	}
	return out
}

func TestStats(t *testing.T) {
	e := newEnv(t, Config{MaxBytes: 1 << 20})
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	e.srv.store.now = func() time.Time { return now }
	laptop := e.keyed("a@example.com")
	server := e.token("a@example.com", "hermes")

	g1, g2, g3 := hexID(), hexID(), hexID()
	e.push(laptop, rec("lap", 1, g1, "replace", 100), rec("lap", 2, g2, "replace", 100))
	e.push(server, rec("srv", 1, g3, "replace", 100))
	// A tag edit from the server lands in the laptop's chat: still one chat, the laptop's.
	e.push(server, rec("srv", 2, g1, "append", 10))

	now = now.Add(48 * time.Hour)
	// Rewriting g1 collects its old records but keeps the earlier day's activity.
	e.push(laptop, rec("lap", 3, g1, "replace", 100))
	// Forgetting g2 drops it from the counts and from the activity.
	e.push(laptop, rec("lap", 4, g2, "forget", 10))

	st := e.stats(laptop)
	if st.Chats != 2 || st.Week != 2 || st.MaxBytes != 1<<20 || st.Bytes == 0 || st.Today != "2026-12-22" || len(st.Hosts) != 2 {
		t.Fatalf("stats: %+v", st)
	}
	lap, srv := st.Hosts[0], st.Hosts[1]
	if lap.HostID != "lap" || lap.Device != "dev-a" || lap.DeviceID == 0 || lap.Chats != 1 ||
		lap.Activity["2026-12-20"] != 1 || lap.Activity["2026-12-22"] != 1 || len(lap.Activity) != 2 {
		t.Fatalf("laptop: %+v", lap)
	}
	if srv.HostID != "srv" || srv.Device != "hermes" || srv.Chats != 1 || srv.Activity["2026-12-20"] != 2 {
		t.Fatalf("server: %+v", srv)
	}

	// Activity older than StatsDays is dropped on the next push.
	now = now.Add(StatsDays * 24 * time.Hour)
	e.push(laptop, rec("lap", 5, hexID(), "replace", 10))
	for _, h := range e.stats(laptop).Hosts {
		if _, ok := h.Activity["2026-12-20"]; ok {
			t.Fatalf("old activity kept: %+v", h)
		}
	}

	// Another account sees none of it.
	if other := e.stats(e.keyed("b@example.com")); other.Chats != 0 || len(other.Hosts) != 0 {
		t.Fatalf("other account: %+v", other)
	}
}
