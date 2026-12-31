package codex

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/permissions"
)

// The status side of the Codex integration: `cuejack integrate status`, the
// setup read and what setup leaves to the owner.

type status struct {
	CodexHome   string         `json:"codexHome"`
	Config      string         `json:"config"`
	Entry       Installed      `json:"entry"`
	Skill       string         `json:"skill"`
	AppServer   string         `json:"appServer"`
	Daemon      string         `json:"daemon"`
	Push        string         `json:"push,omitempty"`
	Threads     []thread       `json:"threads"`
	CuejackApps AppCheck       `json:"cuejackApps"`
	ShellEnv    shellEnvCheck  `json:"shellEnv"`
	TokenHook   tokenHookCheck `json:"tokenHook"`
	// reached is nil when the shared app-server answered.
	reached error
}

// thread keeps the last dispatcher observation separate from the live
// direct-control check. Both are presentation data, never delivery policy.
type thread struct {
	harness.Registration
	DispatcherStatus string `json:"dispatcherStatus,omitempty"`
}

// Status is the Codex part of `cuejack integrate status`.
func (Plugin) Status(f *flag.FlagSet) func(ctx context.Context, env integration.Env, command string) (integration.Report, error) {
	homeFlag := f.String("codex-home", "", "the Codex home to check (default $CODEX_HOME, else ~/.codex)")
	return func(ctx context.Context, env integration.Env, command string) (integration.Report, error) {
		st, err := readStatus(ctx, env, *homeFlag, command)
		if err != nil {
			return integration.Report{}, err
		}
		return integration.Report{Value: st, Rows: statusRows(st)}, nil
	}
}

func readStatus(ctx context.Context, env integration.Env, homeFlag, command string) (status, error) {
	home, err := homeFrom(homeFlag)
	if err != nil {
		return status{}, err
	}
	reachCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := files(reachCtx, env, home, command)
	if err != nil {
		return status{}, err
	}
	if err := daemonView(ctx, env, home, &st); err != nil {
		line, answered := env.DaemonLine(err)
		if answered {
			return st, err
		}
		st.Daemon = line
	}
	// Each thread shows the latest observation, never a stored status that
	// may predate it: with the shared app-server up, the thread is checked as
	// a delivery would (hosted, not waiting on its user); without it, that
	// row is the reason. A thread closed long ago reads not loaded.
	for i, r := range st.Threads {
		st.Threads[i].DispatcherStatus = r.Status
		if len(r.Address) == 0 {
			st.Threads[i].Status = "unverified: no delivery address registered"
			continue
		}
		st.Threads[i].Status = "unavailable (see the app-server row)"
		if st.reached == nil {
			st.Threads[i].Status = threadReady(reachCtx, r.Registration)
		}
	}
	return st, nil
}

// files reads what integrate status shows of a Codex home without the
// daemon: the entry (current with or without pre-approval), the skill and
// whether the shared app-server answers. The setup read uses it too.
func files(ctx context.Context, env integration.Env, home, command string) (status, error) {
	st := status{CodexHome: home, Config: ConfigPath(home), Threads: []thread{}, TokenHook: tokenHook(ctx, env)}
	entry, err := entryFor(env, home, command, nil)
	if err != nil {
		return status{}, err
	}
	hook := No
	if st.TokenHook.Supported {
		hook = Yes
	}
	// The exact token hook form the installed Codex wants: status reports
	// its fit, the roster does not judge it.
	if st.Entry, err = Judge(entry, hook); err != nil {
		st.Entry.State = "unreadable: " + err.Error()
	}
	if st.Skill, err = InspectSkill(home); err != nil {
		st.Skill = "unreadable: " + err.Error()
	}
	st.CuejackApps = InspectApps(home)
	st.ShellEnv = shellEnv(home, env.ForeignCredentials, false)
	st.AppServer = "reachable at " + SocketPath(home)
	if st.reached = Reach(ctx, home); st.reached != nil {
		st.AppServer = st.reached.Error()
	}
	return st, nil
}

// threadReady asks the shared app-server about a registered thread as the
// dispatcher would before a delivery; "" means it would deliver now.
func threadReady(ctx context.Context, r harness.Registration) string {
	// The daemon names the native session that serves the role (Native).
	sess, err := (Plugin{}).Open(ctx, harness.Target{Originator: r.Originator, Native: r.Native, Address: r.Address})
	if err == nil {
		defer sess.Close()
		_, err = sess.Ready(ctx)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

const hooksTrustLine = "cuejack integrate codex asks Codex to record its trust in the Cuejack hooks; /hooks in the Codex CLI shows each hook."

// hooksLine is integrate status's hooks line.
func hooksLine(e Installed) string {
	if len(e.Hooks) < len(HookEvents) || !slices.Equal(e.Hooks[:len(HookEvents)], HookEvents) {
		return "not installed; run cuejack integrate codex"
	}
	return "installed (" + strings.Join(e.Hooks, ", ") + "). " + hooksTrustLine
}

// threadHook is a registered thread's hook line.
func threadHook(r harness.Registration) string {
	if r.HookAt == "" {
		return "unverified: no content-hook call recorded for this thread. " + hooksTrustLine
	}
	return "last called at " + r.HookAt + "; notice handoff and model consumption are not confirmed by this timestamp"
}

// facts are integrate status's lines for the files: entry, pre-approval,
// hooks, skill, app-server.
func facts(st status) []integration.Fact {
	state := st.Entry.State
	switch {
	case state == "managed" && st.Entry.Current:
		state = "installed (current)"
	case state == "managed":
		state = "installed, but not current: " + differsLine(st.Entry) + "; run cuejack integrate codex to update it"
	case state == "absent":
		state = "not installed; run cuejack integrate codex"
	case state == "foreign":
		state = "a cuejack server that integrate did not write"
	}
	out := []integration.Fact{{Label: "codex home", Value: st.CodexHome}, {Label: "entry", Value: state + " (" + st.Config + ")"}}
	if st.Entry.State == "managed" {
		out = append(out, integration.PreapprovalFact("Codex", st.Entry.Preapproved),
			integration.Fact{Label: "hooks", Value: hooksLine(st.Entry)})
		if len(st.Entry.Custom) > 0 {
			out = append(out, integration.Fact{Label: "your own tables", Value: strings.Join(st.Entry.Custom, "; ")})
		}
	}
	out = append(out, integration.Fact{Label: "token data", Value: tokenStatus(st.TokenHook, st.Entry)})
	return append(out, integration.Fact{Label: "skill", Value: integration.SkillStatus(st.Skill, "cuejack integrate codex") + " (" + SkillDir(st.CodexHome) + ")"},
		integration.Fact{Label: "Cuejack app", Value: st.CuejackApps.Detail},
		integration.Fact{Label: "shell env", Value: strings.TrimPrefix(st.ShellEnv.Detail, "shell environment: ")},
		integration.Fact{Label: "app-server", Value: st.AppServer})
}

// differsLine names what differs between the installed Codex entry and
// this binary's, from the entry's typed parts.
func differsLine(e Installed) string {
	var parts []string
	for _, d := range e.Differs {
		var p string
		switch d.Part {
		case "binary":
			p = "it runs " + d.Have + ", not " + d.Want
		case "stateDir":
			p = "its state directory is " + d.Have + ", not " + d.Want
		case "codexHome":
			p = "its Codex home is " + d.Have + ", not " + d.Want
		case "args":
			p = "its server arguments have another form"
		case "envVars":
			p = "its forwarded variables differ"
		case "hooks":
			p = "its hook definitions differ" + changeNames(d.Added, d.Removed)
		default:
			p = "its text differs"
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return "its text differs"
	}
	return strings.Join(parts, "; ")
}

// changeNames says in parentheses what this build adds and drops; "" for
// neither.
func changeNames(added, removed []string) string {
	var s []string
	if len(added) > 0 {
		s = append(s, "adds "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		s = append(s, "drops "+strings.Join(removed, ", "))
	}
	if len(s) == 0 {
		return ""
	}
	return " (" + strings.Join(s, "; ") + ")"
}

// statusRows are integrate status's table rows for Codex.
func statusRows(st status) []integration.Fact {
	rows := facts(st)
	row := func(label, value string) { rows = append(rows, integration.Fact{Label: label, Value: value}) }
	row("daemon", st.Daemon)
	if st.Push != "" {
		row("push delivery", st.Push)
	}
	for _, r := range st.Threads {
		status := r.Status
		if status == "" {
			status = "available; delivery not confirmed"
		}
		row("thread "+r.Originator+" direct control", status)
		row("  content hook", threadHook(r.Registration))
		dispatcher := "unverified: no dispatcher status recorded"
		if r.DispatcherStatus != "" {
			dispatcher = "last recorded status: " + r.DispatcherStatus + "; queue acceptance does not confirm delivery"
		}
		row("  dispatcher", dispatcher)
		for _, d := range r.Digests {
			row("  digest "+d.ID, fmt.Sprintf("%d notice(s), %s: %s", d.Notices, d.Phase, d.Detail))
		}
	}
	return rows
}

// daemonView fills in the daemon's side: whether push delivery is on, and
// the Codex threads of this home with their delivery status.
func daemonView(ctx context.Context, env integration.Env, home string, st *status) error {
	owner := env.Owner()
	defer owner.Close()
	push, err := owner.Push(ctx, Name)
	if err != nil {
		return err
	}
	st.Daemon = "running (" + env.StateDir + ")"
	st.Push = integration.PushLine(Name, push)
	threads, err := threadsOf(ctx, owner, home)
	for _, r := range threads {
		st.Threads = append(st.Threads, thread{Registration: r})
	}
	return err
}

// threadsOf are the registered Codex threads of this Codex home, and the
// threads that never registered one.
func threadsOf(ctx context.Context, owner integration.Daemon, home string) ([]harness.Registration, error) {
	threads := []harness.Registration{}
	for cursor := ""; ; {
		page, next, err := owner.Originators(ctx, Name, cursor)
		if err != nil {
			return nil, err
		}
		for _, r := range page {
			var a Address
			if (json.Unmarshal(r.Address, &a) == nil && a.CodexHome == home) || len(r.Address) == 0 {
				threads = append(threads, r)
			}
		}
		if cursor = next; cursor == "" {
			return threads, nil
		}
	}
}

// tokenStatus is integrate status's token data line.
func tokenStatus(t tokenHookCheck, e Installed) string {
	switch {
	case !t.Supported:
		return t.Detail + secondHandlers(e.OtherTokenHandlers)
	case e.State != "managed":
		return "not installed; run cuejack integrate codex" + secondHandlers(e.OtherTokenHandlers)
	case !slices.Contains(e.Hooks, TokenHookEvent):
		return "no token data: the " + TokenHookEvent + " hook is not installed; run cuejack integrate codex" + secondHandlers(e.OtherTokenHandlers)
	}
	return "the " + TokenHookEvent + " hook is installed; it gives token data only when Codex runs it. " +
		tokenObserved + secondHandlers(e.OtherTokenHandlers)
}

// SetupRead reads the integration as `integrate status` does, in the
// daemon's environment (its CODEX_HOME) and for its binary.
func (Plugin) SetupRead(ctx context.Context, env integration.Env) integration.SetupIntegration {
	command, _ := integration.Self()
	in := integration.SetupIntegration{Harness: Name, Name: "Codex", Command: command}
	home, err := homeFrom("")
	if err == nil {
		var st status
		if st, err = files(ctx, env, home, command); err == nil {
			in.Home, in.State, in.Skill, in.Facts = home, setupState(st.Entry.State, st.Entry.Current && st.Skill != skill.Outdated), st.Skill, facts(st)
			in.Target = ConfigPath(home)
			in.PreapprovalOff = st.Entry.State == "managed" && !st.Entry.Preapproved
		}
	}
	if err != nil {
		in.State, in.Facts = "unreadable", []integration.Fact{{Label: "codex", Value: err.Error()}}
	}
	return in
}

// SetupUses is the Codex home the setup read touches.
func (Plugin) SetupUses() []permissions.Use {
	if home, err := homeFrom(""); err == nil {
		return []permissions.Use{{Path: home, Why: "Codex home"}}
	}
	return nil
}

// setupState names the entry's state for setup.
func setupState(state string, current bool) string {
	switch {
	case state == "managed" && current:
		return "current"
	case state == "managed":
		return "outdated"
	case state == "absent", state == "foreign":
		return state
	}
	return "unreadable"
}

// hookRan reports whether a Cuejack hook has called for a thread whose address names
// home: Codex ran them once. A read that fails is no proof.
func hookRan(ctx context.Context, env integration.Env, home string) bool {
	owner := env.Owner()
	defer owner.Close()
	threads, err := threadsOf(ctx, owner, home)
	return err == nil && slices.ContainsFunc(threads, func(r harness.Registration) bool {
		var a Address
		return r.HookAt != "" && json.Unmarshal(r.Address, &a) == nil && a.CodexHome == home
	})
}
