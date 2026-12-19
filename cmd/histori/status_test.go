package main

import (
	"testing"
	"time"

	"github.com/banjo/histori/internal/status"
)

func TestStatusShort(t *testing.T) {
	n := int64(0)
	r := status.Report{
		Service:  status.Service{Supported: true, Installed: true, Running: true},
		Sync:     status.Sync{State: status.SyncConfigured},
		LastSync: &status.LastSync{Ago: 3 * time.Minute},
		Outbox:   &n,
	}
	if got := shortStatus(r, true); got != "histori: running · synced 3m ago · 0 pending" {
		t.Fatalf("glyphs: %q", got)
	}
	if got := shortStatus(r, false); got != "histori: running, synced 3m ago, 0 pending" {
		t.Fatalf("ascii: %q", got)
	}
	r.Service = status.Service{}
	r.Sync.State = status.SyncLocal
	if got := shortStatus(r, false); got != "histori: local only" {
		t.Fatalf("unsupported, local: %q", got)
	}
	for d, want := range map[time.Duration]string{12 * time.Second: "12s ago", 5 * time.Hour: "5h ago", 72 * time.Hour: "3d ago"} {
		if got := ago(d); got != want {
			t.Errorf("%v: %q", d, got)
		}
	}
}
