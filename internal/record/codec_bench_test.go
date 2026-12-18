package record

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/banjo/histori/internal/model"
)

var words = strings.Fields(`the a to of and in is it for on that with this be as are was by not or from at have
an but we can if you will all your use file test run error build go config server session index search message tool
output input pods kubectl deploy docker image function return value string int nil struct package import func type
query result table column database sqlite hermes opencode atuin sync record payload encrypt decrypt key token`)

// benchPayload is a ~1 MiB replace part shaped like a real session:
// prose turns, JSON tool arguments and terminal-like tool output.
func benchPayload() Payload {
	r := rand.New(rand.NewPCG(1, 2))
	text := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			b.WriteString(words[r.IntN(len(words))])
			if r.IntN(12) == 0 {
				b.WriteString(".\n")
			} else {
				b.WriteByte(' ')
			}
		}
		return b.String()
	}
	s := model.Session{UID: "hermes/h/default/s", Title: "bench"}
	var msgs []model.Message
	t0 := time.Unix(1797580000, 0).UTC()
	for i := 0; len(msgs) < 400; i++ {
		msgs = append(msgs, model.Message{UID: fmt.Sprint("u", i), Role: model.RoleUser, Text: text(200), Time: t0})
		args, _ := json.Marshal(map[string]string{"command": text(60)})
		msgs = append(msgs, model.Message{UID: fmt.Sprint("a", i), Role: model.RoleAssistant, Text: text(400),
			Reasoning: text(300), Time: t0, ToolCalls: []model.ToolCall{{ID: fmt.Sprint("c", i), Name: "terminal", Input: string(args)}}})
		var out strings.Builder
		for l := 0; l < 40; l++ {
			fmt.Fprintf(&out, "%s  %d  %s\n", text(30), r.IntN(100000), text(20))
		}
		msgs = append(msgs, model.Message{UID: fmt.Sprint("t", i), Role: model.RoleTool, ToolCallID: fmt.Sprint("c", i),
			ToolName: "terminal", Text: out.String(), Time: t0})
	}
	return Payload{Kind: KindReplace, SessionUID: s.UID, Session: &s, Messages: msgs, Part: 1, Parts: 1}
}

// BenchmarkCodecs compares the payload codecs; run with
// go test ./internal/record -bench Codecs -run '^$'.
func BenchmarkCodecs(b *testing.B) {
	p := benchPayload()
	raw, _ := json.Marshal(p)
	codecs := map[string]func() []byte{
		"gzip-bestspeed": func() []byte { out, _ := EncodeV1(p); return out },
		"gzip-default": func() []byte {
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			zw.Write(raw)
			zw.Close()
			return buf.Bytes()
		},
	}
	for name, lvl := range map[string]zstd.EncoderLevel{"zstd-fastest": zstd.SpeedFastest, "zstd-default": zstd.SpeedDefault,
		"zstd-better": zstd.SpeedBetterCompression} {
		enc, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(lvl), zstd.WithEncoderConcurrency(1))
		codecs[name] = func() []byte { return enc.EncodeAll(raw, nil) }
	}
	for name, f := range codecs {
		b.Run(name, func(b *testing.B) {
			var n int
			b.SetBytes(int64(len(raw)))
			for b.Loop() {
				n = len(f())
			}
			b.ReportMetric(float64(n)/float64(len(raw))*100, "%size")
		})
	}
}
