package claudecode

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/banjo/histori/internal/model"
)

// row is the part of a transcript line histori reads. Row types are
// mapped by a whitelist (see parser.line); everything else, including
// API request records, account rows, attachments and tool-result
// payloads, is never decoded beyond its type.
type row struct {
	Type           string `json:"type"`
	Subtype        string `json:"subtype"`
	UUID           string `json:"uuid"`
	SessionID      string `json:"sessionId"`
	Timestamp      string `json:"timestamp"`
	Cwd            string `json:"cwd"`
	GitBranch      string `json:"gitBranch"`
	Version        string `json:"version"`
	Entrypoint     string `json:"entrypoint"`
	PermissionMode string `json:"permissionMode"`
	RequestID      string `json:"requestId"`
	AgentID        string `json:"agentId"`
	ForkedFrom     *struct {
		SessionID string `json:"sessionId"`
	} `json:"forkedFrom"`
	IsMeta           bool            `json:"isMeta"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	Origin           *rowOrigin      `json:"origin"`
	Message          json.RawMessage `json:"message"`
	Content          json.RawMessage `json:"content"`
	Attachment       *attachment     `json:"attachment"`
}

type rowOrigin struct {
	Kind string `json:"kind"`
}

type attachment struct {
	Type        string `json:"type"`
	CommandMode string `json:"commandMode"`
	Prompt      string `json:"prompt"`
}

// apiMessage is row.message. Thinking signatures are not a field, so
// they are never decoded.
type apiMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   *struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// keptTypes are the row types the parser decodes.
var keptTypes = map[string]bool{"user": true, "assistant": true, "system": true, "attachment": true}

// rowType reads a line's "type" when the line starts with it, as the
// bookkeeping rows do (API requests, data-flow records, …): those are
// skipped without decoding. Message rows start with parentUuid; ok is
// false for them and they are decoded whole.
func rowType(line []byte) (typ string, ok bool) {
	rest, ok := bytes.CutPrefix(line, []byte(`{"type":"`))
	if !ok {
		return "", false
	}
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return "", false
	}
	return string(rest[:j]), true
}

// blocks decodes content that is a string or a list of blocks.
func blocks(raw json.RawMessage) (text string, bs []block, isString bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil, false
	}
	if raw[0] == '"' {
		_ = json.Unmarshal(raw, &text)
		return text, nil, true
	}
	_ = json.Unmarshal(raw, &bs)
	return "", bs, false
}

// parseTime reads an ISO timestamp; a bad one is the zero time.
func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

var (
	commandName = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	commandArgs = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	commandTags = regexp.MustCompile(`(?s)<command-(?:name|message|args)>.*?</command-(?:name|message|args)>`)
)

// stripReminders removes <system-reminder> spans (an unclosed one runs
// to the end of the text): harness context, not conversation.
func stripReminders(s string) string {
	const open, closeTag = "<system-reminder>", "</system-reminder>"
	for {
		i := strings.Index(s, open)
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], closeTag)
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+len(closeTag):]
	}
}

// cleanText strips reminders and turns a slash-command envelope into
// "/cmd args".
func cleanText(s string) string {
	s = stripReminders(s)
	if m := commandName.FindStringSubmatch(s); m != nil {
		cmd := strings.TrimSpace(m[1])
		if a := commandArgs.FindStringSubmatch(s); a != nil && strings.TrimSpace(a[1]) != "" {
			cmd += " " + strings.TrimSpace(a[1])
		}
		rest := strings.TrimSpace(commandTags.ReplaceAllString(s, ""))
		if rest != "" {
			cmd += "\n" + rest
		}
		s = cmd
	}
	return strings.TrimSpace(s)
}

// injected are prefixes of user-role text Claude Code writes itself.
var injected = []string{"<task-notification>", "<local-command-stdout>", "<local-command-stderr>",
	"<local-command-caveat>", "[Request interrupted"}

func isInjected(s string) bool {
	for _, p := range injected {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// joinText joins text blocks; images become a marker.
func joinText(bs []block) string {
	var parts []string
	for _, b := range bs {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// toolResultText is a tool_result's content: a string or text/image
// blocks.
func toolResultText(raw json.RawMessage) string {
	text, bs, isString := blocks(raw)
	if isString {
		return stripReminders(text)
	}
	return stripReminders(joinText(bs))
}

// group is an assistant message being assembled from consecutive lines
// with the same message.id.
type group struct {
	msgID string
	idx   int            // in parser.msgs
	calls map[string]int // tool call ID -> index in ToolCalls
	line  int            // index of its first line in the batch
}

// parser maps transcript lines to messages, in file order.
type parser struct {
	sessionUID string
	msgs       []model.Message
	open       *group
	st         *state
	// onGroup is called before the first line of a new assistant group
	// is counted, with that line's index (the rewind point).
	onGroup func(line int)
}

// line maps one complete transcript line (k is its index in the batch).
func (p *parser) line(k int, data []byte) {
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	typ, ok := rowType(data)
	if ok {
		p.st.observe(typ, data)
		if !keptTypes[typ] {
			return
		}
	}
	var r row
	if json.Unmarshal(data, &r) != nil {
		return
	}
	if !ok {
		typ = r.Type
		p.st.observe(typ, data)
	}
	if !keptTypes[typ] {
		return
	}
	var m apiMessage
	if typ == "assistant" {
		if json.Unmarshal(r.Message, &m) != nil {
			return
		}
		// The state snapshot for a rewind is taken before the first line
		// of a new message is counted.
		if p.newGroup(m.ID) && p.onGroup != nil {
			p.onGroup(k)
		}
	}
	p.st.observeRow(&r)
	switch typ {
	case "assistant":
		p.assistant(k, &r, &m)
	case "user":
		p.user(&r)
	case "system":
		p.system(&r)
	case "attachment":
		// A prompt typed while the agent was busy is queued as an
		// attachment; the other attachments are harness context.
		if a := r.Attachment; a != nil && a.Type == "queued_command" && a.CommandMode == "prompt" {
			if text := cleanText(a.Prompt); text != "" {
				p.close()
				p.add(model.Message{UID: r.UUID, Role: model.RoleUser, Text: text, Time: parseTime(r.Timestamp)})
			}
		}
	}
}

func (p *parser) add(m model.Message) {
	m.SessionUID = p.sessionUID
	p.msgs = append(p.msgs, m)
}

// close ends the open assistant group: a message that is not one of its
// tool results follows.
func (p *parser) close() { p.open = nil }

// newGroup reports whether an assistant line with message.id id starts
// a new message.
func (p *parser) newGroup(id string) bool { return p.open == nil || id == "" || p.open.msgID != id }

func (p *parser) assistant(k int, r *row, m *apiMessage) {
	if p.newGroup(m.ID) {
		p.add(model.Message{UID: r.UUID, Role: model.RoleAssistant, Time: parseTime(r.Timestamp)})
		p.open = &group{msgID: m.ID, idx: len(p.msgs) - 1, calls: map[string]int{}, line: k}
		p.st.assistantMessage(m)
	}
	msg := &p.msgs[p.open.idx]
	if m.Model != "" && m.Model != "<synthetic>" {
		msg.Model = m.Model
	}
	_, bs, _ := blocks(m.Content)
	for _, b := range bs {
		switch b.Type {
		case "text":
			if t := strings.TrimSpace(b.Text); t != "" {
				msg.Text = joinNonEmpty(msg.Text, t)
			}
		case "thinking":
			if t := strings.TrimSpace(b.Thinking); t != "" {
				msg.Reasoning = joinNonEmpty(msg.Reasoning, t)
			}
		case "tool_use":
			input := ""
			if len(b.Input) > 0 && string(b.Input) != "null" {
				input = string(b.Input)
			}
			p.open.calls[b.ID] = len(msg.ToolCalls)
			msg.ToolCalls = append(msg.ToolCalls, model.ToolCall{ID: b.ID, Name: b.Name, Input: input})
			p.st.call(b.ID, b.Name)
		}
	}
}

func joinNonEmpty(a, b string) string {
	if a == "" {
		return b
	}
	return a + "\n\n" + b
}

func (p *parser) user(r *row) {
	if r.IsMeta {
		return
	}
	ts := parseTime(r.Timestamp)
	text, bs, isString := blocks(messageContent(r.Message))
	if r.IsCompactSummary {
		if !isString {
			text = joinText(bs)
		}
		if text = strings.TrimSpace(stripReminders(text)); text != "" {
			p.close()
			p.add(model.Message{UID: r.UUID, Role: model.RoleSummary, Text: text, Time: ts})
		}
		return
	}
	if !isString {
		n := 0
		var texts []block
		for _, b := range bs {
			if b.Type != "tool_result" {
				texts = append(texts, b)
				continue
			}
			uid := r.UUID
			if n > 0 {
				uid += "#" + strconv.Itoa(n)
			}
			n++
			p.toolResult(uid, ts, b)
		}
		text = joinText(texts)
		if n > 0 && strings.TrimSpace(text) != "" {
			r.UUID += "#text"
		}
	}
	text = cleanText(text)
	if text == "" {
		return
	}
	role := model.RoleUser
	if isInjected(text) || (r.Origin != nil && r.Origin.Kind != "" && r.Origin.Kind != "human") {
		role = model.RoleSystem
	}
	p.close()
	p.add(model.Message{UID: r.UUID, Role: role, Text: text, Time: ts})
}

// messageContent returns message.content.
func messageContent(raw json.RawMessage) json.RawMessage {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m.Content
}

// toolResult adds a tool message and marks its call in the open group.
func (p *parser) toolResult(uid string, ts time.Time, b block) {
	status := "completed"
	if b.IsError {
		status = "error"
	}
	name := p.st.result(b.ToolUseID)
	if g := p.open; g != nil {
		if i, ok := g.calls[b.ToolUseID]; ok {
			p.msgs[g.idx].ToolCalls[i].Status = status
		} else {
			p.close() // a result for an older call: the group is done
		}
	}
	p.add(model.Message{UID: uid, Role: model.RoleTool, ToolCallID: b.ToolUseID, ToolName: name,
		Text: toolResultText(b.Content), Time: ts})
}

func (p *parser) system(r *row) {
	switch r.Subtype {
	case "local_command":
		var text string
		if json.Unmarshal(r.Content, &text) != nil {
			return
		}
		if text = cleanText(text); text != "" {
			p.close()
			p.add(model.Message{UID: r.UUID, Role: model.RoleSystem, Text: text, Time: parseTime(r.Timestamp)})
		}
	}
}
