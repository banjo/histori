package hermestest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
)

// Synthetic sizes a generated store. The defaults reproduce the shape of
// a real 832-session Hermes store (50 015 messages): tool output is about
// half of all message bytes, led by terminal, skill_view (the same skill
// files re-read over and over), web_search, read_file, web_extract and
// execute_code; write_file arguments carry whole files.
type Synthetic struct {
	Sessions int
	// TurnsPerSession is the number of user turns; each turn has 0-8 tool
	// calls, giving ~60 messages per session on average.
	TurnsPerSession int
	Seed            uint64
}

// DefaultSynthetic is the full-size store (~50k messages).
var DefaultSynthetic = Synthetic{Sessions: 832, TurnsPerSession: 5, Seed: 1}

// synthTool is one tool's call frequency and size distribution.
type synthTool struct {
	name   string
	weight int
	// output and input are median sizes in bytes; sizes vary log-normally
	// up to max.
	output, input, max int
}

// Medians are chosen so the per-session means (log-normal, sigma 1.1:
// mean ≈ 1.8 × median, before the caps) match the real store's bytes per
// session: terminal ~30 KB, skill_view ~22 KB, web_search ~21 KB,
// read_file ~9 KB, web_extract ~6 KB, execute_code ~5 KB.
var synthTools = []synthTool{
	{"terminal", 30, 2500, 120, 200 << 10},
	{"search_files", 12, 2500, 100, 40 << 10},
	{"read_file", 10, 2200, 80, 90 << 10},
	{"patch", 10, 300, 1100, 16 << 10},
	{"skill_view", 6, 0, 40, 0}, // output: one of the skill blobs
	{"web_search", 6, 13000, 90, 80 << 10},
	{"write_file", 6, 40, 4500, 66 << 10},
	{"execute_code", 4, 2900, 900, 60 << 10},
	{"web_extract", 2, 5500, 100, 100 << 10},
	{"todo", 6, 500, 300, 4 << 10},
	{"memory", 4, 400, 300, 4 << 10},
	{"delegate_task", 4, 900, 600, 8 << 10},
}

var synthWords = strings.Fields(`the a to of and in is it for on that with this be as are was by not or from at have an but
we can if you will all your use file test run error build go config server session index search message tool output
input pods kubectl deploy docker image function return value string int nil struct package import func type query
result table column database sqlite hermes opencode atuin sync record payload encrypt decrypt key token release
install update version check status running stopped failed passed main branch commit merge review discord telegram
thread channel user agent model prompt context window memory skill budget invoice report schedule weather`)

type synth struct {
	r      *rand.Rand
	skills []string
	total  int
}

func (g *synth) words(n int) string {
	var b strings.Builder
	b.Grow(n + 16)
	for b.Len() < n {
		b.WriteString(synthWords[g.r.IntN(len(synthWords))])
		switch g.r.IntN(14) {
		case 0:
			b.WriteString(".\n")
		case 1:
			b.WriteString(", ")
		default:
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// lines is terminal/file-like output: short lines with paths and numbers.
func (g *synth) lines(n int) string {
	var b strings.Builder
	b.Grow(n + 64)
	for b.Len() < n {
		fmt.Fprintf(&b, "%s/%s.go:%d: %s %d\n", synthWords[g.r.IntN(len(synthWords))], synthWords[g.r.IntN(len(synthWords))],
			g.r.IntN(900)+1, g.words(20+g.r.IntN(50)), g.r.IntN(100000))
	}
	return b.String()
}

// size draws a log-normal size around median, capped at max.
func (g *synth) size(median, max int) int {
	if median <= 0 {
		return 0
	}
	v := float64(median) * math.Exp(g.r.NormFloat64()*1.1)
	n := int(v)
	if n < 8 {
		n = 8
	}
	if max > 0 && n > max {
		n = max
	}
	return n
}

func (g *synth) tool() synthTool {
	if g.total == 0 {
		for _, t := range synthTools {
			g.total += t.weight
		}
	}
	n := g.r.IntN(g.total)
	for _, t := range synthTools {
		if n < t.weight {
			return t
		}
		n -= t.weight
	}
	return synthTools[0]
}

func (g *synth) call(t synthTool) (args map[string]any, output string) {
	switch t.name {
	case "terminal":
		return map[string]any{"command": g.words(g.size(t.input, 2000))}, g.lines(g.size(t.output, t.max))
	case "read_file", "search_files":
		return map[string]any{"path": "/srv/" + g.words(20), "pattern": g.words(10)}, g.lines(g.size(t.output, t.max))
	case "skill_view":
		return map[string]any{"name": synthWords[g.r.IntN(30)]}, g.skills[g.r.IntN(len(g.skills))]
	case "write_file":
		return map[string]any{"path": "/srv/app/" + synthWords[g.r.IntN(len(synthWords))] + ".go",
			"content": g.lines(g.size(t.input, t.max))}, "Wrote file successfully."
	case "patch":
		return map[string]any{"path": "/srv/app/main.go", "old": g.lines(g.size(t.input/2, t.max)),
			"new": g.lines(g.size(t.input/2, t.max))}, g.words(g.size(t.output, t.max))
	case "execute_code":
		return map[string]any{"code": g.lines(g.size(t.input, t.max))}, g.lines(g.size(t.output, t.max))
	default:
		return map[string]any{"query": g.words(g.size(t.input, 4000))}, g.words(g.size(t.output, t.max))
	}
}

// Generate fills an empty Create'd state.db with a synthetic store. It is
// deterministic for a seed. It returns the number of messages written.
func Generate(db *sql.DB, o Synthetic) (int, error) {
	g := &synth{r: rand.New(rand.NewPCG(o.Seed, 0x5eed))}
	// ~25 skill files of 4-32 KiB that sessions keep re-reading.
	for i := 0; i < 25; i++ {
		g.skills = append(g.skills, "# Skill "+synthWords[i]+"\n"+g.words(4<<10+g.r.IntN(28<<10)))
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO schema_version (version) VALUES (35)`); err != nil {
		return 0, err
	}
	sources := []string{"discord", "discord", "discord", "telegram", "cli", "slack", "subagent"}
	n := 0
	start := 1797500000.0
	for s := 0; s < o.Sessions; s++ {
		id := fmt.Sprintf("20261201_%06d_syn%05d", s, s)
		t := start + float64(s)*600
		var msgs [][]any
		add := func(uid, role, content, callID, calls, tool, reasoning string) {
			t += 2
			msgs = append(msgs, []any{id, uid, role, content, nullable(callID), nullable(calls), nullable(tool), t, nullable(reasoning)})
		}
		for turn := 0; turn < o.TurnsPerSession; turn++ {
			add(fmt.Sprintf("%s-u%d", id, turn), "user", g.words(g.size(200, 8000)), "", "", "", "")
			calls := g.r.IntN(9) + 1
			for c := 0; c < calls; c++ {
				tl := g.tool()
				args, out := g.call(tl)
				a, _ := json.Marshal(args)
				callID := fmt.Sprintf("call_%d_%d_%d", s, turn, c)
				cj, _ := json.Marshal([]map[string]any{{"id": callID, "type": "function",
					"function": map[string]any{"name": tl.name, "arguments": string(a)}}})
				add(fmt.Sprintf("%s-a%d-%d", id, turn, c), "assistant", g.words(g.size(60, 2000)), "", string(cj), "",
					g.words(g.size(200, 8000)))
				add(fmt.Sprintf("%s-t%d-%d", id, turn, c), "tool", out, callID, "", tl.name, "")
			}
			add(fmt.Sprintf("%s-f%d", id, turn), "assistant", g.words(g.size(500, 6000)), "", "", "", g.words(g.size(200, 4000)))
		}
		if _, err := tx.Exec(`INSERT INTO sessions (id, source, title, started_at, last_activity_at, message_count, model)
			VALUES (?, ?, ?, ?, ?, ?, 'claude-opus')`, id, sources[s%len(sources)], "Synthetic "+g.words(30), start+float64(s)*600, t,
			len(msgs)); err != nil {
			return 0, err
		}
		for _, m := range msgs {
			if _, err := tx.Exec(`INSERT INTO messages (session_id, message_uid, role, content, tool_call_id, tool_calls,
				tool_name, timestamp, reasoning) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, m...); err != nil {
				return 0, err
			}
		}
		n += len(msgs)
	}
	return n, tx.Commit()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
