package index

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/banjo/histori/internal/record"
)

// TestMeasureOutbox reports the bytes and time to build every pending
// record payload of an existing index, zstd (v2) against gzip (v1). It
// runs only with HISTORI_MEASURE_INDEX=<copy of an index.db>.
func TestMeasureOutbox(t *testing.T) {
	path := os.Getenv("HISTORI_MEASURE_INDEX")
	if path == "" {
		t.Skip("set HISTORI_MEASURE_INDEX=<index.db copy> to run")
	}
	ctx := context.Background()
	x, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	start := time.Now()
	var n, zbytes, gbytes int
	var after int64
	for {
		recs, err := x.Outbox(ctx, after, 500)
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) == 0 {
			break
		}
		for _, r := range recs {
			n++
			zbytes += len(r.Payload)
			after = r.Seq
		}
	}
	took := time.Since(start)
	after = 0
	gstart := time.Now()
	for {
		recs, err := x.Outbox(ctx, after, 500)
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) == 0 {
			break
		}
		for _, r := range recs {
			p, _ := record.Decode(r.Payload)
			g, _ := record.EncodeV1(p)
			gbytes += len(g)
			after = r.Seq
		}
	}
	t.Logf("%d records: zstd payloads %.1f MB built in %s; gzip v1 %.1f MB (%s incl. zstd decode)",
		n, float64(zbytes)/(1<<20), took.Round(time.Millisecond), float64(gbytes)/(1<<20), time.Since(gstart).Round(time.Millisecond))
}
