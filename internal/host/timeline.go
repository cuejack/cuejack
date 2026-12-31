package host

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LineLimit bounds a timeline line in bytes.
const LineLimit = 160

// OneLine makes s one short, terminal-safe line: control and format
// characters (newlines, escape sequences, bidirectional overrides) become
// spaces, runs of white space collapse, and the result is cut to max bytes
// on a rune boundary with an ellipsis.
func OneLine(s string, max int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if blank(r) {
			space = b.Len() > 0
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	out := b.String()
	if len(out) > max {
		out = clip(out, max-len("…")) + "…"
	}
	return out
}

// blank reports whether OneLine turns r into white space.
func blank(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) || r == unicode.ReplacementChar
}

// PreviewLimit bounds a Preview's text: more than a line shows.
const PreviewLimit = 2 * LineLimit

// Preview is streamed text (a message's or thought's part, or parts joined)
// as the timeline shows it: one terminal-safe line in OneLine's form that
// keeps one space at an edge where the text has white space, so parts join
// at their word boundaries; at most PreviewLimit bytes. Cut says text was
// left out, here or before (an entry's textCut). It is display state: a
// viewer never infers it from the text.
type Preview struct {
	Text string
	Cut  bool
}

// NewPreview makes the preview of a part's text; cut: text was already left
// out.
func NewPreview(s string, cut bool) Preview {
	core := OneLine(s, len(s)+len("…")) // never cut: OneLine only shrinks
	r, _ := utf8.DecodeRuneInString(s)
	last, _ := utf8.DecodeLastRuneInString(s)
	switch {
	case core == "" && s != "":
		core = " "
	case core != "":
		if blank(r) {
			core = " " + core
		}
		if blank(last) {
			core += " "
		}
	}
	return Preview{Text: core, Cut: cut}.bound()
}

// Join appends the next part's preview. Nothing follows a cut preview.
func (p Preview) Join(next Preview) Preview {
	if p.Cut {
		return p
	}
	text := next.Text
	if strings.HasSuffix(p.Text, " ") {
		text = strings.TrimPrefix(text, " ")
	}
	return Preview{Text: p.Text + text, Cut: next.Cut}.bound()
}

func (p Preview) bound() Preview {
	if len(p.Text) > PreviewLimit {
		p.Text, p.Cut = clip(p.Text, PreviewLimit), true
	}
	return p
}

// Line is the timeline line "LABEL: TEXT" within LineLimit, and whether it
// is cut: then it ends with an ellipsis that marks the cut, also when the
// text itself ends with one.
func (p Preview) Line(label string) (string, bool) {
	line := label + ": " + strings.TrimSpace(p.Text)
	if !p.Cut && len(line) <= LineLimit {
		return line, false
	}
	return clip(line, LineLimit-len("…")) + "…", true
}

// Clip cuts s to at most n bytes on a rune boundary.
func Clip(s string, n int) string { return clip(s, n) }

// Timeline labels for update kinds; kinds not listed keep their own name.
var updateLabels = map[string]string{
	"agent_message_chunk": "message",
	"agent_thought_chunk": "thought",
	"tool_call":           "tool",
	"tool_call_update":    "tool",
	"plan":                "plan updated",
	"current_mode_update": "mode changed",
	"text_budget":         "text truncated",
}

// silentUpdates are kinds outside the timeline: the prompt echo (which
// carries the attempt footer), and command lists, token usage and session
// titles, which real adapters send around every turn.
var silentUpdates = map[string]bool{"user_message_chunk": true, "available_commands_update": true, "usage_update": true, "session_info_update": true}

// summarize is the line of one activity record. It carries display text the
// executor itself produced (message text, tool titles), never tool input.
func summarize(a activity) string {
	label := updateLabels[a.Kind]
	if label == "" {
		label = a.Kind
	}
	switch {
	case a.ToolCall != nil:
		title := a.ToolCall.Title
		if title == "" {
			title = a.ToolCall.Kind
		}
		label += ": " + title
		if a.ToolCall.Status != "" {
			label += " (" + a.ToolCall.Status + ")"
		}
	case a.Text != "":
		label += ": " + a.Text
	case a.Truncated:
		label += fmt.Sprintf(": %d bytes", a.Bytes)
	}
	return OneLine(label, LineLimit)
}

// TimelineLine is the one-line timeline entry of a journal record: tool
// calls, messages, permission waits and answers, turn ends, stop evidence,
// idle, reports, recovery and settings. ok is false for records outside the
// timeline. Lines name no originator, session or thread binding and no tool
// input: only what the executor displayed and what the host observed.
func TimelineLine(r Record) (line string, ok bool, err error) {
	decode := func(v any) error {
		if len(r.Data) == 0 {
			return nil
		}
		if err := json.Unmarshal(r.Data, v); err != nil {
			return fmt.Errorf("journal seq %d (%s): %w", r.Seq, r.Type, err)
		}
		return nil
	}
	switch r.Type {
	case RecActivity:
		var v activity
		if err := decode(&v); err != nil || silentUpdates[v.Kind] {
			return "", false, err
		}
		return summarize(v), true, nil
	case RecPromptIntent:
		line = "turn started"
	case RecApprovalRequested:
		var v approvalRequested
		if err := decode(&v); err != nil {
			return "", false, err
		}
		title := v.ToolCall.Title
		if title == "" {
			title = v.ToolCall.Kind
		}
		line = "permission requested: " + title
	case RecApprovalDecided:
		var v approvalDecided
		if err := decode(&v); err != nil {
			return "", false, err
		}
		answer := v.OptionID
		if v.Outcome == "cancelled" {
			answer = "cancelled"
		}
		line = "permission answered: " + answer + " (by " + v.By + ")"
	case RecApprovalWithdrawn:
		line = "permission withdrawn by the executor"
	case RecApprovalLost:
		line = "permission lost: its adapter is gone"
	case RecQuestionRequested:
		var v questionRequested
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "question asked: " + v.Message
		if v.Mode == "url" {
			line = "question asked (open a link): " + v.Message
		}
	case RecQuestionRefused:
		var v questionRefused
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "question refused: " + v.Reason
	case RecQuestionAnswered:
		var v questionAnswered
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "question answered: " + v.Action + " (by " + v.By + ")"
	case RecQuestionWithdrawn:
		line = "question withdrawn by the executor's adapter"
	case RecQuestionCompleted:
		line = "question completed: the executor says the link flow finished"
	case RecQuestionLost:
		line = "question lost: its adapter is gone"
	case RecCancelRequested:
		line = "cancel requested"
	case RecTurnEnd:
		var v turnEnd
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "turn ended: " + v.StopReason
		if v.Error != "" {
			line = "turn failed: " + v.Error
		}
	case RecStopEvidence:
		var v stopEvidence
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "stopped: " + v.Kind
	case RecIdle:
		var v idleRecord
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "idle: the turn ended without a report"
		if v.Refused {
			line = "idle: the provider refused the turn"
		}
	case RecReport:
		var v reportRecord
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "report: " + v.Report.Outcome + ": " + v.Report.Summary
		if v.Late {
			line = "late " + line
		}
	case RecSend:
		var v sendRecord
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "sent a message to " + v.To + ": " + v.Text
	case RecSteerIntent:
		var v steerIntent
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "steering message " + v.MessageID + " into the turn"
	case RecSteerResult:
		var v steerResult
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "steer of message " + v.MessageID + ": " + v.Outcome
		if v.Reason != "" {
			line += ": " + v.Reason
		}
	case RecFollowUpHeld:
		var v followUpHeld
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "followUp message " + v.MessageID + " waits for the turn's report"
	case RecFollowUpShown:
		var v followUpShown
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "report not recorded: showed followUp " + strings.Join(v.MessageIDs, ", ") + " to the executor"
	case RecSteerOverdue:
		var v steerOverdueRecord
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "steer " + v.MessageID + " unanswered after the turn: new turns wait; Cuejack stops the adapter at " + v.Deadline
		if v.Stage == "stopping" {
			line = "steer " + v.MessageID + " unanswered: Cuejack stops the adapter; the next turn starts a new one"
		}
	case RecRecovery:
		var v recoveryRecord
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "recovery: " + v.Verdict + ": " + v.Reason
	case RecResolved:
		var v resolvedRecord
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "resolved by the owner (" + v.Basis + ")"
		if len(v.Settled) > 0 {
			line += fmt.Sprintf("; %d recorded processes that cannot be checked are settled", len(v.Settled))
		}
	case RecProcessesSettled:
		var v processesSettled
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = fmt.Sprintf("the owner confirmed that %d recorded processes that cannot be checked stopped", len(v.Procs))
	case RecPromptCancelled:
		line = "cancelled before the prompt was received"
	case RecSleepStoppedWork:
		line = SleepStoppedLine
	case RecSettingsChanged:
		var v settingsChanged
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "changed by the " + v.By + ": " + describe(v.Changed) + " (unverified)"
	case RecSettingsAdjusted:
		var v settingsAdjusted
		if err := decode(&v); err != nil {
			return "", false, err
		}
		line = "settings: " + describe(v.Effective)
		if len(v.Unverified) > 0 {
			line += " (unverified: " + strings.Join(v.Unverified, ", ") + ")"
		}
		if v.Error != "" {
			line = "settings failed: " + v.Error
		}
	default:
		return "", false, nil
	}
	return OneLine(line, LineLimit), true, nil
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// describe renders settings as sorted key=value pairs.
func describe(settings map[string]string) string {
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+settings[k])
	}
	return strings.Join(parts, " ")
}
