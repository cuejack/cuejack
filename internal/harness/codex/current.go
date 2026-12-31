package codex

import (
	"errors"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// Choice is a judged part of an entry: wanted, not wanted, or either.
type Choice int

const (
	Either Choice = iota
	Yes
	No
)

// Judge inspects the managed entry of e.CodexHome against e as this build
// writes it, with pre-approval as the block has it: on or off is the owner's
// choice. tokenHook says if the block has the token hook group; Either takes both
// forms integrate writes. e.Preapprove and e.TokenHook are not read. integrate
// status, the setup read and the roster all judge an entry with Judge.
func Judge(e Entry, tokenHook Choice) (Installed, error) {
	got, err := Inspect(e.CodexHome, e)
	if err != nil {
		return Installed{}, err
	}
	e.Preapprove = got.Preapproved
	e.TokenHook = tokenHook == Yes || tokenHook == Either && slices.Contains(got.Hooks, TokenHookEvent)
	return Inspect(e.CodexHome, e)
}

// Reason is one typed cause of a gap: why the roster cannot list the
// threads of a CODEX_HOME.
type Reason string

const (
	// NoAppServer: no control socket, so no shared Codex app-server runs.
	NoAppServer Reason = "noAppServer"
	// AppServerUnreachable: a control socket exists, but the app-server
	// did not answer.
	AppServerUnreachable Reason = "appServerUnreachable"
	// NoEntry: config.toml has no Cuejack entry.
	NoEntry Reason = "noEntry"
	// EntryNotCurrent: the managed entry differs from the one this daemon
	// writes (Differs names the parts).
	EntryNotCurrent Reason = "entryNotCurrent"
	// ForeignEntry: config.toml has a cuejack server integrate did not write.
	ForeignEntry Reason = "foreignEntry"
	// ConfigUnreadable: Cuejack cannot read config.toml.
	ConfigUnreadable Reason = "configUnreadable"
	// DaemonUnknown: the daemon does not know its binary or state
	// directory, so it cannot judge the entry.
	DaemonUnknown Reason = "daemonUnknown"
)

// Gap is an Enumerate error that names each reason that holds. Its text says
// only those reasons, and advises integrate codex only for an entry that is
// missing or not current.
type Gap struct {
	Home    string
	Reasons []Reason
	// Differs names the parts of an entry that is not current.
	Differs []Difference
	// Err is the detail of AppServerUnreachable or ConfigUnreadable.
	Err error
}

func (g *Gap) Unwrap() error { return g.Err }

// Short is the gap's short reason for a list: the entry's reason, since no
// shared app-server is how Codex runs by default.
func (g *Gap) Short() string {
	for _, r := range g.Reasons {
		switch r {
		case AppServerUnreachable:
			return "the shared Codex app-server did not answer"
		case NoEntry:
			return "no Cuejack entry in config.toml"
		case EntryNotCurrent:
			return "the Cuejack entry is not current"
		case ForeignEntry:
			return "a cuejack server integrate did not write"
		case ConfigUnreadable:
			return "config.toml cannot be read"
		case DaemonUnknown:
			return "the daemon's binary is unknown"
		}
	}
	return "no shared Codex app-server"
}

func (g *Gap) Error() string {
	has := func(r Reason) bool { return slices.Contains(g.Reasons, r) }
	detail := ""
	if g.Err != nil {
		detail = g.Err.Error()
	}
	if has(AppServerUnreachable) {
		return "The shared Codex app-server did not answer, so Cuejack cannot list the sessions on it. Socket: " + SocketPath(g.Home) + ". Error: " + detail
	}
	var entry, advice string
	switch {
	case has(NoEntry):
		entry = "Its config.toml has no Cuejack entry"
		advice = " Give your user this command: cuejack integrate codex. Then each Codex session that starts there after that is listed from its first hook or Cuejack tool call."
	case has(EntryNotCurrent):
		entry = "The Cuejack entry in its config.toml is not current for this daemon (" + differParts(g.Differs) + ")"
		advice = " To update it, give your user this command: cuejack integrate codex. Then each Codex session that starts there after that is listed from its first hook or Cuejack tool call."
	case has(ForeignEntry):
		entry = "Its config.toml has a cuejack MCP server that the Cuejack integration did not write"
		advice = " The owner removes that server; then give your user this command: cuejack integrate codex."
	case has(ConfigUnreadable):
		entry = "Cuejack cannot read its config.toml (" + detail + ")"
	case has(DaemonUnknown):
		entry = "This daemon does not know its binary or state directory, so it cannot check the Cuejack entry"
	}
	if has(NoAppServer) {
		entry += ", and no shared Codex app-server runs there, so Codex runs each session in its own process (the owner can start a shared one: codex app-server daemon start)."
	} else {
		entry += "."
	}
	return entry + advice
}

// differParts names the parts of an entry that is not current, as
// integrate status names them, in short.
func differParts(ds []Difference) string {
	var out []string
	for _, d := range ds {
		name := map[string]string{"binary": "another binary", "stateDir": "another state directory", "codexHome": "another Codex home",
			"args": "other server arguments", "envVars": "other forwarded variables",
			"hooks": "other hooks"}[d.Part]
		if name == "" {
			name = "other text"
		}
		out = append(out, name)
	}
	if len(out) == 0 {
		return "other text"
	}
	return strings.Join(out, " and ")
}

// unlisted is the gap left when the shared app-server of home lists no threads,
// if any.
func unlisted(home string, d harness.Daemon, err error) error {
	var ns *notShared
	if !errors.As(err, &ns) {
		return &Gap{Home: home, Reasons: []Reason{AppServerUnreachable}, Err: err}
	}
	g := &Gap{Home: home, Reasons: []Reason{NoAppServer}}
	if d.StateDir == "" || d.Binary == "" {
		g.Reasons = append(g.Reasons, DaemonUnknown)
		return g
	}
	// The roster asks whether the entry is one this daemon's integrate
	// writes: its binary, state directory and hooks. The token hook's fit
	// to the installed Codex is integrate status's to report, so the
	// roster reads no Codex version.
	got, inspectErr := Judge(Entry{Command: d.Binary, StateDir: d.StateDir, CodexHome: home}, Either)
	switch {
	case inspectErr != nil:
		g.Reasons, g.Err = append(g.Reasons, ConfigUnreadable), inspectErr
	case got.State == "managed" && got.Current:
		return nil
	case got.State == "managed":
		g.Reasons, g.Differs = append(g.Reasons, EntryNotCurrent), got.Differs
	case got.State == "foreign":
		g.Reasons = append(g.Reasons, ForeignEntry)
	default:
		g.Reasons = append(g.Reasons, NoEntry)
	}
	return g
}
