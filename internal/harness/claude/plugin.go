// Package claude is the Claude Code originator plugin. A Claude Code session
// is the pull originator "claude:<session id>": the Cuejack plugin's Mod,
// which Claude Code runs inside the session, registers a waiter, long-polls
// the session's notices over the agent socket and submits each digest as a
// turn (integrations/claude-code). This package names the plugin to the
// daemon and installs the Claude Code plugin for the owner.
package claude

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Name is the plugin name and the originator binding prefix.
const Name = "claude"

// Plugin is the Claude pull plugin.
type Plugin struct{ changes *harness.ConversationSignals }

// New is the daemon's Claude plugin, with hints for open conversations.
func New() Plugin { return Plugin{changes: &harness.ConversationSignals{}} }

func (Plugin) Name() string       { return Name }
func (Plugin) Kind() harness.Kind { return harness.Pull }

// Modes: the Mod steers with $.session.append and interrupts with
// $.turn.abort, each bound to the turn id it reported (phase-c probes 2).
func (Plugin) Modes() []string { return []string{task.DeliverySteer, task.DeliveryInterrupt} }

// CheckAddress takes only the transcript the Mod registers with its waiter:
// nothing pushes to a Claude Code session, and the path is checked again at
// each read.
func (Plugin) CheckAddress(raw json.RawMessage) error {
	_, err := address(raw)
	return err
}

// RecognizeClient knows Claude Desktop, whose clientInfo name is "claude-ai": a
// desktop app that joins.
func (Plugin) RecognizeClient(name string) (string, bool, bool) {
	if strings.EqualFold(name, "claude-ai") {
		return Name, true, true
	}
	return "", false, false
}

// report is what the Mod reports (hooks/logic.js): its ring of the main
// loop's current or last turn, and the session's custom title.
type report struct {
	TimedInputs bool `json:"timedInputs"`
	// State is what the Mod saw of the session: "idle" after a start or a
	// turn's end, "working" from a turn's start to its end, absent when it
	// saw neither since it loaded.
	State string `json:"state"`
	// Stopped: a person stopped the last turn, and Claude Code takes no prompt
	// of the Mod until somebody sends input in its window.
	Stopped bool       `json:"stopped"`
	TurnID  string     `json:"turnId"`
	Running bool       `json:"running"`
	Ended   string     `json:"ended"`
	Prompt  string     `json:"prompt"`
	Steps   []ringStep `json:"steps"`
	// StepSeq distinguishes a new tool from an identical bounded ring.
	StepSeq uint64 `json:"stepSeq"`
	Text    string `json:"text"`
	At      string `json:"at"`
	// Rebuilt marks a ring rebuilt from the transcript after a reload: it
	// has no time and says nothing of the state.
	Rebuilt bool    `json:"rebuilt"`
	Name    *string `json:"name"`
	// NameSource is "user" for a custom title (/rename) and "auto" for the
	// title Claude Code writes on its own; a Mod from before it reported
	// custom titles only, so a name without a source is the user's.
	NameSource string `json:"nameSource"`
}

// stoppedByHand is an idle row's reason, for the owner and for other agents.
const stoppedByHand = "Stopped by hand. Messages wait until someone types in its window."

// ringStep is one tool call of the Mod's ring.
type ringStep struct {
	Tool   string `json:"tool"`
	Result string `json:"result"`
	Error  bool   `json:"error"`
}

// line is the step's activity line: "Tool", " (error)" when it failed,
// then ": result" (the current step is cut from it).
func (s ringStep) line() string {
	line := s.Tool
	if s.Error {
		line += " (error)"
	}
	if s.Result != "" {
		line += ": " + s.Result
	}
	return line
}

// Observe reads what each session's Mod reported under the session's current
// waiter (the daemon passes no older report) and, beside it, Claude Code's own
// session record.
func (Plugin) Observe(ctx context.Context, pass *harness.Pass, targets []harness.Target, activity bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		nv := viewRecords(ctx, pass, t)
		out[t.Native] = observe(t, nv, activity)
		if nv.gone {
			o := out[t.Native]
			o.ProcessGone = true
			out[t.Native] = o
		}
	}
	return out
}

// observe is one session's observation from its records' view and the
// Mod's report.
func observe(t harness.Target, nv nativeView, activity bool) harness.Observation {
	if nv.ended != "" {
		switch classifyEnd(t) {
		case endContinued:
			return harness.Observation{Status: task.StatusUnverifiable,
				Why: "Its conversation continued in another session. That session takes over when its Cuejack Mod registers."}
		case endUnknown:
			why := nv.ended + " Its transcript does not show how the conversation ended."
			if nv.gone {
				why = "Its process is gone, but its transcript does not show how the conversation ended."
			}
			return harness.Observation{Status: task.StatusUnverifiable, Why: why}
		}
		return harness.Observation{Status: task.StatusUnverifiable, Ended: true, Why: nv.ended}
	}
	o, stopped := observeReport(t, activity && !t.Silent)
	if nv.live != nil {
		o.Sighting = nv.sighting
		status, why, at := recordStatus(*nv.live)
		if status != "" && (o.Status == task.StatusUnverifiable || at.After(o.LastActive)) {
			o.Status, o.Why = status, why
		}
		if at.After(o.LastActive) {
			o.LastActive = at
		}
	}
	if stopped && o.Status == task.StatusIdle { // also when only the record says idle, after a reload of the Mod
		o.Why = stoppedByHand
	}
	o.InputTimings = (Plugin{}).InputTimings(t)
	return o
}

// observeReport is what the Mod's report says, and whether a person's Stop
// holds messages; a silent Mod's report gives its last activity only, and no
// reason: the daemon knows since when it is silent.
func observeReport(t harness.Target, activity bool) (harness.Observation, bool) {
	var r report
	if len(t.Report) == 0 || json.Unmarshal(t.Report, &r) != nil {
		if t.Silent {
			return harness.Observation{Status: task.StatusUnverifiable}, false
		}
		return harness.Observation{Status: task.StatusUnverifiable, Why: "The Mod of this session has not reported since it loaded."}, false
	}
	o := harness.Observation{}
	switch {
	case t.Silent:
		o.Status = task.StatusUnverifiable
	case r.State == "working":
		o.Status = task.StatusWorking
	case r.State == "idle":
		o.Status = task.StatusIdle
	default:
		o.Status, o.Why = task.StatusUnverifiable, "The Mod of this session has not seen a turn start or end since it loaded."
	}
	// The ring's time is its last turn start or end; a rebuilt ring has none.
	o.LastActive, _ = time.Parse(time.RFC3339Nano, r.At)
	o.Reply = r.reply()
	// The current step is the ring's latest tool call of the running turn; a
	// rebuilt ring says nothing of a running turn.
	if o.Status == task.StatusWorking && r.Running && !r.Rebuilt && len(r.Steps) > 0 {
		o.Step = harness.Step{Line: r.Steps[len(r.Steps)-1].line(), Ends: []string{" (error)", ": "}}
	}
	if activity && (r.TurnID != "" || r.Prompt != "") {
		a := &harness.Activity{TurnID: r.TurnID, Running: r.Running, Ended: r.Ended, Prompt: r.Prompt, Text: r.Text, At: r.At}
		if r.Rebuilt {
			a.Running, a.Ended = false, "unknown: rebuilt from the transcript after the Mod loaded"
		}
		for _, s := range r.Steps {
			a.Steps = append(a.Steps, s.line())
		}
		o.Activity = a
	}
	return o, r.Stopped && !t.Silent
}

// reply is the last answer that the ring has; a rebuilt ring has no time.
func (r report) reply() harness.Reply {
	if r.Running || r.Text == "" {
		return harness.Reply{}
	}
	at, _ := time.Parse(time.RFC3339Nano, r.At)
	return harness.Reply{ID: r.TurnID, At: at, Text: r.Text}
}

// Turned says whether a Mod report shows a turn the session ran, or a name
// that the user gave this session, which counts as one, and the ring's last
// answer. Beside no turn, the Mod reports only such a name as the user's.
func (Plugin) Turned(raw json.RawMessage) (bool, harness.Reply) {
	var r report
	if json.Unmarshal(raw, &r) != nil {
		return false, harness.Reply{}
	}
	named := r.NameSource == harness.NameUser && r.Name != nil && *r.Name != ""
	return r.TurnID != "" || r.Prompt != "" || r.Rebuilt || r.State == "working" || named, r.reply()
}

// SessionName is the session's name as the Mod last reported it: its custom
// title (/rename, source user), else the title Claude Code wrote into the
// transcript (source auto); none before either.
func (Plugin) SessionName(_ context.Context, _ *harness.Pass, t harness.Target) (harness.Name, error) {
	var r report
	if len(t.Report) == 0 || json.Unmarshal(t.Report, &r) != nil || r.Name == nil || *r.Name == "" {
		return harness.Name{}, nil
	}
	if r.NameSource == harness.NameAuto {
		return harness.Name{Text: *r.Name, Source: harness.NameAuto}, nil
	}
	return harness.Name{Text: *r.Name, Source: harness.NameUser}, nil
}

// InputFiles: a Claude Code session reads files by their paths, pictures too.
// The Mod's $.prompt.submit takes text only (Claude Code 2.1.357), so no
// picture goes as an image.
func (Plugin) InputFiles() {}

// InputTimings uses only the current Mod report. session.append supports
// a user-role row at a safe point; turn.abort names the exact running turn.
func (Plugin) InputTimings(t harness.Target) []string {
	var r report
	if !t.Silent && json.Unmarshal(t.Report, &r) == nil && r.TimedInputs {
		return []string{"queue", "steer", "interrupt"}
	}
	return []string{"queue"}
}
