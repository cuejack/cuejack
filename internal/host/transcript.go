package host

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/plan"
)

// Transcript bounds. Entry fields are cut on a rune boundary and the bytes
// left out are counted; an encoded entry never exceeds EntryLimit.
const (
	entryTextLimit  = 8 << 10
	reportItemLimit = 20
	itemLimit       = 300
	// EntryLimit bounds one encoded transcript entry.
	EntryLimit = 64 << 10
)

// Entry is a journal record's transcript entry: what a human following the
// session sees in full. Its text is executor output, bounded but otherwise
// verbatim (control characters included); a renderer must make it safe.
// It carries no originator, session or thread binding and never the
// prompt's footer or nonce.
type Entry struct {
	// Kind is message, thought, plan, tool, permission, decision, turn,
	// turn_end, idle, report, stop or note. A reader also gets entries that
	// no host wrote, of a kind the service names (activity_deleted), and
	// draws an unknown kind as text or not at all.
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	// Cont: this text continues the previous entry's message.
	Cont    bool         `json:"cont,omitempty"`
	TextCut int          `json:"textCut,omitempty"`
	Turn    int          `json:"turn,omitempty"`
	Tool    *EntryTool   `json:"tool,omitempty"`
	Plan    []PlanItem   `json:"plan,omitempty"`
	Options []string     `json:"options,omitempty"`
	Answer  string       `json:"answer,omitempty"`
	By      string       `json:"by,omitempty"`
	Stop    string       `json:"stopReason,omitempty"`
	Error   string       `json:"error,omitempty"`
	Report  *EntryReport `json:"report,omitempty"`
}

// EntryTool is a tool call as the transcript shows it.
type EntryTool struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Title    string `json:"title,omitempty"`
	Status   string `json:"status,omitempty"`
	Input    string `json:"input,omitempty"`
	InputCut int    `json:"inputCut,omitempty"`
	// Words are the agent's own on what its command is for, one line; the title
	// stays the adapter's. Command is the command itself, and Input then the
	// other fields (CommandInput). A permission request has none of them.
	Words      string `json:"words,omitempty"`
	Command    string `json:"command,omitempty"`
	CommandCut int    `json:"commandCut,omitempty"`
	Output     string `json:"output,omitempty"`
	OutputCut  int    `json:"outputCut,omitempty"`
	// OutputCont: Output continues what the call's earlier entry showed.
	OutputCont bool `json:"outputCont,omitempty"`
	// OutputDiff is how many bytes at the start of Output are diffs.
	OutputDiff int `json:"outputDiff,omitempty"`
	// Edit is what the call changed, once it completed.
	Edit *harness.Edit `json:"edit,omitempty"`
}

// HasInput is whether the entry has its call's input: a command alone is one. In
// the ledger the same question is task's toolHasInput.
func (t *EntryTool) HasInput() bool { return t.Input != "" || t.Command != "" }

type PlanItem = plan.Item

// EntryReport is a report with its lists cut to 20 items (More counts the
// rest) of at most 300 bytes each.
type EntryReport struct {
	Outcome string `json:"outcome"`
	Verdict string `json:"verdict,omitempty"`
	Head    string `json:"head,omitempty"`
	// HeadUnverified is the head's mark, set by the host.
	HeadUnverified string   `json:"headUnverified,omitempty"`
	Summary        string   `json:"summary"`
	SummaryCut     int      `json:"summaryCut,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	Commits        []string `json:"commits,omitempty"`
	Checks         []string `json:"checks,omitempty"`
	Questions      []string `json:"questions,omitempty"`
	More           int      `json:"more,omitempty"`
	Late           bool     `json:"late,omitempty"`
}

// TranscriptEntry gives the transcript entry of a record that has a
// timeline line (TimelineLine); other records have none. Kinds without a
// richer form become a note carrying the timeline line.
func TranscriptEntry(r Record) (Entry, bool, error) {
	line, ok, err := TimelineLine(r)
	if err != nil || !ok {
		return Entry{}, false, err
	}
	decode := func(v any) error {
		if err := json.Unmarshal(r.Data, v); err != nil {
			return fmt.Errorf("journal seq %d (%s): %w", r.Seq, r.Type, err)
		}
		return nil
	}
	e := Entry{Kind: "note", Text: line}
	switch r.Type {
	case RecActivity:
		var v activity
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = activityEntry(v, line)
	case RecPromptIntent:
		var v promptIntent
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		// The text the originator sent, never Sent (footer and nonce).
		e = Entry{Kind: "turn", Turn: r.Turn}
		e.Text, e.TextCut = cut(v.Text, entryTextLimit)
	case RecApprovalRequested:
		var v approvalRequested
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		var req struct {
			ToolCall json.RawMessage `json:"toolCall"`
		}
		_ = json.Unmarshal(v.Request, &req)
		t := &EntryTool{ID: v.ToolCall.ToolCallID, Name: v.ToolCall.Name, Kind: v.ToolCall.Kind, Title: clip(v.ToolCall.Title, titleLimit)}
		t.Input, t.InputCut, t.Output, t.OutputCut, _ = toolText(req.ToolCall)
		e = Entry{Kind: "permission", Tool: t}
		for _, o := range v.Options {
			e.Options = append(e.Options, clip(o.Name, itemLimit))
		}
	case RecApprovalDecided:
		var v approvalDecided
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = Entry{Kind: "decision", Answer: v.OptionID, By: v.By}
		if v.Outcome == "cancelled" {
			e.Answer = "cancelled"
		}
	case RecTurnEnd:
		var v turnEnd
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = Entry{Kind: "turn_end", Turn: r.Turn, Stop: v.StopReason, Error: clip(v.Error, entryTextLimit)}
	case RecIdle:
		e = Entry{Kind: "idle", Turn: r.Turn}
	case RecStopEvidence:
		var v stopEvidence
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = Entry{Kind: "stop", Text: v.Kind}
	case RecReport:
		var v reportRecord
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = Entry{Kind: "report", Report: entryReport(v.Report, v.Late)}
	case RecSend:
		var v sendRecord
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = Entry{Kind: "note", Text: "sent a message to " + v.To + ":\n" + v.Text}
	case RecSteerIntent:
		var v steerIntent
		if err := decode(&v); err != nil {
			return Entry{}, false, err
		}
		e = Entry{Kind: "note", Text: line + ":\n"}
		var text string
		text, e.TextCut = cut(v.Text, entryTextLimit)
		e.Text += text
	}
	return e, true, nil
}

func activityEntry(v activity, line string) Entry {
	switch {
	case v.ToolCall != nil:
		c := v.ToolCall
		return Entry{Kind: "tool", Tool: &EntryTool{ID: c.ToolCallID, Name: c.Name, Kind: c.Kind, Title: c.Title, Status: c.Status,
			Words: v.Words, Command: v.Command, CommandCut: v.CommandCut,
			Input: v.Input, InputCut: v.InputCut, Output: v.Output, OutputCut: v.OutputCut, OutputCont: v.OutputCont, OutputDiff: v.OutputDiff, Edit: v.Edit}}
	case v.Kind == "agent_message_chunk" || v.Kind == "agent_thought_chunk":
		e := Entry{Kind: "message", Cont: v.Cont}
		if v.Kind == "agent_thought_chunk" {
			e.Kind = "thought"
		}
		e.Text, e.TextCut = cut(v.Text, entryTextLimit)
		return e
	case v.Kind == "plan":
		p := activityPlan(v)
		if p.Unavailable {
			return Entry{Kind: "note", Text: p.Diagnostic}
		}
		return Entry{Kind: "plan", Plan: p.Entries}
	}
	return Entry{Kind: "note", Text: line}
}

func entryReport(r Report, late bool) *EntryReport {
	out := &EntryReport{Outcome: clip(r.Outcome, itemLimit), Verdict: clip(r.Verdict, itemLimit), Head: clip(r.Head, itemLimit),
		HeadUnverified: clip(r.HeadUnverified, itemLimit),
		Branch:         clip(r.Branch, itemLimit), Late: late}
	out.Summary, out.SummaryCut = cut(r.Summary, entryTextLimit)
	list := func(items []string) []string {
		var kept []string
		for i, s := range items {
			if i == reportItemLimit {
				out.More += len(items) - i
				break
			}
			kept = append(kept, clip(s, itemLimit))
		}
		return kept
	}
	out.Commits, out.Checks, out.Questions = list(r.Commits), list(r.Checks), list(r.Questions)
	return out
}

// EncodeEntry encodes an entry within EntryLimit. Control characters expand
// sixfold in JSON, so an entry that still exceeds the limit is replaced by
// a note that says so.
func EncodeEntry(e Entry) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(e); err != nil {
		return nil, err
	}
	if b.Len() > EntryLimit {
		return EncodeEntry(Entry{Kind: "note", Text: fmt.Sprintf("%s entry omitted: %d bytes encoded", e.Kind, b.Len())})
	}
	return json.RawMessage(bytes.TrimRight(b.Bytes(), "\n")), nil
}

// toolText renders a tool call's rawInput and its output (content blocks,
// else rawOutput; both when the blocks are only diffs) as bounded display text,
// with the bytes left out; diffs is how many bytes at its start are diffs.
func toolText(raw json.RawMessage) (input string, inputCut int, output string, outputCut, diffs int) {
	var v struct {
		RawInput  json.RawMessage   `json:"rawInput"`
		Content   []json.RawMessage `json:"content"`
		RawOutput json.RawMessage   `json:"rawOutput"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return "", 0, "", 0, 0
	}
	input, inputCut = cut(valueText(v.RawInput), toolInputLimit)
	var out strings.Builder
	for _, c := range v.Content {
		var k struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal(c, &k)
		start := out.Len()
		if start > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(contentText(c))
		if k.Type == "diff" && diffs == start {
			diffs = out.Len()
		}
	}
	if rest := valueText(v.RawOutput); out.Len() == diffs && rest != "" {
		if diffs > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(rest)
	}
	output, outputCut = cut(out.String(), toolOutputLimit)
	return input, inputCut, output, outputCut, min(diffs, len(output))
}

// takeCommand puts a command and the other fields of its call's input in place of
// the input's text.
func (a *activity) takeCommand(update json.RawMessage) {
	var v struct {
		RawInput json.RawMessage `json:"rawInput"`
	}
	_ = json.Unmarshal(update, &v)
	if command, rest := CommandInput(v.RawInput, a.Words); command != "" {
		a.Command, a.CommandCut = cut(command, toolInputLimit)
		a.Input, a.InputCut = cut(rest, toolInputLimit)
	}
}

// CommandInput is an input's `command` text and its other fields as "key: value"
// lines, without a description that is the line shown; "" when it has no command.
func CommandInput(input json.RawMessage, shown string) (command, rest string) {
	var fields map[string]json.RawMessage
	var description string
	if json.Unmarshal(input, &fields) != nil || json.Unmarshal(fields["command"], &command) != nil || command == "" {
		return "", ""
	}
	delete(fields, "command")
	if json.Unmarshal(fields["description"], &description) == nil && description == shown {
		delete(fields, "description")
	}
	return command, strings.Join(fieldLines(fields), "\n")
}

// toolDetail is what a permission request's tool call will do, a line for
// each field of its input (requestFields): each is made one line by itself
// (OneLine), so no value can look like another field. The whole is bounded
// like a summary (LineLimit), a cut marked.
func toolDetail(params json.RawMessage) string {
	var lines []string
	for _, f := range requestFields(params) {
		if f = OneLine(f, len(f)+len("…")); f != "" { // never cut: OneLine only shrinks
			lines = append(lines, f)
		}
	}
	out := strings.Join(lines, "\n")
	if len(out) > LineLimit {
		out = clip(out, LineLimit-len("…")) + "…"
	}
	return out
}

// RequestInput is the whole of what a permission request's tool call asks to
// do: its rawInput as valueText shows it, else its locations' paths. No
// adapter's field names are special. It is display text, never matched.
func RequestInput(params json.RawMessage) string {
	return strings.Join(requestFields(params), "\n")
}

// requestFields is RequestInput in its fields.
func requestFields(params json.RawMessage) []string {
	var v struct {
		ToolCall struct {
			RawInput  json.RawMessage `json:"rawInput"`
			Locations []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
	}
	if json.Unmarshal(params, &v) != nil {
		return nil
	}
	fields := valueFields(v.ToolCall.RawInput)
	if strings.TrimSpace(strings.Join(fields, "")) == "" {
		paths := make([]string, 0, len(v.ToolCall.Locations))
		for _, l := range v.ToolCall.Locations {
			paths = append(paths, l.Path)
		}
		return []string{strings.Join(paths, " ")}
	}
	return fields
}

// valueText shows a JSON value: a string as itself, an object as sorted
// "key: value" lines, anything else as compact JSON.
func valueText(raw json.RawMessage) string { return strings.Join(valueFields(raw), "\n") }

// valueFields is valueText in its fields; a value that is no object is one.
func valueFields(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []string{s}
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		return fieldLines(obj)
	}
	return []string{compact(raw)}
}

// fieldLines are an object's fields as sorted "key: value" lines.
func fieldLines(obj map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		var s string
		val := obj[k]
		if string(val) != "null" && json.Unmarshal(val, &s) == nil {
			lines = append(lines, k+": "+s)
			continue
		}
		lines = append(lines, k+": "+compact(val))
	}
	return lines
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// contentText shows one ACP tool call content item: text content, a diff as
// removed and added lines, and a placeholder for anything else.
func contentText(raw json.RawMessage) string {
	var c struct {
		Type    string `json:"type"`
		Content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Path    string  `json:"path"`
		OldText *string `json:"oldText"`
		NewText string  `json:"newText"`
	}
	if json.Unmarshal(raw, &c) != nil {
		return "[unreadable content]"
	}
	switch c.Type {
	case "content":
		if c.Content.Type == "text" {
			return c.Content.Text
		}
		return "[" + c.Content.Type + "]"
	case "diff":
		var b strings.Builder
		b.WriteString("diff " + c.Path)
		if c.OldText != nil && *c.OldText != "" {
			for _, l := range strings.Split(*c.OldText, "\n") {
				b.WriteString("\n- " + l)
			}
		}
		for _, l := range strings.Split(c.NewText, "\n") {
			b.WriteString("\n+ " + l)
		}
		return b.String()
	}
	return "[" + c.Type + "]"
}

// cut is clip that also counts the bytes left out.
func cut(s string, n int) (string, int) {
	out := clip(s, n)
	return out, len(s) - len(out)
}
