package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// SessionField is the argument that a Mod loaded before this build still
// writes into every Cuejack tool call: a session keeps its Mod until it
// reloads.
const SessionField = "session_id"

// Binder binds each call to the Claude Code session whose Cuejack Mod named
// it (CallSession, by the tool-use id Claude Code sends with the call), as
// `claude:<session id>`. The session must be
// live: its Mod registered with the daemon and polled recently. Otherwise the
// call fails closed with what the human should check, since a Mod that does
// not load says so only in Claude Code's debug log. The id is routing
// metadata, not proof of identity: without a loaded Mod a model could present
// another live session's id, which same-account trust accepts.
type Binder struct {
	CallSession func(call string) (session string, named bool)
	Liveness    func(ctx context.Context, session string) (harness.Live, error)
}

// TakesHome is false: the binder reads no home.
func (Plugin) TakesHome() bool { return false }

// Binder builds the binder of a `cuejack mcp --client claude` server.
func (Plugin) Binder(o harness.BindOptions) (harness.Binder, error) {
	return Binder{CallSession: o.CallSession, Liveness: o.Liveness}, nil
}

// configDirOf is the Claude Code config dir of an environment:
// CLAUDE_CONFIG_DIR, else $HOME/.claude, cleaned (a trailing separator names
// the same dir, as a profile's account and integrate's config dir clean it); ""
// when neither is an absolute path.
func configDirOf(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	dir := getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		if h := getenv("HOME"); filepath.IsAbs(h) {
			dir = filepath.Join(h, ".claude")
		}
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Clean(dir)
}

// checks is what the agent gives its user to check when the Mod is missing:
// the agent runs none of the owner's commands itself.
const checks = "Give your user these checks to run in a terminal: claude --version (Mods need Claude Code 2.1.287 or later); " +
	"claude plugin list (cuejack@cuejack-local installed and enabled; to install it, give your user this command: cuejack integrate claude); " +
	"that the session was not started with --bare, --safe-mode, CLAUDE_CODE_SIMPLE=1 or disableAllHooks, and no managed policy turns Mods off; " +
	"claude --debug logs why a Mod did not load. For what Cuejack sees, give your user this command: cuejack integrate status. " +
	"Then start a new session or resume this one."

func (c Binder) Bind(ctx context.Context, call harness.Call) (string, json.RawMessage, error) {
	args := map[string]json.RawMessage{}
	if trimmed := bytes.TrimSpace(call.Arguments); len(trimmed) > 0 && string(trimmed) != "null" {
		var err error
		if args, err = harness.Members(trimmed); err != nil {
			return "", nil, &harness.BindError{Invalid: true, Message: "arguments must be a JSON object that gives each field once"}
		}
	}
	session, err := c.session(call.Meta, args)
	if err != nil {
		return "", nil, err
	}
	delete(args, SessionField)
	if session == "" {
		return "", nil, &harness.BindError{Message: "Cuejack cannot tell which Claude Code session made this call: " +
			"the Cuejack plugin's Mod did not name it. Retry the call once. If that fails too, the Mod is not loaded in this session. " + checks}
	}
	// The daemon reads the waiter of the role the session serves, and refuses a
	// session that continued elsewhere. The call binds to the session key; the
	// daemon's call entry resolves it.
	l, err := c.Liveness(ctx, session)
	if err != nil {
		return "", nil, err
	}
	switch {
	case !l.Live && l.Registered:
		// The Mod ran in this session: its waiter is late (a busy
		// machine) or was released. The install help does not apply.
		return "", nil, &harness.BindError{Message: "The Cuejack Mod of Claude Code session " + harness.SessionNative(session) + " is not live now: " + l.Reason +
			". Cuejack knows this session. Retry the call in a few seconds."}
	case !l.Live:
		return "", nil, &harness.BindError{Message: "Claude Code session " + harness.SessionNative(session) + " has no live Cuejack Mod (" + l.Reason +
			"). Right after a session starts or the daemon restarts, retry in a few seconds. Otherwise the Mod is not running. " + checks}
	}
	rest, err := json.Marshal(args)
	return session, rest, err
}

// session is the key of the session that made the call, "" when nothing
// names it: the one the Mod named by the call's id, or the one that an older
// Mod wrote into the arguments. Two that differ name none.
func (c Binder) session(rawMeta json.RawMessage, args map[string]json.RawMessage) (string, error) {
	unclear := &harness.BindError{Message: "Cuejack cannot tell which Claude Code session made this call: " +
		"the call names its session in a wrong form, or two sessions. Retry the call without session_id."}
	var written, id, named string
	if raw, ok := args[SessionField]; ok {
		if json.Unmarshal(raw, &written) != nil || written == "" {
			return "", unclear
		}
		written = Name + ":" + written
	}
	if len(rawMeta) > 0 && string(rawMeta) != "null" {
		meta, err := harness.Members(rawMeta)
		if err != nil {
			return "", unclear
		}
		if raw, ok := meta["claudecode/toolUseId"]; ok && (json.Unmarshal(raw, &id) != nil || id == "") {
			return "", unclear
		}
	}
	if id != "" && c.CallSession != nil {
		var ok bool
		if named, ok = c.CallSession(id); ok && (!strings.HasPrefix(named, Name+":") || written != "" && written != named) {
			return "", unclear
		}
	}
	return cmp.Or(named, written), nil
}

// SessionEnv is the variable that Claude Code gives its shell commands.
func (Plugin) SessionEnv() string { return "CLAUDE_CODE_SESSION_ID" }
