// Package mcp serves the index to agents over the Model Context Protocol.
// Tool names match Atuin's threads tools so existing prompts carry over.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
	"github.com/banjo/histori/internal/policy"
	"github.com/banjo/histori/internal/resume"
)

// Instructions is sent to clients at initialize.
const Instructions = brand.Name + " indexes the user's past AI agent sessions: opencode, Claude Code, pi, and Hermes Agent " +
	"chats from Discord, Telegram, Slack and the CLI, across their machines. Use threads_search to find a past " +
	"conversation by topic, threads_list to browse recent ones (filter by platform, harness, host, the user's tags, e.g. a machine " +
	"tag like \"jobb\", repo, branch, cwd, model, or origin: \"local\" for sessions created on this machine, \"remote\" for the " +
	"others; every result carries local: true|false), " +
	"threads_read to read a transcript by uid, paging with offset/limit. threads_resume prepares continuing a session " +
	"in opencode (or Hermes): it returns the " + brand.Name + " resume command for the user to run, with the size of the " +
	"import, and changes nothing."

// MaxReadBytes caps one threads_read response.
const MaxReadBytes = 200 << 10

// Filter is the shared filter input.
type Filter struct {
	Harness  string   `json:"harness,omitempty" jsonschema:"only this harness: hermes, opencode, claudecode or pi"`
	Platform string   `json:"platform,omitempty" jsonschema:"only this platform: discord, telegram, slack, cli, oneshot, cron"`
	Host     string   `json:"host,omitempty" jsonschema:"only this host (name or id)"`
	Since    string   `json:"since,omitempty" jsonschema:"only activity since, e.g. 7d, 12h or 2026-12-01"`
	Limit    int      `json:"limit,omitempty" jsonschema:"maximum results"`
	All      bool     `json:"all,omitempty" jsonschema:"include cron sessions and sessions without messages"`
	Tags     []string `json:"tags,omitempty" jsonschema:"only sessions carrying all of these tags"`
	AnyTags  []string `json:"any_tags,omitempty" jsonschema:"only sessions carrying at least one of these tags"`
	NotTags  []string `json:"not_tags,omitempty" jsonschema:"skip sessions carrying any of these tags"`
	Origin   string   `json:"origin,omitempty" jsonschema:"local: only sessions created on this machine; remote: only sessions created on another"`
	Repo     string   `json:"repo,omitempty" jsonschema:"only sessions in this git repo: repo ID (github.com/owner/name), its name, a path or a base name"`
	Branch   string   `json:"branch,omitempty" jsonschema:"only sessions on this git branch"`
	Cwd      string   `json:"cwd,omitempty" jsonschema:"only sessions whose working directory is this one or below it"`
	Model    string   `json:"model,omitempty" jsonschema:"only sessions whose model contains this, ignoring case, . and _"`
}

func (f Filter) toIndex(now time.Time) (index.Filter, error) {
	out := index.Filter{Harness: f.Harness, Platform: f.Platform, Host: f.Host, Limit: f.Limit, All: f.All,
		Tags: slices.Clone(f.Tags), AnyTags: slices.Clone(f.AnyTags), NotTags: slices.Clone(f.NotTags),
		Repo: f.Repo, Branch: f.Branch, Cwd: f.Cwd, Model: f.Model}
	if err := out.NormalizeTags(); err != nil {
		return out, err
	}
	origin, err := index.ParseOrigin(f.Origin)
	if err != nil {
		return out, err
	}
	out.Origin = origin
	if f.Since != "" {
		t, err := index.ParseSince(f.Since, now)
		if err != nil {
			return out, err
		}
		out.Since = t
	}
	return out, nil
}

// SearchIn is threads_search's input.
type SearchIn struct {
	Query string `json:"query" jsonschema:"search terms; all must match"`
	Filter
}

// SearchOut is threads_search's output.
type SearchOut struct {
	Hits []index.Hit `json:"hits"`
}

// ListOut is threads_list's output.
type ListOut struct {
	Sessions []index.SessionInfo `json:"sessions"`
}

// ReadIn is threads_read's input.
type ReadIn struct {
	UID    string `json:"uid" jsonschema:"session uid, uid prefix or native id"`
	Offset int    `json:"offset,omitempty" jsonschema:"first message index"`
	Limit  int    `json:"limit,omitempty" jsonschema:"maximum messages (default 100)"`
}

// ReadOut is threads_read's output.
type ReadOut struct {
	Session    index.SessionInfo `json:"session"`
	Messages   []model.Message   `json:"messages"`
	Offset     int               `json:"offset"`
	NextOffset int               `json:"next_offset,omitempty"`
	Total      int               `json:"total"`
	Truncated  bool              `json:"truncated,omitempty"`
}

// ResumeIn is threads_resume's input. The options are those of
// `histori resume`.
type ResumeIn struct {
	UID        string `json:"uid" jsonschema:"session uid, uid prefix or native id"`
	In         string `json:"in,omitempty" jsonschema:"harness to continue in: opencode or hermes (default: the configured [resume] target)"`
	Last       int    `json:"last,omitempty" jsonschema:"keep only the last N user turns"`
	MaxTokens  *int   `json:"max_tokens,omitempty" jsonschema:"drop the oldest turns until the estimate fits; 0 for no limit (default: the configured [resume] max_tokens)"`
	Tools      string `json:"tools,omitempty" jsonschema:"tool calls: text (default), parts or drop"`
	ToolOutput string `json:"tool_output,omitempty" jsonschema:"tool output: full, clip:N (default clip:2048), summary or drop"`
}

// ResumeOut is threads_resume's output.
type ResumeOut struct {
	// Command is the shell command that resumes the session; Argv is the
	// same as a list.
	Command string   `json:"command"`
	Argv    []string `json:"argv"`
	// Action is what the command will do: "launch" (open in place),
	// "import" (import a new copy) or "existing" (open the earlier
	// import named by AlreadyResumedAs).
	Action   string `json:"action"`
	Harness  string `json:"harness"`
	Source   string `json:"source"`
	Messages int    `json:"messages,omitempty"`
	Omitted  int    `json:"omitted,omitempty"`
	// EstimateTokens is the estimated size of a new import.
	EstimateTokens int `json:"estimate_tokens,omitempty"`
	// AlreadyResumedAs is the uid of an earlier import that the command
	// reopens; add --new to the command for a fresh copy.
	AlreadyResumedAs       string `json:"already_resumed_as,omitempty"`
	AlreadyResumedNativeID string `json:"already_resumed_native_id,omitempty"`
}

// Service implements the tools over an index.
type Service struct {
	Index *index.Index
	Now   func() time.Time
	// HostID is this machine's id ("" before the first ingest): sessions
	// of this host open in place, earlier imports are found on it.
	HostID string
	// ResumeTarget and ResumeMaxTokens are the [resume] defaults.
	ResumeTarget    string
	ResumeMaxTokens int
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Search implements threads_search.
func (s *Service) Search(ctx context.Context, in SearchIn) (SearchOut, error) {
	f, err := in.Filter.toIndex(s.now())
	if err != nil {
		return SearchOut{}, err
	}
	hits, err := s.Index.Search(ctx, in.Query, f)
	if hits == nil {
		hits = []index.Hit{}
	}
	return SearchOut{Hits: hits}, err
}

// List implements threads_list.
func (s *Service) List(ctx context.Context, in Filter) (ListOut, error) {
	f, err := in.toIndex(s.now())
	if err != nil {
		return ListOut{}, err
	}
	list, err := s.Index.List(ctx, f)
	if list == nil {
		list = []index.SessionInfo{}
	}
	return ListOut{Sessions: list}, err
}

// Read implements threads_read: a page of messages, cut short so the
// response stays under MaxReadBytes.
func (s *Service) Read(ctx context.Context, in ReadIn) (ReadOut, error) {
	uid, err := s.Index.Resolve(ctx, in.UID)
	if err != nil {
		return ReadOut{}, err
	}
	info, err := s.Index.Session(ctx, uid)
	if err != nil {
		return ReadOut{}, err
	}
	limit := in.Limit
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	offset := max(in.Offset, 0)
	msgs, err := s.Index.Messages(ctx, uid, offset, limit)
	if err != nil {
		return ReadOut{}, err
	}
	out := ReadOut{Session: info, Offset: offset, Total: info.MessageCount, Messages: []model.Message{}}
	base, _ := json.Marshal(out)
	size := len(base)
	for _, m := range msgs {
		b, _ := json.Marshal(m)
		if size+len(b) > MaxReadBytes {
			if len(out.Messages) > 0 {
				out.Truncated = true
				break
			}
			// A single oversized message: shorten it to fit.
			m = shrink(m, MaxReadBytes-size-1024)
			b, _ = json.Marshal(m)
			out.Truncated = true
		}
		size += len(b) + 1
		out.Messages = append(out.Messages, m)
	}
	if next := offset + len(out.Messages); next < info.MessageCount {
		out.NextOffset = next
	}
	return out, nil
}

// Resume implements threads_resume: it works out what `histori resume`
// would do and how large an import would be, without importing,
// launching or ingesting anything.
func (s *Service) Resume(ctx context.Context, in ResumeIn) (ResumeOut, error) {
	uid, err := s.Index.Resolve(ctx, in.UID)
	if err != nil {
		return ResumeOut{}, err
	}
	si, err := s.Index.Session(ctx, uid)
	if err != nil {
		return ResumeOut{}, err
	}
	target := in.In
	if target == "" {
		target = s.ResumeTarget
	}
	if target == "" {
		target = string(model.HarnessOpencode)
	}
	if target != string(model.HarnessOpencode) && target != string(model.HarnessHermes) {
		return ResumeOut{}, fmt.Errorf("unknown harness %q for in (opencode, hermes)", target)
	}
	if in.Last < 0 || (in.MaxTokens != nil && *in.MaxTokens < 0) {
		return ResumeOut{}, errors.New("last and max_tokens must not be negative")
	}
	argv := []string{brand.Name, "resume", uid, "--in", target}
	out := ResumeOut{Harness: target, Source: uid}
	native := si.Harness == model.Harness(target) && s.HostID != "" && si.HostID == s.HostID &&
		(si.Harness != model.HarnessOpencode || si.Profile == model.DefaultProfile)
	if native {
		out.Action = "launch"
		out.Argv, out.Command = argv, shellJoin(argv)
		return out, nil
	}
	if target != string(model.HarnessOpencode) {
		return ResumeOut{}, fmt.Errorf("%s is a %s session of %s; %s can only open %s sessions of this machine in place "+
			"and cannot import into %s. Use in: opencode", uid, si.Harness, si.HostName, brand.Name, target, target)
	}
	po := resume.Options{Tools: in.Tools, Last: in.Last, MaxTokens: s.ResumeMaxTokens}
	if in.ToolOutput != "" {
		if po.ToolOutput, err = policy.ParseMode(in.ToolOutput); err != nil {
			return ResumeOut{}, fmt.Errorf("tool_output: %w", err)
		}
		argv = append(argv, "--tool-output", in.ToolOutput)
	}
	if in.Tools != "" {
		argv = append(argv, "--tools", in.Tools)
	}
	if in.Last > 0 {
		argv = append(argv, "--last", strconv.Itoa(in.Last))
	}
	if in.MaxTokens != nil {
		po.MaxTokens = *in.MaxTokens
		argv = append(argv, "--max-tokens", strconv.Itoa(*in.MaxTokens))
	}
	t, err := resume.Prepare(ctx, s.Index, uid, po)
	if err != nil {
		return ResumeOut{}, err
	}
	out.Action, out.Messages, out.Omitted, out.EstimateTokens = "import", len(t.Turns)+1, t.Omitted, t.EstTokens
	if s.HostID != "" {
		prev, ok, err := resume.Previous(ctx, s.Index, uid, s.HostID, model.HarnessOpencode)
		if err != nil {
			return ResumeOut{}, err
		}
		if ok {
			out.Action, out.AlreadyResumedAs, out.AlreadyResumedNativeID = "existing", prev.UID, prev.NativeID
		}
	}
	out.Argv, out.Command = argv, shellJoin(argv)
	return out, nil
}

// shellJoin joins argv for a POSIX shell, quoting words that need it.
func shellJoin(argv []string) string {
	words := make([]string, len(argv))
	for i, w := range argv {
		if w != "" && strings.Trim(w, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:=@,+") == "" {
			words[i] = w
		} else {
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// shrink cuts a message's text fields so its JSON is about budget bytes.
func shrink(m model.Message, budget int) model.Message {
	cut := func(s string, n int) string {
		if len(s) <= n {
			return s
		}
		for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
			n--
		}
		return s[:n] + "…[truncated for this response]"
	}
	per := max(budget/(3+2*len(m.ToolCalls)), 256)
	m.Text, m.Reasoning = cut(m.Text, per), cut(m.Reasoning, per)
	calls := make([]model.ToolCall, len(m.ToolCalls))
	for i, c := range m.ToolCalls {
		c.Input, c.Output = cut(c.Input, per), cut(c.Output, per)
		calls[i] = c
	}
	m.ToolCalls = calls
	return m
}

// NewServer builds the MCP server. Run it with
// srv.Run(ctx, &sdk.StdioTransport{}).
func NewServer(s *Service, version string) *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: brand.Name, Title: brand.Name + " session history", Version: version},
		&sdk.ServerOptions{Instructions: Instructions})
	ro := &sdk.ToolAnnotations{ReadOnlyHint: true}
	sdk.AddTool(srv, &sdk.Tool{Name: "threads_search", Annotations: ro,
		Description: "Full-text search (BM25) over past agent sessions: messages, tool calls and titles. Returns the best hit per session with a snippet."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in SearchIn) (*sdk.CallToolResult, SearchOut, error) {
			out, err := s.Search(ctx, in)
			return nil, out, err
		})
	sdk.AddTool(srv, &sdk.Tool{Name: "threads_list", Annotations: ro,
		Description: "List past agent sessions, most recently active first. Cron sessions are hidden unless all is true or platform is cron; sessions without messages unless all is true."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in Filter) (*sdk.CallToolResult, ListOut, error) {
			out, err := s.List(ctx, in)
			return nil, out, err
		})
	sdk.AddTool(srv, &sdk.Tool{Name: "threads_read", Annotations: ro,
		Description: "Read a session transcript by uid (or prefix). Pages with offset/limit; each response is capped at 200 KB, use next_offset to continue."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in ReadIn) (*sdk.CallToolResult, ReadOut, error) {
			out, err := s.Read(ctx, in)
			return nil, out, err
		})
	sdk.AddTool(srv, &sdk.Tool{Name: "threads_resume", Annotations: ro,
		Description: "Prepare continuing a session in opencode (default) or Hermes. Returns the `" + brand.Name + " resume` command " +
			"for the user to run in a terminal, what it will do (launch in place, import a copy, or reopen an earlier import), " +
			"and the size of the import (messages, omitted turns, estimated tokens). Imports and launches nothing."},
		func(ctx context.Context, _ *sdk.CallToolRequest, in ResumeIn) (*sdk.CallToolResult, ResumeOut, error) {
			out, err := s.Resume(ctx, in)
			return nil, out, err
		})
	return srv
}
