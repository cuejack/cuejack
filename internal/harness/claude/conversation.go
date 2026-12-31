package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// The conversation of a Claude Code session is its transcript's tail, read by
// the Go plugin from the path the Mod registered.

// livePoll is how often a live read stats the transcript.
const livePoll = 2 * time.Second

// maxBlocks bounds the items one row gives: its block index is part of an
// item's order.
const maxBlocks = 64

// Address is a Claude Code session's address: the transcript the Mod
// registered with its waiter (transcript_path of the classic hook inputs).
type Address struct {
	TranscriptPath string `json:"transcriptPath"`
}

func address(raw json.RawMessage) (Address, error) {
	var a Address
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil || !filepath.IsAbs(a.TranscriptPath) || filepath.Clean(a.TranscriptPath) != a.TranscriptPath {
		return Address{}, errors.New(`a Claude Code session's address is {"transcriptPath": "/absolute/clean/path"}`)
	}
	return a, nil
}

// Unavailable reasons.
const (
	noTranscript   = "Conversation not available: the Cuejack Mod of this session has not named its transcript. Run cuejack integrate claude and restart the session."
	badTranscript  = "Conversation not available: the transcript is not a file of this session in the Claude Code configuration directory Cuejack was integrated into."
	noConfigDir    = "Conversation not available: Cuejack does not know which Claude Code configuration directory it was integrated into. Run cuejack integrate claude."
	callNotShown   = "call not shown"
	transcriptLost = "Conversation not available: the transcript cannot be read."
)

// source is one open transcript.
type source struct {
	f    *os.File
	ino  uint64
	size int64
}

// openSource opens the target's transcript, or says why not.
func openSource(t harness.Target, q harness.ConversationQuery) (*source, string) {
	a, err := address(t.Address)
	if len(t.Address) == 0 || string(t.Address) == "{}" || err != nil {
		return nil, noTranscript
	}
	dir, ok := InstalledConfigDir(q.StateDir)
	if !ok || dir == "" {
		return nil, noConfigDir
	}
	f, err := openTranscript(dir, t.Native, a.TranscriptPath)
	if err != nil {
		return nil, badTranscript
	}
	ino, size, err := jsonl.Inode(f)
	if err != nil {
		f.Close()
		return nil, transcriptLost
	}
	return &source{f: f, ino: ino, size: size}, ""
}

// Cursors: "b<inode>.<offset>.<seen>" for the page before an offset (seen
// above zero inside a row over jsonl.LineCap), "l<inode>.<offset>.<skip>" for a
// live read from an offset (skip: discard to the first newline).
func cursor(kind string, ino uint64, off, n int64) string {
	return kind + strconv.FormatUint(ino, 10) + "." + strconv.FormatInt(off, 10) + "." + strconv.FormatInt(n, 10)
}

func parseCursor(c, kind string) (uint64, int64, int64, bool) {
	parts := strings.Split(strings.TrimPrefix(c, kind), ".")
	if !strings.HasPrefix(c, kind) || len(parts) != 3 {
		return 0, 0, 0, false
	}
	ino, err1 := strconv.ParseUint(parts[0], 10, 64)
	off, err2 := strconv.ParseInt(parts[1], 10, 64)
	n, err3 := strconv.ParseInt(parts[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || off < 0 || n < 0 {
		return 0, 0, 0, false
	}
	return ino, off, n, true
}

// turnOf is the session's turn as the Mod last reported it under its
// current waiter; a ring rebuilt after a reload has none.
func turnOf(t harness.Target) *harness.Turn {
	var r report
	if len(t.Report) == 0 || json.Unmarshal(t.Report, &r) != nil || r.TurnID == "" || r.Rebuilt {
		return nil
	}
	return &harness.Turn{ID: r.TurnID, Running: r.Running && r.State == "working"}
}

// Tail reads the transcript's newest items.
func (Plugin) Tail(_ context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s, why := openSource(t, q)
	if s == nil {
		return harness.ConversationPage{Unavailable: why}, nil
	}
	defer s.f.Close()
	return s.tail(t, q.Limit)
}

func (s *source) tail(t harness.Target, want int) (harness.ConversationPage, error) {
	r := jsonl.New(s.f)
	end, found, err := r.LastRowEnd(s.size)
	if err != nil {
		return harness.ConversationPage{Unavailable: transcriptLost}, nil
	}
	page := harness.ConversationPage{Turn: turnOf(t), Poll: livePoll, Items: []harness.ConversationItem{}}
	if !found {
		// One line longer than the budget is being written: follow from
		// where the read stopped, discarding to its end.
		page.After = cursor("l", s.ino, s.size-jsonl.ReadBudget, 1)
		return page, nil
	}
	page.After = cursor("l", s.ino, end, 0)
	return s.before(r, page, jsonl.Position{Off: end}, want, end)
}

// Before reads the items before the cursor; another inode or a shorter file
// is a new transcript, which gets a fresh tail (Reset).
func (Plugin) Before(_ context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s, why := openSource(t, q)
	if s == nil {
		return harness.ConversationPage{Unavailable: why}, nil
	}
	defer s.f.Close()
	ino, off, seen, ok := parseCursor(q.Cursor, "b")
	if !ok {
		return harness.ConversationPage{}, errors.New("cursor is not a conversation cursor; start again without one")
	}
	if ino != s.ino || off+seen > s.size {
		page, err := s.tail(t, q.Limit)
		page.Reset = true
		return page, err
	}
	r := jsonl.New(s.f)
	page := harness.ConversationPage{Turn: turnOf(t), Poll: livePoll, Items: []harness.ConversationItem{}}
	return s.before(r, page, jsonl.Position{Off: off, Seen: seen}, limit(q), off+seen)
}

func limit(q harness.ConversationQuery) int { return max(q.Limit, 1) }

// before builds a page from the rows before p within r's budget. A result
// whose call is in the page joins it; one whose call is older is looked
// for further back, within the budget, and stays a tool whose call is not
// shown if it is not found. A call whose result is newer than the page is
// looked for forward from top (the page's upper end), within the budget,
// so a page always shows a tool as the newer page showed it.
func (s *source) before(r *jsonl.Reader, page harness.ConversationPage, p jsonl.Position, want int, top int64) (harness.ConversationPage, error) {
	b := newBuilder()
	want = max(want, 1)
	next, err := r.Back(p, true, func(start, end int64, line []byte, cuts []jsonl.Cut) bool {
		rows := parseRow(start, line, cuts)
		if b.count > 0 && b.count+b.slots(rows) > want {
			return false
		}
		b.addRow(start, rows)
		return true
	}, func(end, size int64, exact bool) { b.big(end, size, exact) })
	if err != nil {
		return harness.ConversationPage{Unavailable: transcriptLost}, nil
	}
	if next.Off > 0 || next.Seen > 0 {
		page.Before = cursor("b", s.ino, next.Off, next.Seen)
		// Calls of results in this page, further back.
		if len(b.results) > 0 {
			_, _ = r.Back(next, false, func(start, end int64, line []byte, cuts []jsonl.Cut) bool {
				b.attachCalls(start, parseRow(start, line, cuts))
				return len(b.results) > 0
			}, func(int64, int64, bool) {})
		}
	}
	// Results of calls in this page, newer than it.
	if b.open() && top < s.size {
		_, _ = r.Forward(top, min(s.size, top+max(r.Budget, 0)), false, func(start, end int64, line []byte, cuts []jsonl.Cut) {
			b.attachResults(parseRow(start, line, cuts))
		}, func(int64, int64, bool) {})
	}
	page.Items = b.items()
	return page, nil
}

// After reads the rows added since the live cursor, and gives each changed
// item whole: a new row's items, and a tool whose result arrived, with its
// call found further back within the budget. More than a budget of new
// bytes, more than q.Limit items, another inode or a shorter file give a
// fresh tail (Reset).
func (Plugin) After(_ context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	s, why := openSource(t, q)
	if s == nil {
		return harness.ConversationPage{Unavailable: why}, nil
	}
	defer s.f.Close()
	ino, off, skip, ok := parseCursor(q.Cursor, "l")
	if !ok {
		return harness.ConversationPage{}, errors.New("cursor is not a conversation cursor; start again without one")
	}
	reset := func() (harness.ConversationPage, error) {
		page, err := s.tail(t, q.Limit)
		page.Reset = true
		return page, err
	}
	if ino != s.ino || s.size < off || s.size-off > jsonl.ReadBudget {
		return reset()
	}
	page := harness.ConversationPage{Turn: turnOf(t), Poll: livePoll, Items: []harness.ConversationItem{}}
	r := jsonl.New(s.f)
	b := newBuilder()
	type row struct {
		start int64
		rows  []block
	}
	var rows []row
	var bigs [][2]int64
	end, err := r.Forward(off, s.size, skip > 0, func(start, _ int64, line []byte, cuts []jsonl.Cut) {
		rows = append(rows, row{start, parseRow(start, line, cuts)})
	}, func(end, size int64, _ bool) { bigs = append(bigs, [2]int64{end, size}) })
	if err != nil {
		return harness.ConversationPage{Unavailable: transcriptLost}, nil
	}
	// Newest first, as a backward read builds them.
	for i := len(rows) - 1; i >= 0; i-- {
		b.addRow(rows[i].start, rows[i].rows)
	}
	for _, x := range bigs {
		b.big(x[0], x[1], true)
	}
	if b.count > limit(q) {
		return reset()
	}
	if len(b.results) > 0 {
		_, _ = r.Back(jsonl.Position{Off: off}, false, func(start, _ int64, line []byte, cuts []jsonl.Cut) bool {
			b.attachCalls(start, parseRow(start, line, cuts))
			return len(b.results) > 0
		}, func(int64, int64, bool) {})
	}
	nextSkip := int64(0)
	if end == off && skip > 0 {
		nextSkip = 1
	}
	page.After = cursor("l", s.ino, end, nextSkip)
	page.Items = b.items()
	return page, nil
}

// Item reads a tool item's input and output: the call's input and its
// result's content, found forward from the call within the budget.
func (Plugin) Item(_ context.Context, t harness.Target, q harness.ConversationQuery, id string) (harness.ConversationTool, bool, error) {
	start, index, ok := parseItemID(id)
	if !ok {
		return harness.ConversationTool{}, false, nil
	}
	s, why := openSource(t, q)
	if s == nil {
		return harness.ConversationTool{}, false, errors.New(why)
	}
	defer s.f.Close()
	r := jsonl.New(s.f)
	line, cuts, end, ok := r.RowAt(start)
	if !ok {
		return harness.ConversationTool{}, false, nil
	}
	rows := parseRow(start, line, cuts)
	if index >= len(rows) {
		return harness.ConversationTool{}, false, nil
	}
	blk := rows[index]
	var out harness.ConversationTool
	switch blk.kind {
	case "call":
		out.Input, out.Args, out.Summary = compact(blk.input), blk.input, stepSummary(blk.input)
		found := false
		_, _ = r.Forward(end, min(s.size, end+max(r.Budget, 0)), false, func(start, _ int64, line []byte, cuts []jsonl.Cut) {
			for _, x := range parseRow(start, line, cuts) {
				if !found && x.kind == "result" && x.callID == blk.callID {
					out.Output, out.Status, out.Error, out.Edit, found = x.text, status(x), x.isError, editOf(blk.name, x.record, x.cuts), true
				}
			}
		}, func(int64, int64, bool) {})
	case "result":
		out.Output = blk.text
	default:
		return harness.ConversationTool{}, false, nil
	}
	return out, true, nil
}

// Item ids are "r<row start>.<block index>": the row's place in this
// transcript, the item's order with its block, and where Item reads it.
// A row over jsonl.LineCap is "o<row end>", a note.
func itemID(start int64, index int) string {
	return "r" + strconv.FormatInt(start, 10) + "." + strconv.Itoa(index)
}

func parseItemID(id string) (int64, int, bool) {
	a, b, ok := strings.Cut(strings.TrimPrefix(id, "r"), ".")
	start, err1 := strconv.ParseInt(a, 10, 64)
	index, err2 := strconv.Atoi(b)
	if !strings.HasPrefix(id, "r") || !ok || err1 != nil || err2 != nil || start < 0 || index < 0 || index >= maxBlocks {
		return 0, 0, false
	}
	return start, index, true
}

func order(start int64, index int) int64 { return start*maxBlocks + int64(min(index, maxBlocks-1)) }

// block is one shown part of a row: user or agent text, thinking, a call or
// a result. Rows Claude Code keeps for itself give none.
type block struct {
	kind    string // user, agent, thinking, call, result
	text    string
	at      string
	name    string
	input   json.RawMessage
	callID  string
	isError bool
	digest  string                  // a user block Cuejack delivered (digestOf)
	owner   *harness.OwnerInputMark // a user block that is an owner input (ownerInputOf)
	notice  string                  // Claude Code's notice (noticeOf or a compact summary)
	// answers are the question answers the result's row records
	// (answersOf).
	answers map[string]string
	// record is the result's row's own (editOf), with that row's cuts.
	record json.RawMessage
	cuts   []jsonl.Cut
	images []rowImage
}

// transcriptRow is the part of a transcript row Cuejack reads (the shapes
// Happy and paseo read: happy-cli/src/claude/types.ts).
type transcriptRow struct {
	Type             string `json:"type"`
	Timestamp        string `json:"timestamp"`
	IsMeta           bool   `json:"isMeta"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	// Origin says who submitted a user row (digestOf, noticeOf).
	Origin json.RawMessage `json:"origin"`
	// ToolUseResult is Claude Code's record of a result row's call: the
	// answers of a question call (answersOf), the change of an edit (editOf).
	ToolUseResult json.RawMessage `json:"toolUseResult"`
	Message       *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	UUID string `json:"uuid"`
	// Attachment is read of a plugin's note only (noteBlocks).
	Attachment struct {
		Type    string   `json:"type"`
		Plugin  string   `json:"plugin"`
		RowUUID string   `json:"rowUuid"`
		Content []string `json:"content"`
	} `json:"attachment"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Source    *imageSource    `json:"source"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// parseRow reads the blocks of the row at start: user and assistant rows of the
// main chain, and what Cuejack's Mod appended into a turn (noteBlocks); summary, system, queue-operation and other rows, isMeta rows
// (the Mod's previews) other than a peer's message, an owner input the Mod
// appended or a compact summary, and sidechain rows give none. A row's own
// images go with its first text block, or with a block of their own; a result's
// go with the result. Other images and documents are "[image]" and
// "[document]". A compact summary gives only a fixed notice. cuts are a shrunk
// row's (shrink).
func parseRow(start int64, line []byte, cuts []jsonl.Cut) []block {
	var r transcriptRow
	if json.Unmarshal(line, &r) != nil || r.IsSidechain {
		return nil
	}
	if r.Type == "attachment" {
		return noteBlocks(r, cuts)
	}
	if r.Type != "user" && r.Type != "assistant" {
		return nil
	}
	if r.Type == "user" && r.IsCompactSummary {
		return []block{{kind: "user", text: "Conversation compacted", notice: "Conversation compacted", at: r.Timestamp}}
	}
	if r.Message == nil || (r.IsMeta && !(r.Type == "user" && (isPeer(r.Origin) || appendedInput(r.Origin, r.Message.Content)))) {
		return nil
	}
	if r.Type == "user" {
		if m := interruptedOf(r.Origin, r.Message.Content); m != "" {
			return []block{{kind: "user", text: m, notice: "Interrupted", at: r.Timestamp}}
		}
	}
	textKind := "agent"
	if r.Type == "user" {
		textKind = "user"
	}
	var text string
	if json.Unmarshal(r.Message.Content, &text) == nil {
		if text == "" {
			return nil
		}
		text = shownText(text, cuts)
		b := block{kind: textKind, text: text, at: r.Timestamp}
		if r.Type == "user" {
			b.userMarks(r.Origin, text)
		}
		return []block{b}
	}
	var blocks []contentBlock
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return nil
	}
	var out []block
	var images []rowImage // the row's own
	results := 0
	for _, c := range blocks {
		if c.Type == "tool_result" {
			results++
		}
	}
	for ci, c := range blocks {
		if len(out) == maxBlocks {
			break
		}
		b := block{at: r.Timestamp}
		switch c.Type {
		case "text":
			b.kind, b.text = textKind, shownText(c.Text, cuts)
			if r.Type == "user" {
				b.userMarks(r.Origin, c.Text)
			}
		case "image", "document":
			if im, ok := imageOf(c, imageRef(start, ci, -1), cuts); ok {
				images = append(images, im)
				continue
			}
			b.kind, b.text = textKind, "["+c.Type+"]"
		case "thinking":
			b.kind, b.text = "thinking", shownText(c.Thinking, cuts)
		case "tool_use", "server_tool_use", "mcp_tool_use":
			b.kind, b.name, b.input, b.callID = "call", c.Name, c.Input, c.ID
		case "tool_result", "mcp_tool_result", "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result":
			b.kind, b.callID, b.isError = "result", c.ToolUseID, c.IsError
			b.text, b.images = resultContent(c.Content, start, ci, cuts)
			if c.Type == "tool_result" && results == 1 {
				// The row's record is of its one result.
				b.answers, b.record, b.cuts = answersOf(r.ToolUseResult), r.ToolUseResult, cuts
			}
		default:
			continue
		}
		// An empty thought too: it would take a place of the page, which the
		// core, where it is no item, cannot fill again.
		if (b.kind == "user" || b.kind == "agent" || b.kind == "thinking") && b.text == "" {
			continue
		}
		out = append(out, b)
	}
	if len(images) > 0 {
		i := 0
		for i < len(out) && out[i].kind != textKind {
			i++
		}
		if i == len(out) {
			if len(out) == maxBlocks {
				return out
			}
			out = append(out, block{kind: textKind, at: r.Timestamp})
		}
		out[i].images = images
	}
	return out
}

// userMarks sets what the row's own record says of a user block with the
// row's text: an owner input (the block then shows the text without the
// marker line, unless a shrunk row left the text out), else a digest, and
// Claude Code's notice. An owner input is never a digest, whatever its
// text ends with.
func (b *block) userMarks(origin json.RawMessage, text string) {
	var rest string
	if b.owner, rest = ownerInputOf(origin, text); b.owner == nil {
		b.digest = digestOf(origin, text)
	} else if b.text == text {
		b.text = rest
	}
	b.notice = noticeOf(origin, text)
}

// resultContent is a result's content as text, a string or its text blocks
// joined, and its images; other images and documents are "[image]" and
// "[document]".
func resultContent(raw json.RawMessage, start int64, ci int, cuts []jsonl.Cut) (string, []rowImage) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return shownText(s, cuts), nil
	}
	var parts []contentBlock
	if json.Unmarshal(raw, &parts) != nil {
		return "", nil
	}
	var out []string
	var images []rowImage
	for si, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, shownText(p.Text, cuts))
		case "image", "document":
			if im, ok := imageOf(p, imageRef(start, ci, si), cuts); ok {
				images = append(images, im)
			} else {
				out = append(out, "["+p.Type+"]")
			}
		}
	}
	return strings.Join(out, "\n"), images
}

// shownText is a text as shown: a string that a shrunk row left out is
// "[N MiB not shown]".
func shownText(s string, cuts []jsonl.Cut) string {
	if c, ok := jsonl.CutOf(s, cuts); ok {
		return "[" + mib(c.N) + " not shown]"
	}
	return s
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if len(raw) == 0 || json.Compact(&b, raw) != nil || b.String() == "{}" || b.String() == "null" {
		return ""
	}
	return b.String()
}

// summaryKeys are the input fields that name what a call does, best first.
var summaryKeys = []string{"command", "file_path", "path", "pattern", "url", "query", "description", "prompt", "skill"}

// summary is a call's one line: its main input field, else its input.
func summary(input json.RawMessage) string {
	var fields map[string]any
	if json.Unmarshal(input, &fields) == nil {
		for _, k := range summaryKeys {
			if v, ok := fields[k].(string); ok && v != "" {
				return v
			}
		}
	}
	return compact(input)
}

// stepSummary is a step's one line: the call's own words on its command where it
// gives both, else summary. The words are the agent's claim, so a prompt that
// asks the owner to approve the call never uses them (buildPrompt).
func stepSummary(input json.RawMessage) string {
	if words := commandWords(input); words != "" {
		return words
	}
	return summary(input)
}

// commandWords is the description of a call that gives it beside a command, "" for
// any other: the one rule for a session's steps and an executor's (HostedWords).
func commandWords(input json.RawMessage) string {
	var in struct{ Command, Description string }
	if json.Unmarshal(input, &in) == nil && in.Command != "" && strings.ContainsFunc(in.Description, visible) {
		return in.Description
	}
	return ""
}

// HostedWords reads the call's own input, which claude-agent-acp sends whole.
func (Plugin) HostedWords(update json.RawMessage) string {
	var u struct {
		RawInput json.RawMessage `json:"rawInput"`
	}
	_ = json.Unmarshal(update, &u)
	return commandWords(u.RawInput)
}

// visible reports a character that a line shows: no space, control or format one.
func visible(r rune) bool { return unicode.IsGraphic(r) && !unicode.IsSpace(r) }

// builder folds rows, read newest first, into items. A result opens a tool
// slot that its call, when found older, fills.
type builder struct {
	byOrder map[int64]*harness.ConversationItem
	// results are the tools whose call is not found yet, and calls those whose
	// result is not, by call id.
	results, calls map[string]half
	count          int
}

// half is a tool's item with the one block of it that is found: its result or
// its call.
type half struct {
	it *harness.ConversationItem
	block
}

func newBuilder() *builder {
	return &builder{byOrder: map[int64]*harness.ConversationItem{}, results: map[string]half{}, calls: map[string]half{}}
}

// slots is how many items a row adds: a call whose result is in the page
// fills that result's slot.
func (b *builder) slots(rows []block) int {
	n := 0
	for _, x := range rows {
		if x.kind != "call" || b.results[x.callID].it == nil {
			n++
		}
	}
	return n
}

func (b *builder) addRow(start int64, rows []block) {
	for i, x := range rows {
		id, ord := itemID(start, i), order(start, i)
		switch x.kind {
		case "result":
			if x.callID != "" && b.results[x.callID].it != nil {
				continue // a later result of the same call is shown
			}
			it := &harness.ConversationItem{ID: id, Order: ord, Kind: "tool", At: x.at, Images: itemImages(x.images),
				Tool: &harness.ConversationTool{Summary: callNotShown, Status: status(x), Error: x.isError, HasOutput: x.text != ""}}
			b.put(it)
			b.count++
			if x.callID != "" {
				b.results[x.callID] = half{it, x}
			}
		case "call":
			if b.fill(id, ord, x) {
				continue
			}
			it := &harness.ConversationItem{ID: id, Order: ord, Kind: "tool", At: x.at,
				Tool: &harness.ConversationTool{Status: "in_progress"}}
			describe(it.Tool, x, block{})
			b.put(it)
			b.count++
			if x.callID != "" {
				b.calls[x.callID] = half{it, x}
			}
		default:
			b.put(&harness.ConversationItem{ID: id, Order: ord, Kind: x.kind, At: x.at, Text: x.text, Input: x.owner, Digest: x.digest, Notice: x.notice,
				Images: itemImages(x.images)})
			b.count++
		}
	}
}

// fill gives the slot of a result its call x; ok is false when no slot waits
// for it.
func (b *builder) fill(id string, ord int64, x block) (ok bool) {
	r := b.results[x.callID]
	if r.it == nil || x.callID == "" {
		return false
	}
	delete(b.byOrder, r.it.Order)
	delete(b.results, x.callID)
	describe(r.it.Tool, x, r.block)
	r.it.ID, r.it.Order, r.it.At = id, ord, x.at
	b.put(r.it)
	return true
}

// describe sets what a call says of itself, its name, summary, step and input,
// and what its result says of it: a question's answers, an edit's change and a
// Cuejack call's result, none for a failed one. result is empty while there is
// none.
func describe(t *harness.ConversationTool, call, result block) {
	t.Name, t.Summary, t.HasInput, t.Step = displayName(call.name), stepSummary(call.input), compact(call.input) != "", stepOf(call)
	t.Edit = editOf(call.name, result.record, result.cuts)
	ask(t, call, result.answers, result.at)
	if t.Cuejack, t.Input = cuejackCall(call); t.Cuejack != "" && !result.isError {
		t.Result = harness.CuejackResult(result.text)
	}
}

func status(x block) string {
	if x.isError {
		return "failed"
	}
	return "completed"
}

// attachCalls fills result slots with their calls found beyond the page.
func (b *builder) attachCalls(start int64, rows []block) {
	for i, x := range rows {
		if x.kind == "call" {
			b.fill(itemID(start, i), order(start, i), x)
		}
	}
}

func (b *builder) open() bool { return len(b.calls) > 0 }

// attachResults closes calls with their results found beyond the page.
func (b *builder) attachResults(rows []block) {
	for _, x := range rows {
		if c := b.calls[x.callID]; x.kind == "result" && c.it != nil && x.callID != "" {
			delete(b.calls, x.callID)
			t := c.it.Tool
			t.Status, t.Error, t.HasOutput = status(x), x.isError, x.text != ""
			describe(t, c.block, x)
			c.it.Images = itemImages(x.images)
		}
	}
}

// big is a row over jsonl.LineCap: a note keyed by its end, so a later read that
// finds its start replaces it with the exact size.
func (b *builder) big(end, size int64, exact bool) {
	text := fmt.Sprintf("A row of at least %s is not shown.", mib(size))
	if exact {
		text = fmt.Sprintf("A row of %s is not shown.", mib(size))
	}
	ord := (end-1)*maxBlocks + maxBlocks - 1
	if it, ok := b.byOrder[ord]; ok {
		it.Text = text
		return
	}
	b.put(&harness.ConversationItem{ID: "o" + strconv.FormatInt(end, 10), Order: ord, Kind: "note", Text: text})
	b.count++
}

func mib(n int64) string { return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB" }

func (b *builder) put(it *harness.ConversationItem) { b.byOrder[it.Order] = it }

// items are the page's items, oldest first.
func (b *builder) items() []harness.ConversationItem {
	out := make([]harness.ConversationItem, 0, len(b.byOrder))
	for _, it := range b.byOrder {
		out = append(out, *it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Order < out[j].Order })
	return out
}
