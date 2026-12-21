package syncclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/banjo/histori/internal/crypto"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/protocol"
	"github.com/banjo/histori/internal/record"
)

// sync_state keys.
const (
	stateCursor  = "pull_cursor"
	stateHostSeq = "host_seq"
	// stateDeviceDescription prefixes the key of the description last sent.
	stateDeviceDescription = "device_description:"
	// StateLastSync is the Unix time of the last complete sync.
	StateLastSync = "last_sync"
)

// Engine moves records between the local index and the server: it seals
// and pushes the outbox, and pulls, opens and applies other hosts'
// records. The server only ever sees ciphertext.
type Engine struct {
	Client *Client
	Index  *index.Index
	Keys   crypto.Keys
	HostID string
	Log    *slog.Logger
	// Description is this machine's device description from the config
	// ([host] description); Sync sends it to the server when it changed.
	Description string
}

// Stats counts what one sync did.
type Stats struct {
	Pushed, Duplicates int
	Pulled, Applied    int
	Failed             int
}

func (s Stats) String() string {
	out := fmt.Sprintf("pushed %d, pulled %d (%d applied)", s.Pushed, s.Pulled, s.Applied)
	if s.Failed > 0 {
		out += fmt.Sprintf(", %d unreadable", s.Failed)
	}
	return out
}

func (e *Engine) log() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.New(slog.DiscardHandler)
}

// Sync pushes, then pulls.
func (e *Engine) Sync(ctx context.Context) (Stats, error) {
	var st Stats
	e.pushDescription(ctx)
	if err := e.Push(ctx, &st); err != nil {
		return st, err
	}
	if err := e.Pull(ctx, &st); err != nil {
		return st, err
	}
	return st, e.Index.PutStateInt(ctx, StateLastSync, time.Now().Unix())
}

// pushDescription sends the configured device description when it differs
// from the one sent last. The server keeps what was sent last, so an edit
// made in the web app stays until the config changes. A failure only
// logs: an older server without the endpoint must not stop the sync.
func (e *Engine) pushDescription(ctx context.Context) {
	// Per token: a new sign-in is a new device on the server.
	sum := sha256.Sum256([]byte(e.Client.Token))
	key := stateDeviceDescription + hex.EncodeToString(sum[:4])
	last, err := e.Index.GetState(ctx, key)
	if err != nil || last == e.Description {
		return
	}
	if err := e.Client.DescribeDevice(ctx, 0, e.Description); err != nil {
		e.log().Warn("device description not sent", "err", err)
		return
	}
	_ = e.Index.PutState(ctx, key, e.Description)
}

// Push seals and sends the outbox in batches within the protocol limits,
// acknowledging each batch once the server stored it.
func (e *Engine) Push(ctx context.Context, st *Stats) error {
	pending, err := e.Index.OutboxCount(ctx)
	if err != nil || pending == 0 {
		return err
	}
	hostSeq, err := e.Index.GetStateInt(ctx, stateHostSeq)
	if err != nil {
		return err
	}
	// Resume above what the server has from this host (a rebuilt index).
	hosts, err := e.Client.Hosts(ctx)
	if err != nil {
		return err
	}
	for _, h := range hosts {
		if h.HostID == e.HostID {
			hostSeq = max(hostSeq, h.MaxHostSeq)
		}
	}
	for {
		recs, err := e.Index.Outbox(ctx, 0, protocol.MaxPushRecords)
		if err != nil {
			return err
		}
		if len(recs) == 0 {
			return nil
		}
		var batch []protocol.Record
		var size int
		var last int64
		for _, r := range recs {
			sealed, err := e.seal(r, hostSeq+1)
			if err != nil {
				return err
			}
			n := len(sealed.Ciphertext) + len(sealed.Nonce)
			if len(batch) > 0 && size+n > protocol.MaxPushBytes {
				break
			}
			hostSeq++
			batch = append(batch, sealed)
			size += n
			last = r.Seq
		}
		res, err := e.Client.Push(ctx, batch)
		if IsCode(err, protocol.CodeKeyVersion) {
			return fmt.Errorf("%w (this machine has key version %d)", err, e.Keys.Version)
		}
		if err != nil {
			return err
		}
		if err := e.Index.PutStateInt(ctx, stateHostSeq, hostSeq); err != nil {
			return err
		}
		if err := e.Index.AckOutbox(ctx, last); err != nil {
			return err
		}
		st.Pushed += res.Accepted
		st.Duplicates += res.Duplicates
	}
}

func (e *Engine) seal(r index.OutboxRecord, hostSeq int64) (protocol.Record, error) {
	nonce, ct, err := crypto.Seal(e.Keys.Enc, r.Payload, crypto.RecordAAD(r.ID, e.HostID, e.Keys.Version))
	if err != nil {
		return protocol.Record{}, err
	}
	return protocol.Record{ID: r.ID, HostID: e.HostID, HostSeq: hostSeq, Group: record.Group(e.Keys.Grp, r.SessionUID),
		KeyVersion: e.Keys.Version, Op: string(r.Op), Nonce: nonce, Ciphertext: ct}, nil
}

// errUnreadable marks a record that does not open or does not match its
// ID or group: skipped, never applied.
var errUnreadable = errors.New("unreadable record")

func (e *Engine) open(r protocol.Record) (record.Payload, error) {
	if r.KeyVersion != e.Keys.Version {
		return record.Payload{}, fmt.Errorf("%w: key version %d, this machine has %d", errUnreadable, r.KeyVersion, e.Keys.Version)
	}
	pt, err := crypto.Open(e.Keys.Enc, r.Nonce, r.Ciphertext, crypto.RecordAAD(r.ID, r.HostID, r.KeyVersion))
	if err != nil {
		return record.Payload{}, fmt.Errorf("%w: %v", errUnreadable, err)
	}
	p, err := record.Decode(pt)
	if err != nil {
		return record.Payload{}, fmt.Errorf("%w: %v", errUnreadable, err)
	}
	// The ID and group are keyed hashes of the content: a server that moves
	// or relabels a record is caught here.
	if record.ID(e.Keys.ID, p.Kind, p.SessionUID, p.ContentHash, p.Part, p.Parts) != r.ID ||
		record.Group(e.Keys.Grp, p.SessionUID) != r.Group {
		return record.Payload{}, fmt.Errorf("%w: id or group does not match the content", errUnreadable)
	}
	return p, nil
}

// Pull fetches records after the stored cursor and applies those of
// other hosts.
func (e *Engine) Pull(ctx context.Context, st *Stats) error {
	cursor, err := e.Index.GetStateInt(ctx, stateCursor)
	if err != nil {
		return err
	}
	for {
		page, err := e.Client.Pull(ctx, cursor, protocol.DefaultPull)
		if err != nil {
			return err
		}
		for _, r := range page.Records {
			st.Pulled++
			if r.HostID == e.HostID {
				continue // this host's own records are already in the index
			}
			p, err := e.open(r)
			if err != nil {
				st.Failed++
				e.log().Warn("skipping record", "seq", r.Seq, "host", r.HostID, "err", err)
				continue
			}
			res, err := e.Index.ApplyRemote(ctx, p)
			if err != nil {
				return fmt.Errorf("apply record %d: %w", r.Seq, err)
			}
			if res.Changed {
				st.Applied++
			}
		}
		cursor = page.Cursor
		if err := e.Index.PutStateInt(ctx, stateCursor, cursor); err != nil {
			return err
		}
		if !page.More {
			return nil
		}
	}
}

// Cursor is the last server cursor this index pulled to.
func (e *Engine) Cursor(ctx context.Context) (int64, error) {
	return e.Index.GetStateInt(ctx, stateCursor)
}

// Listen follows the server's change events and sends on nudge whenever
// the server is ahead of the local cursor, reconnecting with backoff
// until ctx is done.
func (e *Engine) Listen(ctx context.Context, nudge chan<- struct{}) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := e.Client.Events(ctx, func(c int64) {
			if cur, err := e.Cursor(ctx); err == nil && c > cur {
				select {
				case nudge <- struct{}{}:
				default:
				}
			}
		})
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		e.log().Warn("event stream", "err", err, "retry_in", backoff)
		if sleepCtx(ctx, backoff) != nil {
			return
		}
		backoff = min(backoff*2, time.Minute)
	}
}
