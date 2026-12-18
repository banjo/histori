package syncclient

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/banjo/histori/internal/server"
)

func testServer(t *testing.T) (*server.Server, string) {
	t.Helper()
	srv, err := server.New(context.Background(), server.Config{DataDir: t.TempDir(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); srv.Close() })
	return srv, ts.URL
}

func instant(ctx context.Context, _ time.Duration) error { return ctx.Err() }

func TestPollDeviceToken(t *testing.T) {
	srv, url := testServer(t)
	ctx := context.Background()
	u, err := srv.Store().AddUser(ctx, "a@example.com")
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{BaseURL: url}
	decide := func(approve bool) func(context.Context, time.Duration) error {
		polls := 0
		return func(ctx context.Context, _ time.Duration) error {
			if polls++; polls == 2 { // decide after one pending poll
				ds, err := srv.Store().PendingDeviceAuths(ctx)
				if err != nil || len(ds) != 1 {
					t.Fatalf("pending: %v %v", ds, err)
				}
				if err := srv.Store().DecideDeviceAuth(ctx, ds[0].ID, u.ID, approve); err != nil {
					t.Fatal(err)
				}
			}
			return nil
		}
	}
	da, err := c.StartDeviceAuth(ctx, "box")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.PollDeviceToken(ctx, da, decide(false)); !errors.Is(err, ErrDenied) {
		t.Fatalf("denied: %v", err)
	}
	da, _ = c.StartDeviceAuth(ctx, "box")
	res, err := c.PollDeviceToken(ctx, da, decide(true))
	if err != nil || res.Email != "a@example.com" || res.Device != "box" {
		t.Fatalf("approved: %+v %v", res, err)
	}
	c.Token = res.Token
	if hs, err := c.Hosts(ctx); err != nil || len(hs) != 0 {
		t.Fatalf("hosts with the token: %v %v", hs, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	da, _ = c.StartDeviceAuth(ctx, "box")
	if _, err := c.PollDeviceToken(cctx, da, instant); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}
