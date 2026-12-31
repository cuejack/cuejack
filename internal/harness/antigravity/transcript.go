package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/jsonl"
)

// A conversation is agy's own transcript of it, JSON lines that agy names to
// its hooks (transcriptPath): one line for each step, a tool's result in a line
// of its own.

// agy's one tool for every MCP server's tools, and Cuejack's server as agy
// names it: <plugin>_<server>.
const (
	mcpTool    = "call_mcp_tool"
	toolServer = pluginName + "_" + serverName
)

const (
	livePoll = 2 * time.Second
	noRecord = "Conversation not available: agy keeps no transcript of it that Cuejack can read."
	noCall   = "call not shown"
	// maxCalls bounds the items of one line: the index is part of the order.
	maxCalls = 64
	// replyBudget bounds the end of a transcript that a status read looks at.
	replyBudget = 256 << 10
)

// step is one line of the transcript.
type step struct {
	start   int64
	Index   int64  `json:"step_index"`
	Source  string `json:"source"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	At      string `json:"created_at"`
	Content string `json:"content"`
	Error   string `json:"error"`
	Calls   []struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"tool_calls"`
	// note stands for a line that is too long to show.
	note string
}

func parseStep(start int64, line []byte, cuts []jsonl.Cut) (step, bool) {
	s := step{start: start}
	if json.Unmarshal(line, &s) != nil || s.Type == "" {
		return step{}, false
	}
	if len(s.Calls) > maxCalls-1 {
		s.Calls = s.Calls[:maxCalls-1]
	}
	for _, text := range []*string{&s.Content, &s.Error} {
		if c, ok := jsonl.CutOf(*text, cuts); ok {
			*text = "[" + strconv.FormatInt(c.N>>10, 10) + " KiB not shown]"
		}
	}
	return s, true
}

// tooLong stands for a line over jsonl.LineCap that could not be shortened. Its
// place is its last byte, since its start may not be read.
func tooLong(end, size int64, exact bool) step {
	least := "at least "
	if exact {
		least = ""
	}
	return step{start: end - 1, note: fmt.Sprintf("A line of %s%.1f MiB is not shown.", least, float64(size)/(1<<20))}
}

// planned: the model spoke or called tools. result: a tool's own line.
func (s step) planned() bool { return s.Source == "MODEL" && s.Type == "PLANNER_RESPONSE" }
func (s step) result() bool  { return s.Source == "MODEL" && s.Type != "PLANNER_RESPONSE" }

// input: the line is what a turn starts with, the owner's words or a message.
func (s step) input() bool {
	return s.Content != "" && (s.Type == "USER_INPUT" || s.Source == "SYSTEM" && s.Type == "SYSTEM_MESSAGE")
}

// words is what the line says, without what agy adds for the model.
func (s step) words() string {
	open, end := " content=", "\n</SYSTEM_MESSAGE>"
	if s.Type == "USER_INPUT" {
		open, end = "<USER_REQUEST>\n", "\n</USER_REQUEST>"
	}
	_, rest, ok := strings.Cut(s.Content, open)
	if i := strings.LastIndex(rest, end); ok && i >= 0 {
		return rest[:i]
	}
	return s.Content
}

// output is a result's text without the times that agy puts before it.
func (s step) output() string {
	if s.Error != "" {
		return s.Error
	}
	text := s.Content
	for _, head := range []string{"Created At: ", "Completed At: ", "Duration: "} {
		if strings.HasPrefix(text, head) {
			_, text, _ = strings.Cut(text, "\n")
		}
	}
	return text
}

func itemID(start int64, i int) string {
	return "r" + strconv.FormatInt(start, 10) + "." + strconv.Itoa(i)
}

// items gives the steps, oldest first, as the owner sees them. A result has no
// call id: agy numbers a call's result after the step that made the calls, in
// their order, and starts no other calls before all of them ended.
func items(steps []step) []harness.ConversationItem {
	out := []harness.ConversationItem{}
	var calls []*harness.ConversationTool // of the newest step that made any
	first := int64(0)                     // the index of its first result
	add := func(s step, i int, it harness.ConversationItem) {
		it.ID, it.Order, it.At = itemID(s.start, i), s.start*maxCalls+int64(i), s.At
		out = append(out, it)
	}
	for _, s := range steps {
		switch {
		case s.note != "":
			add(s, 0, harness.ConversationItem{Kind: "note", Text: s.note})
		case s.input():
			it := harness.ConversationItem{Kind: "user", Text: s.words()}
			if s.Source == "SYSTEM" {
				// agy's own record says that no user wrote it.
				if it.Digest = delivery.DigestIn(it.Text); it.Digest == "" {
					it.Notice = "Message to the agent"
				}
			}
			add(s, 0, it)
		case s.planned():
			calls, first = nil, s.Index+1
			if s.Content != "" {
				add(s, 0, harness.ConversationItem{Kind: "agent", Text: s.Content})
			}
			for i, c := range s.Calls {
				t := callOf(c.Name, c.Args)
				calls = append(calls, t)
				add(s, i+1, harness.ConversationItem{Kind: "tool", Tool: t})
			}
		case s.result():
			var t *harness.ConversationTool
			if i := s.Index - first; i >= 0 && i < int64(len(calls)) {
				t = calls[i]
			} else {
				t = &harness.ConversationTool{Summary: noCall, Step: harness.ToolStep{Kind: harness.StepOther}}
				add(s, 0, harness.ConversationItem{Kind: "tool", Tool: t})
			}
			t.Output = s.output()
			t.HasOutput, t.Status = t.Output != "", "completed"
			switch s.Status {
			case "DONE":
				if t.Cuejack != "" {
					t.Result = harness.CuejackResult(t.Output)
				}
			case "RUNNING":
				// A command that agy moved to the background: the call came
				// back, and a system message brings the command's end.
			default:
				t.Status, t.Error = "failed", s.Status != "CANCELED"
			}
		}
	}
	return out
}

// stepKinds are the tools that a real run showed; any other is StepOther.
var stepKinds = map[string]harness.StepKind{"run_command": harness.StepRun, "read_file": harness.StepRead}

// callOf describes a tool call before its result.
func callOf(name string, args json.RawMessage) *harness.ConversationTool {
	t := &harness.ConversationTool{Name: name, Status: "in_progress", Step: harness.ToolStep{Kind: harness.StepOther}}
	if k, ok := stepKinds[name]; ok {
		t.Step.Kind = k
	}
	if name == mcpTool {
		var in struct {
			Server    string          `json:"ServerName"`
			Tool      string          `json:"ToolName"`
			Arguments json.RawMessage `json:"Arguments"`
		}
		if json.Unmarshal(args, &in) == nil && in.Tool != "" {
			t.Name, args, t.Step.Kind = in.Tool, in.Arguments, harness.MCPStepKind(in.Tool)
			if in.Server == toolServer && bridgeTool.MatchString(in.Tool) {
				t.Cuejack = in.Tool
			}
		}
	}
	var b bytes.Buffer
	if json.Compact(&b, args) == nil && b.String() != "{}" && b.String() != "null" {
		t.Args, t.Input, t.HasInput, t.Summary = args, b.String(), true, b.String()
	}
	var known struct{ CommandLine, Path string }
	if json.Unmarshal(args, &known) == nil {
		for _, v := range []string{known.Path, known.CommandLine} {
			if v != "" {
				t.Summary = v
			}
		}
	}
	return t
}

// record is an open transcript.
type record struct {
	f    *os.File
	ino  uint64
	size int64
}

func openRecord(t harness.Target) (*record, bool) {
	a, err := address(t.Address)
	if err != nil {
		return nil, false
	}
	return openTranscript(a.data(), t.Native)
}

func openTranscript(data, id string) (*record, bool) {
	if !harness.IsUUID(id) {
		return nil, false
	}
	f, err := jsonl.Open(filepath.Join(data, "brain", id, ".system_generated", "logs", "transcript_full.jsonl"))
	if err != nil {
		return nil, false
	}
	ino, size, err := jsonl.Inode(f)
	if err != nil {
		f.Close()
		return nil, false
	}
	return &record{f: f, ino: ino, size: size}, true
}

// Cursors: "b<inode>.<offset>" for the page before a line and
// "l<inode>.<offset>" for what follows one.
func (r *record) cursor(kind string, off int64) string {
	return kind + strconv.FormatUint(r.ino, 10) + "." + strconv.FormatInt(off, 10)
}

// at is the cursor's offset; ok is false for another file's, or a file that is
// shorter now.
func (r *record) at(cursor, kind string) (off int64, ok bool, err error) {
	ino, n, cut := strings.Cut(strings.TrimPrefix(cursor, kind), ".")
	off, err = strconv.ParseInt(n, 10, 64)
	if !strings.HasPrefix(cursor, kind) || !cut || err != nil || off < 0 {
		return 0, false, errors.New("cursor is not a conversation cursor; start again without one")
	}
	return off, ino == strconv.FormatUint(r.ino, 10) && off <= r.size, nil
}

// back reads steps before off, oldest first, until enough says so before an
// older step, and gives where they start. The step that made a result's call is
// always read with the result.
func (r *record) back(b *jsonl.Reader, off int64, enough func(items int) bool) ([]step, int64, error) {
	var steps []step
	count, open := 0, false // open: a result whose call is not read yet
	p, err := b.Back(jsonl.Position{Off: off}, true, func(start, _ int64, line []byte, cuts []jsonl.Cut) bool {
		if !open && enough(count) {
			return false
		}
		s, ok := parseStep(start, line, cuts)
		if !ok {
			return true
		}
		switch {
		case s.result():
			open = true
		case s.planned():
			open = false
			count += len(s.Calls)
			if s.Content != "" {
				count++
			}
		case s.input():
			count++
		}
		steps = append(steps, s)
		return true
	}, func(end, size int64, exact bool) {
		steps = append(steps, tooLong(end, size, exact))
		count++
	})
	slices.Reverse(steps)
	return steps, p.Off, err
}

// calling reads back from off to the newest step that the model made: the one
// whose calls the next results are of.
func (r *record) calling(b *jsonl.Reader, off int64) (steps []step) {
	found := false
	_, _ = b.Back(jsonl.Position{Off: off}, false, func(start, _ int64, line []byte, cuts []jsonl.Cut) bool {
		if s, ok := parseStep(start, line, cuts); ok {
			steps, found = append([]step{s}, steps...), s.planned()
		}
		return !found
	}, func(int64, int64, bool) {})
	return steps
}

func (r *record) page(ctx context.Context, t harness.Target, end int64, want int) harness.ConversationPage {
	want = max(want, 1)
	steps, from, err := r.back(jsonl.New(r.f), end, func(n int) bool { return n >= want })
	if err != nil {
		return harness.ConversationPage{Unavailable: noRecord}
	}
	page := harness.ConversationPage{Items: items(steps), Poll: livePoll, Turn: r.turn(ctx, t)}
	if from > 0 {
		page.Before = r.cursor("b", from)
	}
	return page
}

func (r *record) tail(ctx context.Context, t harness.Target, want int) harness.ConversationPage {
	end, _, err := jsonl.New(r.f).LastRowEnd(r.size)
	if err != nil {
		return harness.ConversationPage{Unavailable: noRecord}
	}
	page := r.page(ctx, t, end, want)
	page.After = r.cursor("l", end)
	return page
}

// turn is the turn of the newest input, and whether agy says that one runs;
// nil when agy cannot say.
func (r *record) turn(ctx context.Context, t harness.Target) *harness.Turn {
	a, _ := address(t.Address)
	w, err := findHolder(ctx, a.data(), t.Native)
	if err != nil {
		return nil
	}
	c, err := w.read(ctx, t.Native)
	if err != nil {
		return nil
	}
	id, _, _ := r.last()
	return &harness.Turn{ID: id, Running: !c.idle()}
}

// cutTurn reports whether an idle conversation's newest turn has no closing
// words: agy writes no mark of the owner's Esc.
func cutTurn(data, id string) bool {
	r, ok := openTranscript(data, id)
	if !ok {
		return false
	}
	defer r.f.Close()
	_, _, cut := r.last()
	return cut
}

// last is the newest input's id, the agent's last words after it, and whether
// the turn ends without words (a request, a call or its result is newest).
func (r *record) last() (id string, reply harness.Reply, cut bool) {
	b := jsonl.New(r.f)
	b.Budget = replyBudget
	end, _, err := b.LastRowEnd(r.size)
	if err != nil {
		return "", reply, false
	}
	seen := false
	_, _ = b.Back(jsonl.Position{Off: end}, false, func(start, _ int64, line []byte, cuts []jsonl.Cut) bool {
		s, ok := parseStep(start, line, cuts)
		if ok && !seen && (s.input() || s.planned() || s.result()) {
			seen, cut = true, !s.planned() || s.Status != "DONE" || s.Content == "" || len(s.Calls) > 0
		}
		switch {
		case ok && s.input():
			id = itemID(start, 0)
		case ok && s.planned() && s.Content != "" && reply.Text == "":
			reply.Text = s.Content
			reply.At, _ = time.Parse(time.RFC3339, s.At)
		}
		return id == ""
	}, func(int64, int64, bool) {})
	reply.ID = id
	return id, reply, cut
}

// lastReply is what an idle conversation said last, from the end of its
// transcript; zero when that does not have it.
func lastReply(data, id string) harness.Reply {
	r, ok := openTranscript(data, id)
	if !ok {
		return harness.Reply{}
	}
	defer r.f.Close()
	_, reply, _ := r.last()
	return reply
}

// holdsDigest reports whether the conversation has the digest as a message that
// agy itself recorded, never as the owner's words.
func holdsDigest(data, id, digest string) (bool, error) {
	r, ok := openTranscript(data, id)
	if !ok {
		return false, errors.New("agy's transcript of the conversation cannot be read")
	}
	defer r.f.Close()
	b := jsonl.New(r.f)
	end, _, err := b.LastRowEnd(r.size)
	if err != nil {
		return false, err
	}
	found := false
	from, err := b.Back(jsonl.Position{Off: end}, false, func(start, _ int64, line []byte, cuts []jsonl.Cut) bool {
		s, ok := parseStep(start, line, cuts)
		found = ok && s.input() && s.Source == "SYSTEM" && delivery.DigestIn(s.words()) == digest
		return !found
	}, func(int64, int64, bool) {})
	if err == nil && !found && from.Off > 0 {
		err = errors.New("the message is not in the part of agy's transcript that Cuejack reads")
	}
	return found, err
}

// Tail reads the newest items.
func (Plugin) Tail(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	r, ok := openRecord(t)
	if !ok {
		return harness.ConversationPage{Unavailable: noRecord}, nil
	}
	defer r.f.Close()
	return r.tail(ctx, t, q.Limit), nil
}

// Before reads the items before the cursor; another file gives a fresh tail.
func (Plugin) Before(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	r, ok := openRecord(t)
	if !ok {
		return harness.ConversationPage{Unavailable: noRecord}, nil
	}
	defer r.f.Close()
	off, same, err := r.at(q.Cursor, "b")
	if err != nil {
		return harness.ConversationPage{}, err
	}
	if !same {
		page := r.tail(ctx, t, q.Limit)
		page.Reset = true
		return page, nil
	}
	return r.page(ctx, t, off, q.Limit), nil
}

// After reads what followed the cursor. New results come with the step that
// made their calls, so each changed item is whole.
func (Plugin) After(ctx context.Context, t harness.Target, q harness.ConversationQuery) (harness.ConversationPage, error) {
	r, ok := openRecord(t)
	if !ok {
		return harness.ConversationPage{Unavailable: noRecord}, nil
	}
	defer r.f.Close()
	off, same, err := r.at(q.Cursor, "l")
	if err != nil {
		return harness.ConversationPage{}, err
	}
	reset := func() (harness.ConversationPage, error) {
		page := r.tail(ctx, t, q.Limit)
		page.Reset = true
		return page, nil
	}
	if !same || r.size-off > jsonl.ReadBudget {
		return reset()
	}
	b := jsonl.New(r.f)
	var steps []step
	end, err := b.Forward(off, r.size, false, func(start, _ int64, line []byte, cuts []jsonl.Cut) {
		if s, ok := parseStep(start, line, cuts); ok {
			steps = append(steps, s)
		}
	}, func(end, size int64, exact bool) { steps = append(steps, tooLong(end, size, exact)) })
	if err != nil {
		return harness.ConversationPage{Unavailable: noRecord}, nil
	}
	for _, s := range steps {
		if s.planned() {
			break
		}
		if s.result() {
			steps = append(r.calling(b, off), steps...)
			break
		}
	}
	page := harness.ConversationPage{Items: items(steps), Poll: livePoll, Turn: r.turn(ctx, t), After: r.cursor("l", end)}
	if len(page.Items) > max(q.Limit, 1) {
		return reset()
	}
	return page, nil
}

// Item reads a tool item's input and output.
func (Plugin) Item(_ context.Context, t harness.Target, _ harness.ConversationQuery, id string) (harness.ConversationTool, bool, error) {
	r, ok := openRecord(t)
	if !ok {
		return harness.ConversationTool{}, false, errors.New(noRecord)
	}
	defer r.f.Close()
	at, _, _ := strings.Cut(strings.TrimPrefix(id, "r"), ".")
	start, err := strconv.ParseInt(at, 10, 64)
	if err != nil || start < 0 || start >= r.size {
		return harness.ConversationTool{}, false, nil
	}
	b := jsonl.New(r.f)
	if _, _, _, ok := b.RowAt(start); !ok {
		return harness.ConversationTool{}, false, nil
	}
	var steps []step
	next := false // the step after this one that calls tools is read
	_, err = b.Forward(start, min(r.size, start+max(b.Budget, 0)), false, func(at, _ int64, line []byte, cuts []jsonl.Cut) {
		s, ok := parseStep(at, line, cuts)
		if next = next || ok && s.planned() && at > start; ok && !next {
			steps = append(steps, s)
		}
	}, func(int64, int64, bool) {})
	if err != nil {
		return harness.ConversationTool{}, false, err
	}
	for _, it := range items(steps) {
		if it.ID == id && it.Tool != nil {
			return *it.Tool, true, nil
		}
	}
	return harness.ConversationTool{}, false, nil
}

var _ harness.Conversation = Plugin{}
