package mcp

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// HookToolName is the unlisted tool a harness's own turn hooks call
// (the Codex integration installs them). The model never sees it.
const HookToolName = "hook"

// hookWait bounds the whole call, from its entry through binding and the
// handoff, well inside the hook's own timeout: an answer Codex no longer
// waits for would lose the digest it carries.
const hookWait = 5 * time.Second

// An identifier binds a call as Bind does, without Bind's side effects
// (codex.Binder: no roster join, no address registration), so a session
// that only runs hooks, such as a desktop app's title helper, leaves no
// record.
type identifier interface {
	Identify(c harness.Call) (originator string, arguments json.RawMessage, err error)
}

// hookTool answers a turn hook's mcp_tool call with the hook output Codex
// reads from the tool's text: at a turn's end (Stop) with a digest,
// {"decision":"block","reason":<digest>}, so the turn goes on with it; at a
// turn start (UserPromptSubmit) with a digest, the digest as
// additionalContext; after a tool call (PostToolUse) with a pending set
// that grew, a pointer to it as additionalContext; else an empty text, so
// the turn ends as it would. In a Cuejack executor session (Nested) it
// answers nothing and calls nothing: an executor's notices are not this
// server's to hand.
func hookTool(c Service, b Binder) Tool {
	inputSchema := schema(map[string]any{
		"event": enum("The hook event.", harness.HookPromptSubmit, harness.HookStop,
			harness.HookSessionStart, harness.HookInterrupt, harness.HookPermission, harness.HookPostToolUse),
		"turn_id":         str("The turn the hook runs in."),
		"session_id":      str("The root session of the thread."),
		"cwd":             str("The thread's working directory."),
		"transcript_path": map[string]any{"type": []string{"string", "null"}, "description": "The thread's transcript, null without one."},
		"source":          str("How the session started."),
		"tool_name":       str("The tool that asks for approval, or that ran."),
	}, "event")
	return Tool{Name: HookToolName, Description: "Called by the Cuejack turn hooks, not by the model.", InputSchema: inputSchema,
		Call: func(ctx context.Context, call Call) Result {
			if _, executor := b.(Nested); executor {
				return Result{}
			}
			ctx, cancel := context.WithTimeout(ctx, hookWait)
			defer cancel()
			var who string
			var args json.RawMessage
			var err error
			hc := harness.Call{Arguments: call.Arguments, Meta: call.Meta}
			if id, ok := b.(identifier); ok {
				who, args, err = id.Identify(hc)
			} else {
				who, args, err = b.Bind(ctx, hc)
			}
			if err != nil {
				return failure(err)
			}
			// A turn hook names its session key: it resolves to the role the
			// session serves.
			if who, err = c.Resolve(ctx, who); err != nil {
				return failure(err)
			}
			var a struct {
				Event          string          `json:"event"`
				TurnID         string          `json:"turn_id"`
				SessionID      string          `json:"session_id"`
				Cwd            string          `json:"cwd"`
				TranscriptPath json.RawMessage `json:"transcript_path"`
				Source         string          `json:"source"`
				ToolName       string          `json:"tool_name"`
			}
			if err := decodeArgs(args, &a, inputSchema); err != nil {
				return failure(err)
			}
			h := harness.HookEvent{Event: a.Event, TurnID: a.TurnID, SessionID: a.SessionID, Cwd: a.Cwd, Source: a.Source, ToolName: a.ToolName}
			if len(a.TranscriptPath) > 0 {
				if string(a.TranscriptPath) == "null" {
					h.NullTranscript = true
				} else if json.Unmarshal(a.TranscriptPath, &h.Transcript) != nil {
					return failure(&harness.BindError{Invalid: true, Message: "transcript_path must be a string or null"})
				}
			}
			observer, observes := b.(harness.HookObserver)
			switch a.Event {
			case harness.HookPromptSubmit, harness.HookStop, harness.HookPostToolUse:
				// PostToolUse: the turn's step, then at most a pointer to the
				// pending notices, never their content.
			case harness.HookSessionStart, harness.HookInterrupt, harness.HookPermission:
				// State only: no digest, and no decision on an approval,
				// so Codex shows its own.
				if observes {
					observer.ObserveHook(ctx, hc, h)
				}
				return Result{}
			default:
				return failure(&harness.BindError{Invalid: true, Message: "unknown hook event " + strconv.Quote(a.Event)})
			}
			if observes && a.Event != harness.HookStop {
				observer.ObserveHook(ctx, hc, h)
			}
			var out service.HookAnswer
			if err = ctx.Err(); err == nil {
				out, err = c.Hook(ctx, service.HookRequest{Originator: who, Event: a.Event, TurnID: a.TurnID})
			}
			if observes && a.Event == harness.HookStop {
				// The turn ends unless a digest was handed, also when the
				// handoff failed.
				h.Handed = err == nil && out.Text != ""
				observer.ObserveHook(context.WithoutCancel(ctx), hc, h)
			}
			switch {
			case err != nil && a.Event == harness.HookPostToolUse:
				// A pointer that fails is a pointer lost: it costs nothing,
				// so the tool call shows no failed hook.
				return Result{}
			case err != nil:
				// Past the bound nothing is handed that Codex may drop.
				return failure(err)
			}
			return Result{Text: hookOutput(a.Event, out.Text)}
		}}
}

// hookOutput is the hook's output for Codex: block with the digest at a
// turn's end, the digest or the pointer as additional context at a turn
// start or after a tool call, else empty.
func hookOutput(event, digest string) string {
	var out any
	switch {
	case digest == "":
		return ""
	case event == harness.HookStop:
		out = map[string]string{"decision": "block", "reason": digest}
	case event == harness.HookPromptSubmit, event == harness.HookPostToolUse:
		out = map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": digest}}
	default:
		return ""
	}
	b, err := delivery.Marshal(out)
	if err != nil {
		return ""
	}
	return string(b)
}
