package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Binder binds each call to the calling thread, `_meta.threadId`. It never
// uses `_meta.sessionId`, which names the root thread for a subagent's calls. On a thread's first call it registers
// the thread's delivery address, the CODEX_HOME this server's configuration
// pinned, so the daemon can push notice digests into the thread. Without a
// known CODEX_HOME nothing is registered and nothing is guessed: the thread
// reads its notices with the notices tool.
type Binder struct {
	// Home is the CODEX_HOME whose config.toml started this server; empty
	// when it is unknown.
	Home string
	// Register reports an originator's delivery address; nil registers
	// nothing.
	Register func(ctx context.Context, originator string, address json.RawMessage) error
	// Log receives registration failures (the MCP server's stderr).
	Log io.Writer
	// Probe reports why notices cannot be pushed into a thread of Home now
	// (Probe); nil checks nothing.
	Probe func(ctx context.Context, thread string) error
	// Join puts the thread on the agent roster at its first call, with the
	// address when Home is known; nil joins nothing.
	Join       func(ctx context.Context, originator string, address json.RawMessage) error
	registered sync.Map
	joined     sync.Map
	// threads maps each originator this binder bound to its thread id.
	threads sync.Map
	// load is the connection's load; nil for none.
	load *loadState
}

// TakesHome is true: the binder serves the threads of one Codex home.
func (Plugin) TakesHome() bool { return true }

// Binder builds the binder of a `cuejack mcp --client codex` server: Home is
// --codex-home, else $CODEX_HOME, never assumed.
func (Plugin) Binder(o harness.BindOptions) (harness.Binder, error) {
	home := o.Home
	if home == "" && o.Getenv != nil {
		home = o.Getenv("CODEX_HOME")
	}
	if home != "" && (!filepath.IsAbs(home) || filepath.Clean(home) != home) {
		return nil, fmt.Errorf("the Codex home must be a clean absolute path, not %q", home)
	}
	b := &Binder{Home: home, Log: o.Log, Register: o.Register, Join: o.Join}
	if o.Load != nil {
		b.load = &loadState{link: o.Load, home: home}
	}
	if home != "" {
		b.Probe = func(ctx context.Context, thread string) error { return Probe(ctx, home, thread) }
	}
	return b, nil
}

// probeTimeout bounds the push check a tool result carries.
const probeTimeout = 3 * time.Second

func (c *Binder) PushDelivery(ctx context.Context, originator string) string {
	if c.Home == "" {
		return "Direct control is unverified: this Cuejack MCP server does not know its CODEX_HOME. " +
			"Content-hook and queued-wake status are unverified. Give your user this command: cuejack integrate codex. Meanwhile read notices with the notices tool."
	}
	if c.Probe == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	// The thread is the one this binder bound the caller from, at its own
	// identity entry (Bind); a stored originator is never parsed for it.
	thread, ok := c.threads.Load(originator)
	if !ok {
		return ""
	}
	if err := c.Probe(ctx, thread.(string)); err != nil {
		return "Direct control is unavailable: " + err.Error() + " Content-hook and queued-wake status are unverified by this probe. Read notices with the notices tool."
	}
	return ""
}

// Identify names the calling thread as Bind does, with none of its side
// effects: a turn hook's call neither joins the roster nor registers an
// address, so a session that only runs hooks leaves no record.
func (c *Binder) Identify(call harness.Call) (string, json.RawMessage, error) {
	id, _, err := c.identify(call)
	return id, call.Arguments, err
}

// identify gives the calling thread's session key and its thread id, from
// the call's own _meta.threadId.
func (c *Binder) identify(call harness.Call) (string, string, error) {
	var m struct {
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(call.Meta, &m)
	if m.ThreadID == "" {
		return "", "", &harness.BindError{
			Message: "this Cuejack MCP server is configured for Codex, but the call carries no _meta.threadId; configure it with --originator ID for other clients"}
	}
	return Name + ":" + m.ThreadID, m.ThreadID, nil
}

func (c *Binder) Bind(ctx context.Context, call harness.Call) (string, json.RawMessage, error) {
	id, thread, err := c.identify(call)
	if err != nil {
		return "", nil, err
	}
	c.threads.Store(id, thread)
	// The first call of a root thread binds the load, which puts the thread on
	// the roster; without a load it joins as before.
	var m struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(call.Meta, &m)
	if c.load.toolCall(ctx, thread, m.SessionID) == loadBindNone {
		// Only a call without a load, or a non-root call, uses the legacy
		// join and address. A refused root bind retries later.
		c.join(ctx, id)
		c.register(ctx, id)
	}
	return id, call.Arguments, nil
}

// register records the thread's push delivery address, the CODEX_HOME this
// server's configuration pinned, once, at a call without a load or a non-root
// call (Bind); a load's bind records it fenced by its registration. Without a
// known home nothing is registered.
func (c *Binder) register(ctx context.Context, id string) {
	if c.Home == "" || c.Register == nil {
		return
	}
	if _, done := c.registered.Load(id); done {
		return
	}
	address, _ := json.Marshal(Address{CodexHome: c.Home})
	// A failed registration leaves push delivery waiting with a visible
	// status; the call itself goes on, and the next call retries.
	if err := c.Register(ctx, id, address); err != nil {
		if c.Log != nil {
			fmt.Fprintf(c.Log, "cuejack mcp: registering the Codex thread for notice delivery: %v\n", err)
		}
		return
	}
	c.registered.Store(id, true)
}

// join puts the thread on the roster once; a failure is logged and retried
// on the next call, and the call itself goes on.
func (c *Binder) join(ctx context.Context, id string) {
	if c.Join == nil {
		return
	}
	if _, done := c.joined.Load(id); done {
		return
	}
	var address json.RawMessage
	if c.Home != "" {
		address, _ = json.Marshal(Address{CodexHome: c.Home})
	}
	if err := c.Join(ctx, id, address); err != nil {
		if c.Log != nil {
			fmt.Fprintf(c.Log, "cuejack mcp: putting the Codex thread on the agent roster: %v\n", err)
		}
		return
	}
	c.joined.Store(id, true)
}

// HomeFlag is --codex-home, else $CODEX_HOME, the flag the entry passes.
func (Plugin) HomeFlag() harness.HomeFlag {
	return harness.HomeFlag{Flag: "codex-home", Env: "CODEX_HOME", Noun: "Codex home",
		Usage: "with --client codex: the CODEX_HOME whose config started this server (default $CODEX_HOME; never assumed)"}
}

// SessionEnv is the variable that Codex gives its shell commands under every
// shell_environment_policy (codex-rs protocol/src/shell_environment.rs). As the
// binder, it names the calling thread; CODEX_SESSION_ID names the root thread.
func (Plugin) SessionEnv() string { return "CODEX_THREAD_ID" }
