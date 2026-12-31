package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// The conversation of a Codex thread: its stored items, read with
// thread/items/list newest first. An item is there once it completed; a running
// turn shows from the turn list. Never thread/read with turns.
const (
	// liveItems is how many items a live read lists.
	liveItems = 20
	// maxListItems is the app-server's page bound for thread/items/list.
	maxListItems = 100
	// detailPages bounds the pages Item lists to find one item of a turn.
	detailPages      = 5
	conversationPoll = 2 * time.Second
	// tailOrder is the newest tail item's order: older items count down
	// from it, live items up.
	tailOrder = int64(1) << 40
)

// Unavailable reasons, short words for the owner.
const (
	legacyThread   = "Conversation not available for this thread."
	unknownAddress = "Conversation not available: Cuejack does not know the CODEX_HOME of this thread."
	noReader       = "Conversation not available: Cuejack could not start codex to read this thread."
)

// embeddedQueue is what the page says of a thread no shared app-server has
// loaded: the owner's messages wait in Codex's own queue, and only the place
// that runs it stops a turn. That place is the TUI or the Codex app, and
// Cuejack has no evidence of which, so the words name neither. afterInterrupt
// is its detail while the newest turn ended interrupted: Codex then starts no
// queued message until the next typed prompt ends a turn.
var embeddedQueue = harness.InputQueue{
	Note:    "This Codex runs in its own process (cmux, a terminal or the Codex app). Messages wait until it is idle; stop it where it runs.",
	Pending: "Queued · runs when Codex is idle",
}

const afterInterrupt = "After an interrupted turn, Codex waits for the next prompt typed where the thread runs."

// itemEntry is one thread/items/list entry: an item with its turn.
type itemEntry struct {
	TurnID        string          `json:"turnId"`
	Item          json.RawMessage `json:"item"`
	CompletedAtMs *int64          `json:"completedAtMs"`
	StartedAtMs   *int64          `json:"startedAtMs"`
	decoded       codexItem
	decodedOK     bool
	key           string
}

type itemsPage struct {
	Data       []itemEntry `json:"data"`
	NextCursor *string     `json:"nextCursor"`
}

// codexItem is the part of a ThreadItem Cuejack shows
// (app-server-protocol v2/item.rs ThreadItem).
type codexItem struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	ClientID string `json:"clientId"`
	Content  []struct {
		Type string `json:"type"`
		Text string `json:"text"`
		URL  string `json:"url"`
		Path string `json:"path"`
	} `json:"content"`
	Text             string          `json:"text"`
	Summary          []string        `json:"summary"`
	Command          json.RawMessage `json:"command"`
	Cwd              string          `json:"cwd"`
	Status           string          `json:"status"`
	AggregatedOutput *string         `json:"aggregatedOutput"`
	ExitCode         *int            `json:"exitCode"`
	Changes          []struct {
		Path string `json:"path"`
		Kind struct {
			Type     string `json:"type"`
			MovePath string `json:"move_path"`
		} `json:"kind"`
		Diff *string `json:"diff"`
	} `json:"changes"`
	Server       string          `json:"server"`
	Tool         json.RawMessage `json:"tool"`
	Arguments    json.RawMessage `json:"arguments"`
	Result       json.RawMessage `json:"result"`
	Error        json.RawMessage `json:"error"`
	ContentItems json.RawMessage `json:"contentItems"`
	Success      *bool           `json:"success"`
	Query        string          `json:"query"`
	Review       string          `json:"review"`
	Prompt       *string         `json:"prompt"`
	// Path is a viewed image's; SavedPath and RevisedPrompt a generated
	// image's.
	Path          string  `json:"path"`
	SavedPath     string  `json:"savedPath"`
	RevisedPrompt *string `json:"revisedPrompt"`
	// Source and CommandActions are a command's: who started it, and Codex's
	// own parse of it. Action is a web search's.
	Source         string `json:"source"`
	CommandActions []struct {
		Type string `json:"type"`
		Path string `json:"path"`
	} `json:"commandActions"`
	Action json.RawMessage `json:"action"`
	// ReceiverThreadIDs are the threads of a collaboration call; Kind and
	// AgentThreadID a sub-agent activity's.
	ReceiverThreadIDs []string `json:"receiverThreadIds"`
	Kind              string   `json:"kind"`
	AgentThreadID     string   `json:"agentThreadId"`
}

// openConversation connects for one read, given back when it returns, or says
// why the thread has no conversation here: the shared app-server of the
// thread's CODEX_HOME when one answers, else Cuejack's private one, which reads
// the stored thread whoever runs it.
func (p Plugin) openConversation(ctx context.Context, t harness.Target) (*session, string) {
	a, err := address(t.Address)
	if err != nil {
		return nil, unknownAddress
	}
	if s, err := open(ctx, a.CodexHome, t.Native); err == nil {
		s.target = t
		return s, ""
	}
	if p.bells == nil {
		return nil, noReader
	}
	c, err := p.bells.private.lease(ctx, a.CodexHome)
	if err != nil {
		return nil, noReader
	}
	return &session{c: c, thread: t.Native, socket: "Cuejack's codex app-server for " + a.CodexHome, target: t}, ""
}

// state reads whether the thread waits on its user (thread/read without turns)
// and its newest turn (thread/turns/list, one, descending).
func (s *session) state(ctx context.Context, page *harness.ConversationPage) error {
	v, err := s.read(ctx, false)
	if err != nil {
		return err
	}
	loaded := v.Thread.Status.Type != "notLoaded"
	if loaded {
		page.WaitingOnUser = v.Thread.Status.Type == "active" && len(v.Thread.Status.ActiveFlags) > 0
	} else {
		q := embeddedQueue
		page.Queue = &q
	}
	var turns struct {
		Data []turnInfo `json:"data"`
	}
	if err := s.c.Call(ctx, "thread/turns/list", map[string]any{"threadId": s.thread, "limit": 1, "sortDirection": "desc"}, &turns); err != nil {
		return err
	}
	// Keep the same repair interval while open, also at idle: a short turn
	// can start and end between reads when its change hint is lost.
	page.Poll = conversationPoll
	if len(turns.Data) == 0 || turns.Data[0].ID == "" {
		return nil
	}
	newest := turns.Data[0]
	switch rep, reported := loadReport(s.target); {
	case loaded:
		page.Turn = &harness.Turn{ID: newest.ID, Running: newest.Status == "inProgress"}
	case newest.CompletedAt != 0:
		page.Turn = &harness.Turn{ID: newest.ID}
		if newest.Status == "interrupted" {
			page.Queue.Detail = afterInterrupt
		}
	case reported && rep.Turn == newest.ID && rep.State != "":
		page.Turn = &harness.Turn{ID: newest.ID, Running: rep.State == stateWorking || rep.State == stateWaiting}
	default:
		// Started, no end stored, no hook of its own: running, or its
		// process ended. Unknown: no turn.
		return nil
	}
	return nil
}

// list reads one page of items, newest first. A legacy thread, whose store
// cannot list items, says so; nothing falls back to full history.
func (s *session) list(ctx context.Context, params map[string]any, page *harness.ConversationPage) (itemsPage, error) {
	params["threadId"], params["sortDirection"] = s.thread, "desc"
	var out itemsPage
	err := s.c.Call(ctx, "thread/items/list", params, &out)
	var ce *callError
	if errors.As(err, &ce) && ce.code == -32601 {
		page.Unavailable = legacyThread
		return out, nil
	}
	if err != nil {
		return out, err
	}
	for i := range out.Data {
		e := &out.Data[i]
		e.decodedOK = json.Unmarshal(e.Item, &e.decoded) == nil && e.decoded.ID != ""
		e.key = itemKey(e.TurnID, e.decoded.ID)
	}
	return out, nil
}

// itemKey is an item's id: its turn's and its own, as the page and Item
// name it.
func itemKey(turn, item string) string {
	enc := base64.RawURLEncoding
	return "x" + enc.EncodeToString([]byte(turn)) + "." + enc.EncodeToString([]byte(item))
}

func parseItemKey(id string) (string, string, bool) {
	a, b, ok := strings.Cut(strings.TrimPrefix(id, "x"), ".")
	turn, err1 := base64.RawURLEncoding.DecodeString(a)
	item, err2 := base64.RawURLEncoding.DecodeString(b)
	if !strings.HasPrefix(id, "x") || !ok || err1 != nil || err2 != nil || len(turn) == 0 || len(item) == 0 {
		return "", "", false
	}
	return string(turn), string(item), true
}

// Cursors: "b<order>.<nextCursor>" for an older page, "l<order>.<key>" for
// a live read after the newest item shown (key empty when none was).
func olderCursor(order int64, next *string) string {
	if next == nil || *next == "" {
		return ""
	}
	return "b" + strconv.FormatInt(order, 10) + "." + *next
}

func parseCodexCursor(c, kind string) (int64, string, bool) {
	a, b, ok := strings.Cut(strings.TrimPrefix(c, kind), ".")
	n, err := strconv.ParseInt(a, 10, 64)
	return n, b, strings.HasPrefix(c, kind) && ok && err == nil
}

// Tail reads the thread's newest items.
func (p Plugin) Tail(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s, why := p.openConversation(ctx, t)
	if s == nil {
		return harness.ConversationPage{Unavailable: why}, nil
	}
	defer s.Close()
	return s.tail(ctx, q.Limit)
}

func (s *session) tail(ctx context.Context, limit int) (harness.ConversationPage, error) {
	page := harness.ConversationPage{Items: []harness.ConversationItem{}}
	if err := s.state(ctx, &page); err != nil || page.Unavailable != "" {
		return page, err
	}
	list, err := s.list(ctx, map[string]any{"limit": min(max(limit, 1), maxListItems)}, &page)
	if err != nil || page.Unavailable != "" {
		return page, err
	}
	page.Items = items(list.Data, tailOrder)
	page.Before = olderCursor(tailOrder-int64(len(list.Data))+1, list.NextCursor)
	key := ""
	if len(list.Data) > 0 {
		key = list.Data[0].key
	}
	page.After = "l" + strconv.FormatInt(tailOrder, 10) + "." + key
	return page, nil
}

// Before reads the items before an opaque cursor of the app-server.
func (p Plugin) Before(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	order, next, ok := parseCodexCursor(q.Cursor, "b")
	if !ok || next == "" {
		return harness.ConversationPage{}, errors.New("cursor is not a conversation cursor; start again without one")
	}
	s, why := p.openConversation(ctx, t)
	if s == nil {
		return harness.ConversationPage{Unavailable: why}, nil
	}
	defer s.Close()
	page := harness.ConversationPage{Items: []harness.ConversationItem{}}
	if err := s.state(ctx, &page); err != nil || page.Unavailable != "" {
		return page, err
	}
	list, err := s.list(ctx, map[string]any{"limit": min(max(q.Limit, 1), maxListItems), "cursor": next}, &page)
	if err != nil || page.Unavailable != "" {
		return page, err
	}
	page.Items = items(list.Data, order-1)
	page.Before = olderCursor(order-int64(len(list.Data)), list.NextCursor)
	return page, nil
}

// After lists the newest liveItems items and gives those newer than the
// cursor's item, upserted by id. When the cursor's item is not among them
// (more changed, or the history moved), the page is a fresh tail.
func (p Plugin) After(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	order, known, ok := parseCodexCursor(q.Cursor, "l")
	if !ok {
		return harness.ConversationPage{}, errors.New("cursor is not a conversation cursor; start again without one")
	}
	s, why := p.openConversation(ctx, t)
	if s == nil {
		return harness.ConversationPage{Unavailable: why}, nil
	}
	defer s.Close()
	page := harness.ConversationPage{Items: []harness.ConversationItem{}}
	if err := s.state(ctx, &page); err != nil || page.Unavailable != "" {
		return page, err
	}
	list, err := s.list(ctx, map[string]any{"limit": liveItems}, &page)
	if err != nil || page.Unavailable != "" {
		return page, err
	}
	fresh := -1 // the number of items newer than the known one
	for i, e := range list.Data {
		if e.key == known && known != "" {
			fresh = i
			break
		}
	}
	if fresh < 0 && known == "" && (list.NextCursor == nil || *list.NextCursor == "") {
		fresh = len(list.Data) // nothing was shown, and all of it is here
	}
	if fresh < 0 || fresh > q.Limit {
		tail, err := s.tail(ctx, q.Limit)
		tail.Reset = true
		return tail, err
	}
	page.Items = items(list.Data[:fresh], order+int64(fresh))
	key := known
	if fresh > 0 {
		key = list.Data[0].key
	}
	page.After = "l" + strconv.FormatInt(order+int64(fresh), 10) + "." + key
	return page, nil
}

// Item reads a tool item's input and output: its turn's items are listed,
// newest first, up to detailPages pages, to find it.
func (p Plugin) Item(ctx context.Context, t harness.Target, _ harness.ConversationQuery, id string) (harness.ConversationTool, bool, error) {
	turn, item, ok := parseItemKey(id)
	if !ok {
		return harness.ConversationTool{}, false, nil
	}
	s, why := p.openConversation(ctx, t)
	if s == nil {
		return harness.ConversationTool{}, false, errors.New(why)
	}
	defer s.Close()
	e, ok, err := s.find(ctx, turn, item)
	if err != nil || !ok {
		return harness.ConversationTool{}, false, err
	}
	it := convert(e, 0)
	if it.Tool == nil {
		return harness.ConversationTool{}, false, nil
	}
	return *it.Tool, true, nil
}

// find lists an item's turn, newest first, up to detailPages pages, for
// the item.
func (s *session) find(ctx context.Context, turn, item string) (itemEntry, bool, error) {
	var page harness.ConversationPage
	cursor := ""
	for range detailPages {
		params := map[string]any{"turnId": turn, "limit": maxListItems}
		if cursor != "" {
			params["cursor"] = cursor
		}
		list, err := s.list(ctx, params, &page)
		if err != nil {
			return itemEntry{}, false, err
		}
		if page.Unavailable != "" {
			return itemEntry{}, false, errors.New(page.Unavailable)
		}
		for _, e := range list.Data {
			if e.decodedOK && e.decoded.ID == item && e.TurnID == turn {
				return e, true, nil
			}
		}
		if list.NextCursor == nil || *list.NextCursor == "" {
			break
		}
		cursor = *list.NextCursor
	}
	return itemEntry{}, false, nil
}

// items converts entries listed newest first into items oldest first; the
// newest gets order first, each older one less.
func items(list []itemEntry, first int64) []harness.ConversationItem {
	out := make([]harness.ConversationItem, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		out = append(out, convert(list[i], first-int64(i)))
	}
	return out
}

// convert maps a stored item to the neutral item: userMessage to user (its
// clientId kept), agentMessage to agent, reasoning's summary to thinking,
// contextCompaction and review mode to notes, plan to agent text, and every
// other variant to a tool.
func convert(e itemEntry, order int64) harness.ConversationItem {
	it := harness.ConversationItem{ID: e.key, Order: order}
	if ms := firstNonNil(e.CompletedAtMs, e.StartedAtMs); ms != nil {
		it.At = time.UnixMilli(*ms).UTC().Format(time.RFC3339)
	}
	if !e.decodedOK {
		it.ID, it.Kind, it.Text = fmt.Sprintf("x-%d", order), "note", "An item Cuejack cannot read."
		return it
	}
	c := e.decoded
	it.Images = conversationImages(e.key, c)
	switch c.Type {
	case "userMessage":
		var parts []string
		for _, p := range c.Content {
			switch _, ok := userImage(p.Type, p.URL, p.Path); {
			case p.Type == "text":
				parts = append(parts, p.Text)
			case (p.Type == "image" || p.Type == "localImage") && !ok:
				parts = append(parts, "[image]") // a remote URL or a file id
			}
		}
		it.Kind, it.Text = "user", strings.Join(parts, "\n")
		if digestID.MatchString(c.ClientID) {
			it.Digest = c.ClientID // a digest Cuejack delivered (Send, Steer)
		}
		it.Input, it.Text = ownerInputOf(c.ClientID, it.Text)
	case "agentMessage", "plan":
		it.Kind, it.Text = "agent", c.Text
	case "reasoning":
		it.Kind, it.Text = "thinking", strings.Join(c.Summary, "\n\n")
	case "contextCompaction":
		it.Kind, it.Text = "note", "The context was compacted."
	case "enteredReviewMode", "exitedReviewMode":
		it.Kind, it.Text = "note", map[string]string{"enteredReviewMode": "Review started.", "exitedReviewMode": "Review ended."}[c.Type]
	default:
		in, out := detail(c)
		it.Kind = "tool"
		it.Tool = &harness.ConversationTool{Name: itemToolName(c), Summary: itemToolSummary(c), Status: itemToolStatus(c.Status), HasInput: in != "", HasOutput: out != ""}
		var tool string
		_ = json.Unmarshal(c.Tool, &tool)
		it.Tool.Step, it.Tool.Edit = stepOf(c, tool), editOf(c)
		if it.Tool.Cuejack = cuejackCall(c, tool); it.Tool.Cuejack != "" {
			it.Tool.Result = cuejackResult(c)
		}
		if c.Type == "fileChange" && c.Status != "completed" && it.Tool.Status == "completed" {
			it.Tool.Status = "" // only its own word says that an edit is done
		}
		it.Tool.Error = it.Tool.Status == "failed" || (c.ExitCode != nil && *c.ExitCode != 0) || (len(c.Error) > 0 && string(c.Error) != "null") ||
			(c.Success != nil && !*c.Success)
		if it.Tool.Changed() == nil { // else the edit says the paths and the diffs
			it.Tool.Input, it.Tool.Output = in, out
			if c.Type == "commandExecution" {
				args := map[string]any{"command": c.Command, "cwd": c.Cwd}
				if c.Cwd == "" {
					delete(args, "cwd")
				}
				it.Tool.Args, _ = json.Marshal(args)
			}
		}
	}
	return it
}

// cuejackResult is a Cuejack call's result for the core: the MCP result's
// structured content, else its first text content; none for a failed call.
func cuejackResult(c codexItem) string {
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if (len(c.Error) > 0 && string(c.Error) != "null") || json.Unmarshal(c.Result, &r) != nil || r.IsError {
		return ""
	}
	text := compactJSON(r.StructuredContent)
	if text == "" && len(r.Content) > 0 && r.Content[0].Type == "text" {
		text = r.Content[0].Text
	}
	return harness.CuejackResult(text)
}

func firstNonNil(v ...*int64) *int64 {
	for _, x := range v {
		if x != nil {
			return x
		}
	}
	return nil
}

func itemToolStatus(s string) string {
	switch s {
	case "inProgress":
		return "in_progress"
	case "completed":
		return "completed"
	case "failed", "declined":
		return "failed"
	}
	return "completed"
}

func itemToolName(c codexItem) string {
	var tool string
	_ = json.Unmarshal(c.Tool, &tool)
	switch c.Type {
	case "commandExecution":
		return "command"
	case "fileChange":
		return "file change"
	case "mcpToolCall":
		return c.Server + " · " + tool // as the Claude plugin names an MCP tool
	case "webSearch":
		return "web search"
	case "imageView":
		return "view image"
	case "imageGeneration":
		return "generate image"
	}
	if tool != "" {
		return tool
	}
	return c.Type
}

func itemToolSummary(c codexItem) string {
	switch c.Type {
	case "commandExecution":
		return commandText(c.Command)
	case "fileChange":
		var paths []string
		for _, ch := range c.Changes {
			paths = append(paths, ch.Path)
		}
		return strings.Join(paths, ", ")
	case "webSearch":
		return c.Query
	case "imageView":
		return c.Path
	case "imageGeneration":
		if c.RevisedPrompt != nil {
			return *c.RevisedPrompt
		}
		return ""
	}
	if c.Prompt != nil {
		return *c.Prompt
	}
	return compactJSON(c.Arguments)
}

func commandText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var words []string
	if json.Unmarshal(raw, &words) == nil {
		return strings.Join(words, " ")
	}
	return ""
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "{}" {
		return ""
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// detail is a tool item's input and output as text.
func detail(c codexItem) (string, string) {
	switch c.Type {
	case "commandExecution":
		in := commandText(c.Command)
		if c.Cwd != "" {
			in += "\n(in " + c.Cwd + ")"
		}
		out := ""
		if c.AggregatedOutput != nil {
			out = *c.AggregatedOutput
		}
		if c.ExitCode != nil {
			out += fmt.Sprintf("\n(exit code %d)", *c.ExitCode)
		}
		return in, strings.TrimPrefix(out, "\n")
	case "fileChange":
		var diffs []string
		for _, ch := range c.Changes {
			text := ch.Path
			if ch.Diff != nil {
				text += "\n" + *ch.Diff
			}
			diffs = append(diffs, text)
		}
		return itemToolSummary(c), strings.Join(diffs, "\n")
	case "webSearch":
		return c.Query, ""
	case "imageView", "imageGeneration":
		return itemToolSummary(c), "" // the image is the item's
	}
	out := compactJSON(withoutImageData(c.Result))
	if out == "" {
		out = compactJSON(c.ContentItems)
	}
	if e := compactJSON(c.Error); e != "" {
		out = strings.TrimSpace(out + "\n" + e)
	}
	in := compactJSON(c.Arguments)
	if in == "" && c.Prompt != nil {
		in = *c.Prompt
	}
	return in, out
}

// withoutImageData is an MCP result without its images' data, which the
// item carries as images.
func withoutImageData(raw json.RawMessage) json.RawMessage {
	var r map[string]any
	if json.Unmarshal(raw, &r) != nil {
		return raw
	}
	parts, _ := r["content"].([]any)
	for _, p := range parts {
		if m, ok := p.(map[string]any); ok && m["type"] == "image" {
			delete(m, "data")
		}
	}
	b, _ := json.Marshal(r)
	return b
}
