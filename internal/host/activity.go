package host

import (
	"encoding/json"
	"hash/fnv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/plan"
)

// Activity bounds. Message text is coalesced per message and capped per turn;
// other updates keep a bounded raw copy. Unknown kinds keep more, verbatim.
const (
	textFlush       = 4 << 10
	turnTextBudget  = 64 << 10
	knownRawLimit   = 2 << 10
	unknownRawLimit = 8 << 10
	titleLimit      = 300
	// A tool call keeps its input and output as bounded display text for
	// the transcript (Entry); the rest of a large payload is counted.
	toolInputLimit  = 4 << 10
	toolOutputLimit = 8 << 10
	// titleMemory bounds the tool titles (and outputs) a turn remembers for
	// updates that omit (or repeat) them.
	titleMemory = 512
)

// compactor turns the session/update stream into bounded activity records.
type compactor struct {
	turn    int
	kind    string
	message string
	// open: the current message already has a flushed part, so the next
	// part continues it.
	open    bool
	text    strings.Builder
	used    int // text bytes recorded for this turn
	dropped int
	titles  map[string]string // tool call id -> title, for this turn
	outputs map[string]outputMark
	edits   map[string]*harness.EditCall // of the calls that run
	// modelAt is when the turn last got output only a model response
	// makes: a thought, a new tool call, a plan, a message with a
	// messageId, a report; never a tool's result. plainAt is when it last
	// streamed a message without a messageId, which may be the adapter's
	// own text (limit.go).
	modelAt, plainAt time.Time
	// diag is the turn's last output when it is an agent message none of
	// whose chunks had a messageId (an ErrorStreamer's adapter sends its
	// own errors so, and some model text), while at most lastLimit bytes;
	// for harnessError only, never for a limit.
	diag     strings.Builder
	diagLong bool
	// reader is the session's plugin's limit reader, nil when it reads
	// none; limits is its reader of the current turn (turnLimits).
	reader harness.LimitReader
	// editor is the session's plugin's edit reader, nil when it reads none.
	editor harness.EditReader
	// words is the session's plugin's words reader, nil when it reads none.
	words  harness.WordsReader
	limits harness.TurnLimits
	// rateLimits are the turn's latest rate limit of each window, as sent,
	// and rateLimitAt when the last came: journaled at its end for the usage
	// table.
	rateLimits  []typedRateLimit
	rateLimitAt time.Time
	// calls are the latest status of each tool call the turn started, for
	// toolFailure; callsUnknown: a tool frame was unreadable, or more
	// calls came than titleMemory.
	calls        map[string]string
	callsUnknown bool
}

// outputMark is the output a tool call has journaled this turn: its length
// and hash. An update repeating it, or extending it, journals only what is
// new, since ACP updates carry a call's whole content each time.
type outputMark struct {
	n   int
	sum uint64
}

func sum(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

// begin moves the compactor to turn, returning the records that end the
// previous turn's accumulation; nothing when turn is already current.
func (c *compactor) begin(turn int) []activity {
	if turn == c.turn {
		return nil
	}
	out := c.flush()
	c.turn, c.used, c.dropped, c.titles, c.outputs, c.edits = turn, 0, 0, nil, nil, map[string]*harness.EditCall{}
	c.modelAt, c.plainAt, c.limits = time.Time{}, time.Time{}, nil
	c.rateLimits, c.rateLimitAt = nil, time.Time{}
	c.calls, c.callsUnknown = nil, false
	c.diag.Reset()
	c.diagLong = false
	return out
}

// editReader is the provider's edit reader, or nil when its plugin reads none.
func editReader(plugins *harness.Registry, provider string) harness.EditReader {
	h, _ := plugins.Hosted(provider)
	r, _ := h.(harness.EditReader)
	return r
}

// wordsReader is the provider's words reader, or nil when its plugin reads none.
func wordsReader(plugins *harness.Registry, provider string) harness.WordsReader {
	h, _ := plugins.Hosted(provider)
	r, _ := h.(harness.WordsReader)
	return r
}

// add returns the records to append for one update, in order.
func (c *compactor) add(turn int, u acp.Update) []activity {
	out := c.begin(turn)
	c.observe(u, time.Now())
	if text, ok := u.Text(); ok {
		if c.kind != u.Kind || c.message != u.MessageID() {
			out = append(out, c.flushText()...)
			c.kind, c.message, c.open = u.Kind, u.MessageID(), false
		}
		room := turnTextBudget - c.used - c.text.Len()
		if room <= 0 {
			c.dropped += len(text)
			return out
		}
		if len(text) > room {
			c.dropped += len(text) - room
			text = clip(text, room)
		}
		c.text.WriteString(text)
		if c.text.Len() >= textFlush {
			out = append(out, c.flushText()...)
		}
		return out
	}
	out = append(out, c.flushText()...)
	c.open = false
	call, ok := u.ToolCall()
	if u.Kind == "tool_call" || u.Kind == "tool_call_update" {
		c.noteTool(u.Kind, call, ok)
	}
	if ok {
		call.Title = clipTitle(call.Title)
		// A tool_call_update often omits the title its tool_call gave.
		switch {
		case call.Title == "":
			call.Title = c.titles[call.ToolCallID]
		case len(c.titles) < titleMemory:
			if c.titles == nil {
				c.titles = map[string]string{}
			}
			c.titles[call.ToolCallID] = call.Title
		}
		a := activity{Kind: u.Kind, ToolCall: &call}
		a.Input, a.InputCut, a.Output, a.OutputCut, a.OutputDiff = toolText(u.Raw)
		if c.words != nil {
			a.Words = OneLine(c.words.HostedWords(u.Raw), LineLimit)
		}
		a.takeCommand(u.Raw)
		a.Edit = c.edit(call.ToolCallID, u.Raw)
		c.newOutput(call.ToolCallID, &a)
		return append(out, a)
	}
	if title, ok := u.SessionTitle(); ok {
		title = OneLine(title, 128*utf8.UTFMax)
		return append(out, activity{Kind: u.Kind, Title: &title})
	}
	if u.Kind == "plan" {
		p := plan.Invalid()
		if items, err := u.Plan(); err == nil {
			p = plan.Bound(items)
		}
		return append(out, activity{Kind: u.Kind, Plan: &p})
	}
	limit := knownRawLimit
	if !u.Known() {
		limit = unknownRawLimit
	}
	if len(u.Raw) > limit {
		return append(out, activity{Kind: u.Kind, Bytes: len(u.Raw), Truncated: true})
	}
	return append(out, activity{Kind: u.Kind, Raw: u.Raw})
}

// newOutput keeps only the part of a call's output not journaled before:
// none when it repeats, the rest (OutputCont) when it extends it.
func (c *compactor) newOutput(id string, a *activity) {
	if a.Output == "" {
		return
	}
	prev, seen := c.outputs[id]
	mark := outputMark{len(a.Output), sum(a.Output)}
	if seen && len(a.Output) >= prev.n && sum(a.Output[:prev.n]) == prev.sum {
		a.Output = a.Output[prev.n:]
		a.OutputCont = a.Output != ""
		a.OutputDiff = max(0, a.OutputDiff-prev.n)
	}
	if seen || len(c.outputs) < titleMemory {
		if c.outputs == nil {
			c.outputs = map[string]outputMark{}
		}
		c.outputs[id] = mark
	}
}

// edit takes an update into its call's state, and gives what the call changed
// once it completed; the state goes when the call ends. An update may still come
// after that (Claude Code's hook).
func (c *compactor) edit(id string, update json.RawMessage) *harness.Edit {
	status, started := c.calls[id]
	if c.editor == nil || !started {
		return nil
	}
	if c.edits[id] == nil {
		c.edits[id] = &harness.EditCall{}
	}
	e := c.editor.HostedEdit(c.edits[id], update)
	if status == "completed" || status == "failed" {
		delete(c.edits, id)
	}
	if status != "completed" {
		return nil
	}
	return e
}

func (c *compactor) flushText() []activity {
	if c.text.Len() == 0 {
		return nil
	}
	a := activity{Kind: c.kind, Text: c.text.String(), Cont: c.open}
	c.used += c.text.Len()
	c.text.Reset()
	c.open = true
	return []activity{a}
}

// flush ends the current turn's accumulation, noting dropped text.
func (c *compactor) flush() []activity {
	out := c.flushText()
	c.open = false
	if c.dropped > 0 {
		out = append(out, activity{Kind: "text_budget", Bytes: c.dropped, Truncated: true})
		c.dropped = 0
	}
	return out
}

// lastLimit bounds the agent message harnessError looks at: a harness
// error is one short line, and a longer message is the agent's own text.
const lastLimit = 512

// harnessError is what the harness said when it ended the turn on its own
// side, as one line, or "". It comes only from the turn's RPC error, which an
// adapter returns for its own failure (such as "API Error: 529 Overloaded"),
// or from the turn's diagnostic (its last output, a message without a
// messageId) when one of the session's streamers (errorStreamers) knows the
// text. That channel also carries some model text, so the line is a hint for
// the idle notice, never a limit. Prose that mentions a rate limit is the
// agent's own: a missed harness error is better than a false one.
func harnessError(streamers []harness.ErrorStreamer, rpcError, diag string) string {
	if rpcError != "" {
		return oneLine(rpcError)
	}
	msg := strings.TrimSpace(diag)
	for _, s := range streamers {
		if s.StreamedError(msg) {
			return oneLine(msg)
		}
	}
	return ""
}

// turnOutcome decides, once at the turn end, the turn's harness error and
// whether the provider refused it. The adapter ended it with ACP's
// stopReason "refusal" (claude-agent-acp): refused, and the message is the
// harness error only from a known source (the RPC error or a streamer's
// diagnostic), since its last message may be the agent's own. Or one of
// the session's streamers (harness.RefusalReader: codex-acp) reads the
// prompt's typed RPC error as a refusal: refused, and the harness error is
// the RPC error, its one known source; the streamed text stays in the
// activity (a warning streams in the same framing). Text alone never
// makes a refusal; ordinary diagnostics and RPC errors are classified as
// before (harnessError).
func turnOutcome(stopReason string, rpc *acp.RPCError, rpcError string, streamers []harness.ErrorStreamer, diag string) (harnessErr string, refused bool) {
	harnessErr = harnessError(streamers, rpcError, diag)
	if stopReason == "refusal" {
		return harnessErr, true
	}
	if rpc == nil {
		return harnessErr, false
	}
	for _, s := range streamers {
		if r, ok := s.(harness.RefusalReader); ok {
			if r.Refusal(rpc.Code, rpc.Data) {
				return harnessErr, true
			}
		}
	}
	return harnessErr, false
}

// oneLine is text's first non-empty line, without control characters and
// clipped to titleLimit.
func oneLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, line))
		if line != "" {
			return clip(line, titleLimit)
		}
	}
	return ""
}

// clipTitle bounds a tool call's title to titleLimit bytes. A cut title ends
// in "…": a title is often the whole command, and every surface that shows it
// (the menu bar, the phone, a task read) must not present a cut command as
// the whole one.
func clipTitle(s string) string {
	if len(s) <= titleLimit {
		return s
	}
	return clip(s, titleLimit-len("…")) + "…"
}

// clip cuts s to at most n bytes on a rune boundary.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
