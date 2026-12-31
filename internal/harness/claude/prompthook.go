package claude

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// The PermissionRequest hook. Claude Code starts one hook per permission or question
// dialog, beside the dialog, and the first answer wins. The hook opens its
// prompt over the agent socket and waits for the owner's choice; it prints that
// decision, or exits with no output, which leaves the dialog as it is. Claude
// Code does not stop the hook when the terminal answers, so the hook watches
// the session record for that itself; Escape stops it with SIGTERM.

// HookTimeout is the hook's timeout in hooks.json, in seconds; the hook
// releases itself hookMargin before it.
const (
	HookTimeout = 3600
	hookMargin  = 30 * time.Second
)

// Hook timing: how long the hook looks for its session's record to show
// the dialog, how often it checks whether the terminal settled it, and
// how long after a stop it looks for that evidence.
var (
	recordWait  = 3 * time.Second
	settleEvery = 500 * time.Millisecond
	waitChunk   = time.Second
	stopGrace   = 300 * time.Millisecond
)

// maxHookInput bounds the hook's stdin.
const maxHookInput = 1 << 20

// Answer texts Claude Code gives the model.
const denyMessage = "The user denied this tool use."

// Tool names with their own prompt shape.
const (
	toolAskUser  = "AskUserQuestion"
	toolExitPlan = "ExitPlanMode"
)

// Option ids of a permission prompt.
const (
	optionAllow = "allow"
	optionDeny  = "deny"
)

// hookInput is the part of the hook's stdin Cuejack reads: one dialog's
// tool and input.
type hookInput struct {
	SessionID string          `json:"session_id"`
	Event     string          `json:"hook_event_name"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
}

// RunPromptHook is the hook (harness.PromptHook). Every failure returns
// with nothing written.
func (Plugin) RunPromptHook(ctx context.Context, hook harness.HookIO, link harness.PromptLink) error {
	ctx, cancel := context.WithTimeout(ctx, HookTimeout*time.Second-hookMargin)
	defer cancel()
	if hook.Getenv("CUEJACK_ROLE") == "executor" {
		return nil
	}
	var in hookInput
	raw, err := io.ReadAll(io.LimitReader(hook.In, maxHookInput+1))
	if err != nil || len(raw) > maxHookInput || json.Unmarshal(raw, &in) != nil {
		return errors.New("the hook input is not a PermissionRequest")
	}
	if in.Event != harness.HookPermission || in.SessionID == "" || in.ToolName == "" {
		return errors.New("the hook input is not a PermissionRequest")
	}
	configDir := configDirOf(hook.Getenv)
	pid, _ := strconv.Atoi(hook.Getenv("CLAUDE_PID"))
	// The dialog must be on screen: a session record that waits proves it.
	// Without one (a run with no terminal, an unchecked release) the hook
	// releases at once.
	rec := recordWatch{path: recordPath(configDir, pid), session: in.SessionID}
	if pid <= 0 || !rec.awaitWaiting(ctx) {
		return nil
	}
	p := buildPrompt(in)
	// The open is an identity entry: the daemon answers the role the session
	// serves, which the wait and the close name.
	originator, err := link.Open(ctx, Name+":"+in.SessionID, p)
	if err != nil {
		return err
	}
	report := func(outcome string) {
		done, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		_ = link.Close(done, originator, p.ID, outcome)
	}
	// stopped is a stop with no output: settled when the record shows the
	// terminal settled the dialog within stopGrace (Escape stops the hook
	// first), else released, which claims nothing.
	stopped := func() {
		if rec.settledWithin(stopGrace) {
			report(harness.HookSettled)
			return
		}
		report(harness.HookReleased)
	}
	next := time.Now()
	for {
		if time.Now().After(next) {
			if rec.settled() {
				report(harness.HookSettled)
				return nil
			}
			next = time.Now().Add(settleEvery)
		}
		choice, ok, err := link.Wait(ctx, originator, p.ID, waitChunk)
		if err != nil || ctx.Err() != nil {
			stopped()
			return err
		}
		if !ok {
			continue
		}
		out, err := decision(in, p, choice)
		if err != nil {
			report(harness.HookReleased)
			return err
		}
		// The terminal may have answered while the choice came: check the
		// record once more right before the output. What is left is Claude
		// Code's own race after the output.
		if rec.settled() {
			report(harness.HookSettled)
			return nil
		}
		if _, err := hook.Out.Write(out); err != nil {
			report(harness.HookReleased)
			return err
		}
		report(harness.HookEmitted)
		return nil
	}
}

// recordWatch follows the session's record. The hook's dialog shows as status
// waiting; the hook keeps that record as its baseline (status, waitingFor and
// statusUpdatedAt, which Claude Code writes on every status transition). Any later change of it (a busy interval in
// between, a new waiting write, another session, no record) means the hook can
// no longer prove its dialog is the open one: it counts as settled. This may
// hide a dialog that is still open; the terminal still answers it.
type recordWatch struct {
	path, session string
	base          record
	seen          bool
}

// read reads the record: ok false when it is not this session's record of
// a checked release; gone when no record is there, or when a valid record
// of the same process names another session (a /clear or a resume in it:
// the dialog the hook was started for is gone).
func (w *recordWatch) read() (r record, ok, gone bool) {
	r, err := readRecord(w.path)
	if errors.Is(err, errNoRecord) {
		return record{}, false, true
	}
	if err != nil || !r.checked() {
		return record{}, false, false
	}
	if r.SessionID != w.session {
		return record{}, false, true
	}
	return r, true, false
}

// awaitWaiting waits up to recordWait for the record to show the dialog.
func (w *recordWatch) awaitWaiting(ctx context.Context) bool {
	deadline := time.Now().Add(recordWait)
	for {
		r, ok, gone := w.read()
		if ok && r.Status == "waiting" {
			w.seen, w.base = true, r
			return true
		}
		if gone {
			return false
		}
		if !time.Now().Before(deadline) || sleep(ctx, 50*time.Millisecond) != nil {
			return false
		}
	}
}

// settled reports that the record is no longer the baseline: it left
// waiting, was written again, names another session or went away. An
// unreadable record (a partial write) proves nothing.
func (w *recordWatch) settled() bool {
	r, ok, gone := w.read()
	return gone || (ok && (r.Status != w.base.Status || r.WaitingFor != w.base.WaitingFor || r.StatusUpdatedAt != w.base.StatusUpdatedAt))
}

// settledWithin looks for settlement for up to d.
func (w *recordWatch) settledWithin(d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if w.settled() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// buildPrompt is the prompt of one hook's dialog, from the hook's own input:
// one hook is one dialog, so its prompt has its own random id. ExitPlanMode
// offers nothing, as Claude Code ignores a hook's allow there. Its title is the
// command itself (summary), never the agent's words on it (stepSummary).
func buildPrompt(in hookInput) harness.Prompt {
	p := harness.Prompt{ID: randomID(), Kind: harness.PermissionPrompt, Title: in.ToolName, Created: time.Now()}
	if s := summary(in.ToolInput); s != "" {
		p.Title = in.ToolName + ": " + s
		if d := compact(in.ToolInput); d != s {
			p.Detail = d
		}
	}
	switch in.ToolName {
	case toolAskUser:
		p.Kind, p.Detail = harness.QuestionPrompt, ""
		var q askInput
		if json.Unmarshal(in.ToolInput, &q) == nil {
			for _, x := range q.Questions {
				pq := harness.PromptQuestion{Text: x.Question, Header: x.Header, Multi: x.MultiSelect, Other: true,
					Options: []harness.PromptLabel{}}
				for _, o := range x.Options {
					pq.Options = append(pq.Options, harness.PromptLabel{Label: o.Label, Description: o.Description})
				}
				p.Questions = append(p.Questions, pq)
			}
			if len(q.Questions) > 0 {
				p.Title = q.Questions[0].Question
			}
		}
		if len(p.Questions) == 0 {
			p.Note = harness.InTerminal
		}
	case toolExitPlan:
		p.Title, p.Detail, p.Note = "Plan ready for review", "", harness.InTerminal
	default:
		p.Options = []harness.PromptOption{{ID: optionAllow, Label: "Allow once", Kind: harness.OptionAllowOnce},
			{ID: optionDeny, Label: "Deny", Kind: harness.OptionRejectOnce}}
	}
	return p
}

func randomID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "cjp_" + hex.EncodeToString(b[:])
}

// askInput is AskUserQuestion's input.
type askInput struct {
	Questions []struct {
		Question string `json:"question"`
		Header   string `json:"header"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
		MultiSelect bool `json:"multiSelect"`
	} `json:"questions"`
}

// decision is the hook's output for the owner's choice.
func decision(in hookInput, p harness.Prompt, c harness.PromptChoice) ([]byte, error) {
	if harness.CheckChoice(p, c) != nil {
		return nil, harness.ErrBadChoice
	}
	var d map[string]any
	switch {
	case p.Kind == harness.QuestionPrompt:
		var input map[string]any
		if json.Unmarshal(in.ToolInput, &input) != nil {
			return nil, errors.New("the question's input is not an object")
		}
		answers := map[string]string{}
		for i, q := range p.Questions {
			a := c.Answers[i]
			answers[q.Text] = a.Text
			if a.Text == "" {
				answers[q.Text] = strings.Join(a.Labels, ", ")
			}
		}
		input["answers"] = answers
		d = map[string]any{"behavior": "allow", "updatedInput": input}
	case c.Option == optionAllow:
		d = map[string]any{"behavior": "allow"}
	case c.Option == optionDeny:
		d = map[string]any{"behavior": "deny", "message": denyMessage}
	default:
		return nil, harness.ErrBadChoice
	}
	b, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": harness.HookPermission, "decision": d}})
	if err != nil {
		return nil, fmt.Errorf("encode the decision: %w", err)
	}
	return append(b, '\n'), nil
}
