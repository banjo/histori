package opencode

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/banjo/histori/internal/resume"
)

var writeNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func writeOpts() WriteOptions {
	return WriteOptions{Dir: "/home/dev/proj", Now: func() time.Time { return writeNow },
		Rand: rand.NewChaCha8([32]byte{1})}
}

// transcripts are the prepared fixtures pinned by internal/resume.
func transcripts(t *testing.T) map[string]resume.Transcript {
	t.Helper()
	out := map[string]resume.Transcript{}
	for _, n := range []string{"hermes_discord", "opencode_v2"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "resume", "testdata", n+".golden.json"))
		if err != nil {
			t.Fatal(err)
		}
		var tr resume.Transcript
		if err := json.Unmarshal(b, &tr); err != nil {
			t.Fatal(err)
		}
		out[n] = tr
	}
	return out
}

func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if os.Getenv("HISTORI_UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (HISTORI_UPDATE_GOLDEN=1 rewrites it):\n%s", name, got)
	}
}

func TestWriterV2Golden(t *testing.T) {
	trs := transcripts(t)
	ex, err := WriteV2(trs["hermes_discord"], writeOpts())
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "v2_text.golden.json", ex.JSON)
	parts := trs["opencode_v2"]
	parts.Tools = resume.ToolsParts
	ex, err = WriteV2(parts, writeOpts())
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "v2_parts.golden.json", ex.JSON)
}

// TestWriterV2Properties checks what opencode silently drops or rejects.
func TestWriterV2Properties(t *testing.T) {
	for name, tr := range transcripts(t) {
		for _, mode := range []string{resume.ToolsText, resume.ToolsParts} {
			tr.Tools = mode
			ex, err := WriteV2(tr, writeOpts())
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Info struct {
					ID       string `json:"id"`
					Metadata struct {
						Histori Marker `json:"histori"`
					} `json:"metadata"`
					Location struct {
						Directory string `json:"directory"`
					} `json:"location"`
					Title string `json:"title"`
				} `json:"info"`
				Messages []struct {
					ID   string `json:"id"`
					Type string `json:"type"`
					Time struct {
						Created   int64 `json:"created"`
						Completed int64 `json:"completed"`
					} `json:"time"`
					Content []map[string]any `json:"content"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(ex.JSON, &doc); err != nil {
				t.Fatal(err)
			}
			tag := name + "/" + mode
			if !strings.HasPrefix(doc.Info.ID, "ses_") || doc.Info.ID != ex.ID {
				t.Errorf("%s: session id %q", tag, doc.Info.ID)
			}
			mk := doc.Info.Metadata.Histori
			if mk.ImportID != doc.Info.ID || mk.ResumedFrom != tr.Source.UID || mk.Boundary != doc.Messages[len(doc.Messages)-1].ID ||
				mk.Messages != len(doc.Messages) {
				t.Errorf("%s: marker %+v", tag, mk)
			}
			if doc.Info.Location.Directory != "/home/dev/proj" || !strings.HasPrefix(doc.Info.Title, "↩ ") {
				t.Errorf("%s: info %+v", tag, doc.Info)
			}
			if doc.Messages[0].Type != "synthetic" {
				t.Errorf("%s: first message %s, want the synthetic preamble", tag, doc.Messages[0].Type)
			}
			seen := map[string]bool{}
			var prevID string
			var prevT int64
			for _, m := range doc.Messages {
				if !strings.HasPrefix(m.ID, "msg_") || seen[m.ID] || m.ID <= prevID {
					t.Errorf("%s: message id %q not unique/ascending", tag, m.ID)
				}
				seen[m.ID], prevID = true, m.ID
				if m.Time.Created <= prevT {
					t.Errorf("%s: time %d not after %d", tag, m.Time.Created, prevT)
				}
				prevT = max(m.Time.Created, m.Time.Completed)
				if m.Type == "assistant" && m.Time.Completed == 0 {
					t.Errorf("%s: assistant %s without time.completed (opencode drops it)", tag, m.ID)
				}
				for _, p := range m.Content {
					if _, ok := p["executed"]; ok {
						t.Errorf("%s: part with executed", tag)
					}
				}
			}
		}
	}
}

func TestWriterV2Model(t *testing.T) {
	tr := transcripts(t)["hermes_discord"]
	o := writeOpts()
	o.Model = "anthropic/claude-sonnet"
	ex, err := WriteV2(tr, o)
	if err != nil || !bytes.Contains(ex.JSON, []byte(`"model": {
      "id": "claude-sonnet",
      "providerID": "anthropic"
    }`)) {
		t.Fatalf("%v\n%s", err, ex.JSON)
	}
	o.Model = "claude"
	if _, err := WriteV2(tr, o); err == nil {
		t.Fatal("model without provider accepted")
	}
}

func TestIDs(t *testing.T) {
	ms := time.UnixMilli(1797722501015)
	g := &IDGen{Now: func() time.Time { return ms }, Rand: rand.NewChaCha8([32]byte{})}
	a, b := g.Message(), g.Message()
	// (ms*0x1000 + counter) mod 2^48, as opencode's own ids
	// (msg_2909c6f…001 for a message of that moment).
	if a[:16] != "msg_2909c6f97001" || b[:16] != "msg_2909c6f97002" || len(a) != 30 {
		t.Fatalf("ascending: %s %s", a, b)
	}
	s := g.Session()
	if s[:16] != "ses_d6f639068ffc" || len(s) != 30 {
		t.Fatalf("descending: %s", s)
	}
	later := &IDGen{Now: func() time.Time { return ms.Add(time.Second) }}
	if later.Session() >= s || later.Message() <= b {
		t.Fatal("ordering")
	}
}

func TestWriterV1(t *testing.T) {
	trs := transcripts(t)
	ex, err := WriteV1(trs["hermes_discord"], writeOpts())
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "v1_text.golden.json", ex.JSON)
	for name, tr := range trs {
		for _, mode := range []string{resume.ToolsText, resume.ToolsParts} {
			tr.Tools = mode
			ex, err := WriteV1(tr, writeOpts())
			if err != nil {
				t.Fatal(err)
			}
			var doc v1Doc
			var raw struct {
				Messages []struct {
					Parts []map[string]any `json:"parts"`
				} `json:"messages"`
			}
			if err := json.Unmarshal(ex.JSON, &doc); err != nil {
				t.Fatal(err)
			}
			_ = json.Unmarshal(ex.JSON, &raw)
			tag := name + "/" + mode
			if doc.Info.Directory != "/home/dev/proj" || doc.Info.ID != ex.ID {
				t.Errorf("%s: info %+v", tag, doc.Info)
			}
			md, _ := json.Marshal(raw.Messages[0].Parts[0]["metadata"])
			mk := parseMarker(md)
			if mk == nil || mk.ImportID != ex.ID || mk.Boundary != doc.Messages[len(doc.Messages)-1].Info.ID {
				t.Errorf("%s: marker %s", tag, md)
			}
			prev := int64(0)
			for i, m := range doc.Messages {
				if m.Info.Time.Created <= prev || (m.Info.Role == "assistant" && m.Info.Time.Completed == 0) {
					t.Errorf("%s: message %d time %+v", tag, i, m.Info.Time)
				}
				prev = max(m.Info.Time.Created, m.Info.Time.Completed)
				if m.Info.Role == "assistant" && m.Info.ParentID == "" {
					t.Errorf("%s: assistant without parentID", tag)
				}
				for _, p := range raw.Messages[i].Parts {
					if p["sessionID"] != ex.ID || p["messageID"] != m.Info.ID {
						t.Errorf("%s: part ids %v", tag, p)
					}
					if mode == resume.ToolsParts && p["type"] == "tool" && p["tool"] == "shell" {
						t.Errorf("%s: v2 tool name in v1", tag)
					}
				}
			}
		}
	}
}
