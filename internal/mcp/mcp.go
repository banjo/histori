// Package mcp serves the index to agents over the Model Context Protocol.
// Tool names match Atuin's threads tools so existing prompts carry over.
package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/index"
	"github.com/banjo/histori/internal/model"
)

// Instructions is sent to clients at initialize.
const Instructions = brand.Name + " indexes the user's past AI agent sessions: opencode, and Hermes Agent " +
	"chats from Discord, Telegram, Slack and the CLI, across their machines. Use threads_search to find a past " +
	"conversation by topic, threads_list to browse recent ones (filter by platform, harness, host or the user's tags, e.g. a machine " +
	"tag like \"jobb\"), and " +
	"threads_read to read a transcript by uid, paging with offset/limit."

// MaxReadBytes caps one threads_read response.
const MaxReadBytes = 200 << 10

// Filter is the shared filter input.
type Filter struct {
	Harness  string   `json:"harness,omitempty" jsonschema:"only this harness: hermes or opencode"`
	Platform string   `json:"platform,omitempty" jsonschema:"only this platform: discord, telegram, slack, cli, oneshot, cron"`
	Host     string   `json:"host,omitempty" jsonschema:"only this host (name or id)"`
	Since    string   `json:"since,omitempty" jsonschema:"only activity since, e.g. 7d, 12h or 2026-12-01"`
	Limit    int      `json:"limit,omitempty" jsonschema:"maximum results"`
	All      bool     `json:"all,omitempty" jsonschema:"include cron sessions"`
	Tags     []string `json:"tags,omitempty" jsonschema:"only sessions carrying all of these tags"`
	AnyTags  []string `json:"any_tags,omitempty" jsonschema:"only sessions carrying at least one of these tags"`
	NotTags  []string `json:"not_tags,omitempty" jsonschema:"skip sessions carrying any of these tags"`
}

func (f Filter) toIndex(now time.Time) (index.Filter, error) {
	out := index.Filter{Harness: f.Harness, Platform: f.Platform, Host: f.Host, Limit: f.Limit, All: f.All,
		Tags: slices.Clone(f.Tags), AnyTags: slices.Clone(f.AnyTags), NotTags: slices.Clone(f.NotTags)}
	if err := out.NormalizeTags(); err != nil {
		return out, err
	}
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

// Service implements the tools over an index.
type Service struct {
	Index *index.Index
	Now   func() time.Time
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
		Description: "List past agent sessions, most recently active first. Cron sessions are hidden unless all is true or platform is cron."},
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
	return srv
}
