package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/permissions"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func run(dir string, args ...string) (string, string, error) {
	var out, stderr bytes.Buffer
	err := Run(context.Background(), append([]string{"--state-dir", dir}, args...), &out, &stderr, "test-version")
	return out.String(), stderr.String(), err
}

func TestHelpAndInvalidArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"help"}, {"version"}, {"--version"}, {"-v"}} {
		var out, stderr bytes.Buffer
		if err := Run(context.Background(), args, &out, &stderr, "test-version"); err != nil || out.Len() == 0 {
			t.Fatalf("%v: %v", args, err)
		}
		if len(args) > 0 && args[0] != "help" && out.String() != "test-version\n" {
			t.Fatalf("%v printed %q", args, out.String())
		}
	}
	var step bytes.Buffer
	if err := Run(context.Background(), []string{"version", "--ledger-step"}, &step, io.Discard, "test-version"); err != nil ||
		step.String() != strconv.Itoa(task.LedgerStep())+"\n" || task.LedgerStep() < 90 {
		t.Fatalf("version --ledger-step printed %q, %v", step.String(), err)
	}
	if _, stderr, err := run(t.TempDir(), "task"); err == nil || !strings.Contains(stderr, "delegate") {
		t.Fatalf("a noun alone: %v %q", err, stderr)
	}
	// Every case fails before contacting a daemon.
	for _, args := range [][]string{
		// The flat commands are gone.
		{"delegate"}, {"tasks"}, {"notices"}, {"serve"}, {"health"}, {"resolve"},
		{"task", "unknown"}, {"daemon", "serve", "unexpected"}, {"service", "install", "unexpected"}, {"service", "status", "--owner"},
		{"admin", "settings", "--notifications", "all"}, {"admin", "settings", "--nested-delegation", "maybe"}, {"admin", "settings", "--enable", "p", "--disable", "p"},
		{"admin", "settings", "--nested-delegation", "maybe"}, {"admin", "settings", "--enable-push", "p", "--disable-push", "p"},
		{"admin", "settings", "--hosted-leave-out", "claude=browser"}, {"admin", "settings", "--hosted-keep", "mcp:x"},
		{"task", "delegate", "--originator", "o"}, {"task", "delegate", "--profile", "p", "--brief", "b"},
		{"task", "delegate", "--originator", "o", "--brief", "b", "--brief-file", "/dev/null"},
		{"task", "delegate", "--owner", "--brief", "b"},
		{"task", "delegate", "--originator", "o", "--brief", "b", "--finalizer", "x"},
		{"task", "delegate", "--originator", "o", "--brief", "b", "--members", "not json"},
		{"task", "delegate", "--originator", "o", "--brief", "b", "--members", "", "--profile", "p", "--cwd", "/tmp", "--no-worktree"},
		{"task", "delegate", "--originator", "o", "--brief", "b", "--members", `[{"name":"a","profile":"p"}]`, "--cwd", "/tmp", "--finalizer", ""},
		{"workspace", "create"}, {"workspace", "show"}, {"workspace", "close"}, {"workspace", "list", "extra"},
		{"task", "message", "--originator", "o", "--task", "t"},
		{"task", "list", "--originator", "o", "--reason", "approval"},
		{"task", "show", "--originator", "o"}, {"task", "show", "--originator", "o", "--id", "t"},
		// The id once: as the argument or with its flag.
		{"task", "show", "t1", "--task", "t1"}, {"task", "show", "t1", "t2"}, {"task", "watch", "t1", "extra"},
		{"session", "close", "c1", "--context", "c1"}, {"approval", "show", "a1", "a2"}, {"agent", "show", "x", "--agent", "x"},
		{"task", "message", "--originator", "o", "t1", "--text", "x"},
		{"inbox", "list"}, {"inbox", "list", "--originator", "o", "--wait", "2m"}, {"inbox", "ack", "--originator", "o"},
		{"approval", "decide", "--originator", "o", "--approval", "a", "--reason", "r"},
		{"approval", "decide", "--originator", "o", "--approval", "a", "--reason", "r", "--option", "x", "--escalate"},
		{"session", "close", "--originator", "o"},
		// A session's reason is checked by the daemon: a connected agent needs none.
		{"agent", "forget"},
		{"agent", "forget", "x", "--reason", "gone", "--originator", "me"},
		{"agent", "forget", "x", "y", "--reason", "gone"},
		{"agent", "forget", "x", "--agent", "x", "--reason", "gone"},
		{"agent", "show"}, {"agent", "show", "--owner"}, {"agent", "list", "--owner", "x"},
		{"admin", "resolve", "--task", "t", "--reason", "r", "--confirm-stopped"}, {"admin", "events", "--after", "-1"},
		{"admin", "resolve", "--originator", "o", "--task", "t", "--generation", "0", "--reason", "r"},
		{"admin", "release-digest", "--digest", "d"}, {"admin", "release-digest", "--reason", "r"},
		{"admin", "release-digest", "--originator", "o", "--digest", "d", "--reason", "r"},
		{"mcp"}, {"mcp", "--executor", "--originator", "o"}, {"mcp", "--client", "pi"}, {"mcp", "--originator", "--executor"},
	} {
		_, _, err := run(t.TempDir(), args...)
		if err == nil || strings.Contains(err.Error(), "cannot reach") {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

// Explicit empty swarm flags are refused before any delegation: only an
// omitted flag takes its default.
func TestSwarmFlagsKeepPresence(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"task", "delegate", "--originator", "o", "--brief", "b", "--members", "", "--profile", "p", "--cwd", "/tmp", "--no-worktree"},
		{"task", "delegate", "--originator", "o", "--brief", "b", "--members", `[{"name":"a","profile":"p"}]`, "--cwd", "/tmp", "--finalizer", ""},
	} {
		_, _, err := run(t.TempDir(), args...)
		if err == nil || !strings.Contains(err.Error(), "is empty") {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestInboxDigestArguments(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"inbox", "digest"}, "--digest is required"},
		{[]string{"inbox", "digest", "d1", "d2"}, `unexpected argument "d2"`},
		{[]string{"inbox", "digest", "d1", "--originator", "o"}, "flag provided but not defined: -originator"},
		{[]string{"inbox", "digest", "d1", "--owner"}, "flag provided but not defined: -owner"},
		{[]string{"session", "view", "id"}, `unexpected argument "id"`},
		{[]string{"session", "view", "--originator", "o"}, "flag provided but not defined: -originator"},
		{[]string{"session", "handoff", "--to", "b"}, "--from is required"},
		{[]string{"session", "handoff", "a"}, "--to is required"},
		{[]string{"session", "handoff", "a", "--to", "b", "--originator", "o"}, "flag provided but not defined: -originator"},
	} {
		_, _, err := run(t.TempDir(), c.args...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%v: %v", c.args, err)
		}
	}
}

// daemon serve says which profiles it serves. A file without one is no fault: the
// providers have their own lines.
func TestServeReportsProfiles(t *testing.T) {
	t.Parallel()
	fresh := t.TempDir()
	if err := os.WriteFile(filepath.Join(fresh, "profiles.json"), []byte(`{"providers":{"codex":{"adapter":{"command":["/bin/sh"]},"path":"/bin/sh"}},"profiles":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var none bytes.Buffer
	if _, err := serveProfiles(harnesses, &none, fresh, ""); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(none.String()), "\n")
	if !slices.Contains(lines, "provider codex (configured): available") || len(lines) != 1+len(harnesses.HostedNames()) || strings.Contains(none.String(), "fail") {
		t.Fatalf("providers and no profile: %q", none.String())
	}
	var out bytes.Buffer
	reportProfiles(harnesses, &out, []host.Profile{
		{Name: "shell", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}},
		{Name: "gone", Provider: "claude", Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/nonexistent/claude-agent-acp"}}},
		{Name: "dir", Adapter: host.AdapterCommand{Command: []string{"/bin"}}},
		{Name: "review", Provider: "codex", Path: "/etc/hosts", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}},
		{Name: "impl", Provider: "claude", Path: "/nonexistent/claude", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}},
		{Name: "worker", Provider: "claude", Config: map[string]any{"advisor": false}, Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}},
		{Name: "advised", Provider: "claude", Config: map[string]any{"advisor": true}, Path: "/bin/sh", Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}},
	})
	// The default file is <state>/profiles.json; only it may be missing.
	state := t.TempDir()
	var missing bytes.Buffer
	if ps, err := serveProfiles(harnesses, &missing, state, ""); err != nil || len(ps.Config().Profiles) != 0 ||
		!strings.Contains(missing.String(), "no profiles file at "+filepath.Join(state, "profiles.json")) {
		t.Fatalf("missing default: %v %v %q", ps, err, missing.String())
	}
	if _, err := serveProfiles(harnesses, io.Discard, state, filepath.Join(state, "elsewhere.json")); err == nil {
		t.Fatal("a missing --profiles file was accepted")
	}
	if err := os.WriteFile(filepath.Join(state, "profiles.json"), []byte(`{"profiles":[{"name":"sh","purpose":"p","adapter":{"command":["/bin/sh"]}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var found bytes.Buffer
	if ps, err := serveProfiles(harnesses, &found, state, ""); err != nil || len(ps.Config().Profiles) != 1 || !strings.Contains(found.String(), "profile sh (generic ACP): available") {
		t.Fatalf("default file: %v %v %q", ps, err, found.String())
	}
	want := "profile shell (generic ACP): available\n" +
		"profile gone (claude): unavailable: adapter command /nonexistent/claude-agent-acp is not an executable file\n" +
		"profile dir (generic ACP): unavailable: adapter command /bin is not an executable file\n" +
		"profile review (codex): unavailable: path /etc/hosts is not an executable file\n" +
		"profile impl (claude): unavailable: path /nonexistent/claude is not an executable file\n" +
		"profile worker (claude, without advisor): available\n" +
		"profile advised (claude): available\n"
	if out.String() != want {
		t.Fatalf("report = %q", out.String())
	}
}

// When a delegate or message may have been recorded but its reply is lost,
// the CLI says how to repeat it without a second one: with the caller's key,
// or identically within the service's keyless window.
func TestRecoveryAdvice(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"task", "delegate", "--originator", "o", "--profile", "p", "--cwd", "/tmp", "--brief", "b"},
		{"task", "message", "--originator", "o", "--task", "task_x", "--text", "t"},
	} {
		_, stderr, err := run(t.TempDir(), args...)
		if err == nil || !strings.Contains(stderr, "re-run the same command within 10 minutes") {
			t.Fatalf("%v: %v\n%s", args[1], err, stderr)
		}
		_, stderr, err = run(t.TempDir(), append(args, "--key", "mine")...)
		if err == nil || !strings.Contains(stderr, "re-run the same command with --key mine") {
			t.Fatalf("%v --key: %v\n%s", args[1], err, stderr)
		}
	}
}

// The noun-verb commands reach the daemon on the socket their role selects,
// print human text by default and JSON with --json.
func TestNounVerbCommands(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	profile := host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
		Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	ready := testenv.NewReady()
	go func() {
		done <- local.ServeWithOptions(ctx, dir, ready, local.Options{Config: host.ProfilesConfig(plugins, []host.Profile{profile}), Harnesses: plugins})
	}()
	defer func() { stop(); <-done }()
	ready.Wait(t, done)
	if out, _, err := run(dir, "daemon", "status"); err != nil || !strings.Contains(out, "daemon is running") {
		t.Fatal(out, err)
	}
	must := func(args ...string) string {
		t.Helper()
		out, stderr, err := run(dir, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, stderr)
		}
		return out
	}
	work := filepath.Join(dir, "work")
	os.Mkdir(work, 0o700)
	// A repository, so delegations resolve their default worktree.
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		if out, err := exec.Command("git", append([]string{"-C", work, "-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	var tk service.Task
	if err := json.Unmarshal([]byte(must("task", "delegate", "--originator", "me", "--profile", "fake", "--cwd", work, "--brief", "look around", "--json")), &tk); err != nil || tk.ID == "" {
		t.Fatalf("delegate --json: %+v %v", tk, err)
	}
	must("task", "delegate", "--originator", "you", "--profile", "fake", "--cwd", work, "--brief", "someone else's")
	// A refusal names the field, its value, the context's and the next step.
	if _, stderr, err := run(dir, "task", "delegate", "--originator", "me", "--context", tk.ContextID, "--base", "merge/ip", "--brief", "more"); err == nil ||
		err.Error() != "invalid_argument: base merge/ip does not match this context's base main. A context keeps its base. "+
			"To work from another base, have the executor rebase, or delegate a new context." {
		t.Fatalf("a base the context does not have: %v\n%s", err, stderr)
	}
	// Repeating a keyless delegate (a lost reply) returns the original task.
	if out := must("task", "delegate", "--originator", "me", "--profile", "fake", "--cwd", work, "--brief", "look around"); !strings.Contains(out, tk.ID) ||
		!strings.Contains(out, "not a new one") {
		t.Fatal(out)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"task", "list", "--originator", "me"}, "look around"},
		{[]string{"task", "show", "--originator", "me", "--task", tk.ID}, "state       submitted"},
		{[]string{"task", "message", "--originator", "me", "--task", tk.ID, "--text", "and report"}, "task " + tk.ID},
		{[]string{"inbox", "list", "--originator", "me"}, "no pending notices"},
		{[]string{"approval", "list", "--originator", "me"}, "no approvals"},
		{[]string{"provider", "list"}, "fake"},
		{[]string{"provider", "list"}, "provider claude: unavailable: not configured. profiles.json has no providers.claude entry"},
		{[]string{"provider", "list"}, "unknown (never read)"},
		{[]string{"provider", "list"}, "MODE"},
		{[]string{"provider", "usage"}, "claude    default  -       no reading yet"},
		{[]string{"provider", "usage"}, "limits seen by Cuejack"},
		{[]string{"usage"}, "coverage: every turn of a task is counted since"},
		{[]string{"usage", "--since", "2026-11-01", "--by", "provider", "--json"}, `"state": "answered"`},
		{[]string{"usage", "--machine", "this", "--by", "machine", "--json"}, `"machine": "mch_`},
		{[]string{"task", "show", tk.ID, "--originator", "me"}, "pending: the session applies and checks them before the first turn"},
		{[]string{"session", "adjust", "--originator", "me", "--context", tk.ContextID, "--model", "small"}, "model=small (revision 1) pending: applied and verified before the next turn"},
		{[]string{"admin", "settings", "--disable", "fake"}, "profile fake              disabled"},
		{[]string{"admin", "settings", "--nested-delegation", "true", "--disable-push", "codex"}, "push codex                disabled"},
		{[]string{"admin", "settings"}, "nested delegation         true"},
		{[]string{"admin", "settings"}, "keep sessions             false"},
		{[]string{"task", "show", tk.ID, "--originator", "me"}, "harness     deleted when the context closes"},
		{[]string{"admin", "settings", "--keep-executor-sessions", "true"}, "keep sessions             true"},
		{[]string{"admin", "settings", "--keep-executor-sessions", "false"}, "keep sessions             false"},
		{[]string{"admin", "settings"}, "executor sleep            after 10 minutes idle"},
		{[]string{"admin", "settings", "--executor-sleep-after", "0"}, "executor sleep            off"},
		{[]string{"admin", "settings", "--executor-sleep-after", "5"}, "executor sleep            after 5 minutes idle"},
		{[]string{"admin", "settings"}, "keep awake                on power"},
		{[]string{"admin", "settings"}, "keep activity             7 days after the work closed, at most 100 MB of lines (oldest closed work first)"},
		{[]string{"admin", "settings", "--activity-retention-days", "0"}, "keep activity             forever, at most 100 MB of lines (oldest closed work first)"},
		{[]string{"admin", "settings", "--activity-retention-days", "30"}, "keep activity             30 days after the work closed, at most 100 MB"},
		{[]string{"admin", "compact"}, "ledger compacted: "},
		{[]string{"admin", "settings", "--price-refresh", "false"}, "price refresh             false (read when the daemon starts)"},
		{[]string{"admin", "settings", "--price-refresh", "true"}, "price refresh             true (read when the daemon starts)"},
		{[]string{"admin", "settings", "--keep-awake", "off"}, "keep awake                off"},
		{[]string{"admin", "settings", "--keep-awake", "on-power"}, "keep awake                on power"},
		{[]string{"admin", "settings", "--help"}, "The display still sleeps, and a closed lid without an external display still sleeps"},
		{[]string{"admin", "settings"}, "remote MCP                off"},
		{[]string{"admin", "settings", "--remote-mcp-port", "7420"}, "remote MCP                port 7420 (read when the daemon starts)"},
		{[]string{"admin", "settings", "--remote-mcp-port", "0"}, "remote MCP                off"},
		{[]string{"admin", "settings"}, "open to agents            off"},
		{[]string{"admin", "settings", "--open-to-agents", "on"}, "open to agents            http://127.0.0.1:1/o/"},
		{[]string{"admin", "settings", "--open-to-agents", "off"}, "open to agents            off"},
		{[]string{"remote", "list"}, "no grants"},
		{[]string{"remote", "grant", "--name", "dot"}, "The token is shown only now"},
		{[]string{"remote", "list"}, "dot   active  all my Macs, risky steps: its agents decide"},
		{[]string{"remote", "connections"}, "no connection requests wait"},
		{[]string{"admin", "settings"}, "owner web                 off"},
		{[]string{"device", "enroll", "--name", "phone"}, "The code works once."},
		{[]string{"admin", "settings", "--owner-web-port", "7421", "--owner-web-host", "mac.tail.ts.net"}, "owner web hosts           mac.tail.ts.net"},
		{[]string{"device", "enroll", "--name", "phone"}, "pairing cjp2."},
		{[]string{"admin", "settings", "--owner-web-port", "0", "--owner-web-host", ""}, "owner web                 off"},
		{[]string{"device", "list"}, "no devices"},
		{[]string{"device", "relay-keys"}, "no relay keys wait"},
		{[]string{"admin", "settings"}, "relay                     ws://127.0.0.1:1 (default)"},
		{[]string{"admin", "settings", "--relay-url", "wss://relay.example.dev"}, "relay                     wss://relay.example.dev"},
		{[]string{"admin", "settings", "--open-to-agents", "on"}, "open to agents            https://relay.example.dev/o/"},
		{[]string{"admin", "settings", "--open-to-agents", "off"}, "open to agents            off"},
		{[]string{"admin", "settings", "--relay-url", "default"}, "relay                     ws://127.0.0.1:1 (default)"},
		{[]string{"feedback", "list"}, "no tool feedback"},
		{[]string{"feedback", "list", "--since", "2026-10-14", "--json"}, `"reports": []`},
		{[]string{"admin", "settings"}, "default mode claude       bypassPermissions (Cuejack default) [HIGH-PERMISSION]"},
		{[]string{"admin", "settings", "--default-mode", "codex=agent"}, "default mode codex        agent (owner setting)"},
		{[]string{"admin", "settings", "--default-mode", "codex="}, "default mode codex        agent-full-access (Cuejack default) [HIGH-PERMISSION]"},
		{[]string{"admin", "settings", "--hosted-leave-out", "claude=mcp:playwright", "--hosted-leave-out", "claude=plugin:discord@m"}, "leave out claude          plugin discord@m, MCP server playwright"},
		{[]string{"admin", "settings", "--hosted-keep", "claude=plugin:discord@m"}, "leave out claude          MCP server playwright"},
		{[]string{"admin", "events", "--task", tk.ID}, "SEQ"},
		{[]string{"agent", "list", "--owner", "--cwd", work}, "executor (fake)"},
		{[]string{"agent", "list", "--originator", "me", "--scope", "all"}, "executor (fake)"},
		{[]string{"status"}, "queued  look around"},
		{[]string{"status", "--json"}, `"state": "submitted"`},
		{[]string{"workspace", "create", "登录 修复", "--cwd", work, "--branch", "fix/login"}, "branch fix/login from main"},
		{[]string{"workspace", "list"}, "登录 修复 (ws-"},
		{[]string{"workspace", "show", "登录 修复"}, "worktree  pending"},
		{[]string{"workspace", "list", "--originator", "me"}, "登录 修复"},
		{[]string{"workspace", "close", "登录 修复"}, "closed"},
		{[]string{"workspace", "list", "--all"}, "closed"},
		{[]string{"workspace", "create", "notes", "--cwd", t.TempDir()}, "not a worktree: cwd is not inside a git repository"},
		{[]string{"task", "cancel", "--originator", "me", tk.ID, "--reason", "enough"}, "canceled"},
		{[]string{"session", "close", tk.ContextID, "--originator", "me"}, "harness session kept: no harness session was created"},
	} {
		if out := must(c.args...); !strings.Contains(out, c.want) {
			t.Fatalf("%v: want %q in\n%s", c.args, c.want, out)
		}
	}
	if out, stderr, err := run(dir, "admin", "settings", "--hosted-keep", "claude=mcp:playwright"); err != nil || strings.Contains(out, "leave out claude") ||
		!strings.Contains(stderr, "applies at each executor session's next adapter start (a new session or a wake)") {
		t.Fatalf("keep the last entry: %v\n%s\n%s", err, out, stderr)
	}
	if _, stderr, err := run(dir, "admin", "settings", "--hosted-keep", "claude=mcp:playwright"); err == nil || !strings.Contains(err.Error()+stderr, "the leave-out list does not have it") {
		t.Fatalf("keep an absent entry: %v %s", err, stderr)
	}
	if _, stderr, err := run(dir, "admin", "settings", "--hosted-leave-out", "fake=mcp:x"); err == nil || !strings.Contains(err.Error()+stderr, "cannot leave out plugins or MCP servers") {
		t.Fatalf("a provider without the capability: %v %s", err, stderr)
	}
	if _, _, err := run(dir, "inbox", "digest", "dgt_00000000000000000000000000000000", "--json"); err == nil || !strings.Contains(err.Error(), "not_found: no digest has this id") {
		t.Fatalf("an unknown digest: %v", err)
	}
	if out := must("device", "enroll"); !strings.Contains(out, "pairing cjp2.") || strings.Contains(out, "\u2580") || strings.Contains(out, "\x1b[") {
		t.Fatalf("enroll without a name, not on a terminal:\n%s", out)
	}
	if out := must("device", "enroll", "--no-qr"); !strings.Contains(out, "pairing cjp2.") {
		t.Fatalf("enroll --no-qr:\n%s", out)
	}
	if _, _, err := run(dir, "admin", "settings", "--owner-web-machines", "studio=https://studio.tail.ts.net"); err == nil {
		t.Fatal("removed switcher flag accepted")
	}
	// A grant is revoked by its id; its token never shows again.
	var g service.IssuedGrant
	if err := json.Unmarshal([]byte(must("remote", "grant", "--name", "probe", "--json")), &g); err != nil || g.Token == "" {
		t.Fatalf("remote grant --json: %+v %v", g, err)
	}
	// Its scope changes by flag; the rest stays.
	if out := must("remote", "scope", g.ID, "--all-macs", "off", "--risky", "ask"); !strings.Contains(out, "this computer only, risky steps: ask me") {
		t.Fatal(out)
	}
	if out := must("remote", "scope", g.ID, "--all-macs", "on"); !strings.Contains(out, "all my Macs, risky steps: ask me") {
		t.Fatal(out)
	}
	if out := must("remote", "scope", g.ID, "--risky", "never"); !strings.Contains(out, "all my Macs, risky steps: never ask") {
		t.Fatal(out)
	}
	for _, bad := range [][]string{{"remote", "scope", g.ID}, {"remote", "scope", g.ID, "--all-macs", "yes"}, {"remote", "scope", g.ID, "--risky", "maybe"},
		{"remote", "approve", "ZZZ-ZZZ"}, {"remote", "deny", "ZZZ-ZZZ"}} {
		if _, _, err := run(dir, bad...); err == nil {
			t.Fatalf("%v: no error", bad)
		}
	}
	if out := must("remote", "revoke", g.ID); !strings.Contains(out, "revoked at") {
		t.Fatal(out)
	}
	if out := must("remote", "list", "--json"); strings.Contains(out, g.Token) || !strings.Contains(out, `"revokedAt"`) {
		t.Fatal(out)
	}
	// An agent reads an executor by handle: its open tasks it does not hold
	// are counts; the closed context's executor is gone.
	var roster service.AgentList
	if err := json.Unmarshal([]byte(must("agent", "list", "--owner", "--scope", "machine", "--gone", "--json")), &roster); err != nil || len(roster.Agents) != 2 {
		t.Fatalf("agent list --json: %+v %v", roster, err)
	}
	for _, a := range roster.Agents {
		if a.NativeKey == tk.ContextID {
			if out := must("agent", "show", a.Handle, "--originator", "me"); !strings.Contains(out, "gone: Its context is closed.") ||
				!strings.Contains(out, "activity (journal)") {
				t.Fatal(out)
			}
		}
	}
	var sv service.SessionView
	if err := json.Unmarshal([]byte(must("session", "view", "--session", "nobody", "--session", "other", "--json")), &sv); err != nil || len(sv.Sessions) != 2 ||
		!sv.Sessions[0].Unknown || sv.Sessions[0].SessionID != "nobody" || sv.Sessions[1].SessionID != "other" {
		t.Fatalf("session view --json: %+v %v", sv, err)
	}
	if out := must("session", "view", "--session", "nobody"); !strings.Contains(out, "unknown") {
		t.Fatal(out)
	}
	// A handoff reaches the owner socket's route; an unknown session is
	// refused there.
	if _, _, err := run(dir, "session", "handoff", "nobody", "--to", "other"); err == nil || !strings.Contains(err.Error(), "No registered session") {
		t.Fatalf("session handoff: %v", err)
	}
	// A watch of the ended task, or of the closed context, exits by itself
	// after printing it, plain or full.
	for _, args := range [][]string{
		{"task", "watch", "--originator", "me", "--task", tk.ID}, {"task", "watch", "--originator", "me", "--task", tk.ID, "--full"},
		{"session", "watch", "--owner", "--context", tk.ContextID}, {"session", "watch", "--originator", "me", "--context", tk.ContextID, "--full", "--no-color"},
		{"task", "watch", "--task", tk.ID}, {"task", "watch", tk.ID}, {"session", "watch", tk.ContextID},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var out, stderr bytes.Buffer
		err := Run(ctx, append([]string{"--state-dir", dir}, args...), &out, &stderr, "test-version")
		expired := ctx.Err()
		cancel()
		if err != nil || expired != nil || !strings.Contains(out.String(), "canceled") ||
			(args[0] == "session" && !strings.Contains(out.String(), "-- context closed")) {
			t.Fatalf("%v: %v %v\n%s%s", args, err, expired, out.String(), stderr.String())
		}
	}
	// --originator scopes to one originator; without it the CLI is the
	// owner, and --owner says so explicitly.
	if out := must("task", "list", "--originator", "me"); strings.Contains(out, "someone else's") {
		t.Fatal(out)
	}
	// The canceled task without a report leaves the default view.
	var open, all service.TaskPage
	if err := json.Unmarshal([]byte(must("task", "list", "--owner", "--json")), &open); err != nil || len(open.Tasks) != 1 || open.Tasks[0].Originator != "you" {
		t.Fatalf("owner list: %+v %v", open, err)
	}
	if err := json.Unmarshal([]byte(must("task", "list", "--owner", "--all", "--json")), &all); err != nil || len(all.Tasks) != 2 || all.NextCursor != "" {
		t.Fatalf("owner list --all: %+v %v", all, err)
	}
	for _, args := range [][]string{{"task", "list", "--all"}, {"task", "show", "--task", tk.ID}, {"approval", "list", "--all"}, {"agent", "list", "--cwd", work}} {
		if want, got := must(append(args, "--owner")...), must(args...); got != want {
			t.Fatalf("%v without a role is not the owner:\n%s\nwant\n%s", args, got, want)
		}
	}
	if out := must("task", "list", "--all"); !strings.Contains(out, "someone else's") || !strings.Contains(out, "look around") {
		t.Fatal(out)
	}
	if _, _, err := run(dir, "task", "show", "--originator", "you", "--task", tk.ID); service.CodeOf(err) != service.NotFound {
		t.Fatalf("another originator's task: %v", err)
	}
	if _, _, err := run(dir, "admin", "resolve", "--task", tk.ID, "--generation", "0", "--reason", "r"); service.CodeOf(err) != service.Conflict {
		t.Fatalf("resolve of a task that is not uncertain: %v", err)
	}
	if _, _, err := run(dir, "admin", "release-digest", "--digest", "dgt_missing", "--reason", "r"); service.CodeOf(err) != service.NotFound {
		t.Fatalf("release of an unknown digest: %v", err)
	}
	// Attached session forgetting uses the owner socket; repeat is a no-op.
	store, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "codex", Surface: "cli", NativeKey: "cli-forget"})
	if err != nil {
		t.Fatal(err)
	}
	out := must("agent", "forget", a.Handle, "--reason", "Acceptance run ended")
	if !strings.Contains(out, a.Handle+" gone: Acceptance run ended") {
		t.Fatal(out)
	}
	var forgotten service.AgentView
	if err := json.Unmarshal([]byte(must("agent", "forget", "--agent", a.Handle, "--reason", "retry", "--json")), &forgotten); err != nil || forgotten.ForgetReason != "Acceptance run ended" || forgotten.ForgotAt == "" {
		t.Fatal(forgotten, err)
	}
	if out := must("agent", "show", a.Handle); !strings.Contains(out, "Acceptance run ended") {
		t.Fatal(out)
	}
	hg, err := store.CreateGrant(ctx, "dot", task.TokenHash("cjk_cli_hide"))
	if err != nil {
		t.Fatal(err)
	}
	joined, _, err := store.JoinAgent(ctx, task.JoinIn{Client: "dot", Surface: "generic", Connection: "grant:" + hg.ID, Key: "k", Grant: hg.ID})
	if err != nil {
		t.Fatal(err)
	}
	if out := must("agent", "forget", joined.Handle); !strings.Contains(out, joined.Handle+" hidden: it shows again when it calls again") {
		t.Fatal(out)
	}
	if out := must("agent", "show", joined.Handle); !strings.Contains(out, "hidden") || !strings.Contains(out, "Removed from the list by the owner.") {
		t.Fatal(out)
	}
	if out := must("agent", "unhide", joined.Handle); !strings.Contains(out, joined.Handle+" shown") {
		t.Fatal(out)
	}
	if _, _, err := run(dir, "agent", "forget", a.Handle, "--reason", " "); service.CodeOf(err) != service.InvalidArgument {
		t.Fatalf("a session's blank reason: %v", err)
	}

	if out := must("task", "delegate", "--originator", "me", "--profile", "fake", "--cwd", work, "--brief", "branch named",
		"--branch", "acme/fix/cli", "--base", "main", "--default-base"); !strings.Contains(out, "branch acme/fix/cli from main") ||
		!strings.Contains(out, "base: repository default, set by this call") {
		t.Fatal(out)
	}
	if out := must("task", "delegate", "--originator", "me", "--profile", "fake", "--cwd", work, "--brief", "default used"); !strings.Contains(out, "base: repository default") {
		t.Fatal(out)
	}
	if out := must("admin", "repo-bases"); !strings.Contains(out, "main") || !strings.Contains(out, "/work/.git") {
		t.Fatal(out)
	}
	if out := must("admin", "repo-bases", "--clear", work); !strings.Contains(out, "default base main of") {
		t.Fatal(out)
	}
	if _, _, err := run(dir, "admin", "repo-bases", "--clear", work); err == nil || !strings.Contains(err.Error(), "has no default base") {
		t.Fatal(err)
	}
	if out := must("task", "delegate", "--originator", "me", "--profile", "fake", "--cwd", t.TempDir(), "--brief", "write notes"); !strings.Contains(out,
		"directory, not a worktree: cwd is not inside a git repository") {
		t.Fatal(out)
	}
	if _, _, err := run(dir, "session", "purge", "--dry-run"); err == nil || !strings.Contains(err.Error(), "drives no executor sessions") {
		t.Fatalf("session purge: %v", err)
	}
	if _, _, err := run(dir, "session", "purge", "--agent"); err == nil {
		t.Fatal("session purge took an agent flag")
	}
	kept := must("task", "delegate", "--originator", "me", "--profile", "fake", "--cwd", work, "--brief", "keep it", "--keep-session")
	keptID := strings.Fields(kept)[1]
	if out := must("task", "show", keptID, "--originator", "me"); !strings.Contains(out, "harness     kept when the context closes") {
		t.Fatal(out)
	}
	if _, _, err := run(dir, "task", "accept", keptID, "--originator", "me", "--close"); err == nil || !strings.Contains(err.Error(), "no report to accept yet") {
		t.Fatalf("accept --close of a running task: %v", err)
	}
	// A task that ended without a report, with a sibling task still open in
	// its context, neither accepts nor closes: the command says why and fails.
	var keptTask service.Task
	if err := json.Unmarshal([]byte(must("task", "show", keptID, "--originator", "me", "--json")), &keptTask); err != nil {
		t.Fatal(err)
	}
	sibling := strings.Fields(must("task", "delegate", "--originator", "me", "--context", keptTask.ContextID, "--brief", "second"))[1]
	must("task", "cancel", keptID, "--originator", "me", "--reason", "done")
	_, _, err = run(dir, "task", "message", "--task", keptID, "--originator", "me", "--text", "more")
	printed, ok := "", false
	if err != nil {
		_, printed, ok = strings.Cut(err.Error(), "\nNext: ")
	}
	words := strings.Fields(strings.ReplaceAll(printed, "TEXT", "again"))
	if !ok || len(words) == 0 || words[0] != "cuejack" || !slices.Contains(words, "--state-dir") || !slices.Contains(words, "--originator") {
		t.Fatalf("message to an ended task: %v", err)
	}
	var replayed bytes.Buffer
	if err := Run(context.Background(), append(words[1:], "--json"), &replayed, io.Discard, "test-version"); err != nil {
		t.Fatalf("printed next %q failed: %v", printed, err)
	}
	var next service.Task
	if err := json.Unmarshal(replayed.Bytes(), &next); err != nil || next.ContextID != keptTask.ContextID {
		t.Fatalf("printed next %q started %+v, %v", printed, next, err)
	}
	must("task", "cancel", next.ID, "--originator", "me", "--reason", "done")
	if out, _, err := run(dir, "task", "accept", keptID, "--originator", "me", "--close"); err == nil ||
		!strings.Contains(err.Error(), "The task ended without a report") || !strings.Contains(out, "stays open: open tasks "+sibling) {
		t.Fatalf("accept --close with an open sibling: %v\n%s", err, out)
	}
	must("task", "cancel", sibling, "--originator", "me", "--reason", "done")
	out = must("task", "accept", keptID, "--originator", "me", "--close")
	for _, want := range []string{"task " + keptID + ": conflict: The task ended without a report", "closed\n", "harness session kept: no harness session was created"} {
		if !strings.Contains(out, want) {
			t.Fatalf("want %q in\n%s", want, out)
		}
	}
	if _, _, err := run(dir, "task", "accept", "tsk_missing", "--originator", "me", "--close"); err == nil || !strings.Contains(err.Error(), "not_found") {
		t.Fatalf("accept --close of a missing task: %v", err)
	} // A swarm: one task, its roster printed; its members work in cwd.
	if out := must("task", "delegate", "--originator", "me", "--cwd", work, "--brief", "build together", "--key", "swarm-1",
		"--members", `[{"name":"modeler","profile":"fake"},{"name":"tester","profile":"fake"}]`, "--finalizer", "tester"); !strings.Contains(out, "member modeler") ||
		!strings.Contains(out, "member tester (finalizer)") || strings.Contains(out, "workspace ") {
		t.Fatal(out)
	}
}

// The CLI writes the link it was run by (~/.local/bin/cuejack); status runs
// from the link and from its target (Cuejack.app), without a daemon.
func TestIntegrateStatusAcceptsALinkedBinary(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, home, bin := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	target, link := filepath.Join(bin, "Cuejack.app", "cuejack"), filepath.Join(bin, "cuejack")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if out, stderr, err := run(state, "integrate", "codex", "--command", link); err != nil {
		t.Fatalf("%v %s %s", err, out, stderr)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "config.toml")); !strings.Contains(string(b), `command = "`+link+`"`) {
		t.Fatalf("config:\n%s", b)
	}
	for _, command := range []string{link, target} {
		out, _, err := run(state, "integrate", "status", "--client", "codex", "--command", command, "--json")
		var st integrationStatus
		if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Codex == nil || !st.Codex.Entry.Current {
			t.Fatalf("status for %s: %v %s", command, err, out)
		}
	}
}

func TestIntegrateCodex(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, home := t.TempDir(), t.TempDir()
	config := filepath.Join(home, "config.toml")
	original := "# mine\nmodel = \"m\""
	if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	out, stderr, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack")
	skillDir := filepath.Join(user, ".agents", "skills", "cuejack")
	if err != nil || !strings.Contains(out, "added") || !strings.Contains(out, "saved the previous config as "+config+".cuejack-backup") ||
		!strings.Contains(out, "skill: installed "+skillDir) {
		t.Fatalf("%v %s %s", err, out, stderr)
	}
	b, _ := os.ReadFile(config)
	if !strings.Contains(string(b), `args = ["--state-dir", "`+state+`", "mcp", "--client", "codex", "--codex-home", "`+home+`"]`) {
		t.Fatalf("config:\n%s", b)
	}
	// --client codex: the test must never run a real claude binary.
	out, _, err = run(state, "integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack", "--json")
	var both integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &both) != nil || both.Codex == nil || both.Claude != nil {
		t.Fatalf("status: %v %s", err, out)
	}
	st := *both.Codex
	if st.Entry.State != "managed" || !st.Entry.Current || st.Skill != "current" ||
		!strings.Contains(st.AppServer, "no Codex app-server control socket") || !strings.Contains(st.AppServer, "give your user this command: cuejack integrate codex; it installs the Cuejack hooks") ||
		!strings.Contains(st.Daemon, "not reachable") || !slices.Equal(st.Entry.Hooks, codex.HookEvents) {
		t.Fatalf("status: %v %s", err, out)
	}
	if out, _, _ := run(state, "integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack"); !strings.Contains(out, "installed (UserPromptSubmit, Stop, SessionStart, Interrupt, PermissionRequest, PostToolUse)") ||
		!strings.Contains(out, "cuejack integrate codex asks Codex to record its trust") {
		t.Fatal(out)
	}
	if out, _, _ := run(state, "integrate", "status", "--client", "codex"); !strings.Contains(out, "installed, but not current: it runs /opt/bin/cuejack, not ") ||
		strings.Contains(out, "state directory") || strings.Contains(out, "pre-approves") {
		t.Fatal(out)
	}
	// The originator tools are pre-approved by default, by one key of the block.
	if !strings.Contains(string(b), "\ndefault_tools_approval_mode = \"approve\"\n") || strings.Contains(string(b), ".tools.") || !st.Entry.Preapproved {
		t.Fatalf("not pre-approved: %+v\n%s", st.Entry, b)
	}
	out, _, err = run(state, "integrate", "codex", "--command", "/opt/bin/cuejack", "--no-preapprove")
	if b, _ = os.ReadFile(config); err != nil || !strings.Contains(out, "pre-approval: off") || strings.Contains(string(b), "approval_mode") {
		t.Fatalf("--no-preapprove: %v %s\n%s", err, out, b)
	}
	// A second integrate keeps the first backup, the config from before
	// Cuejack, and says so.
	if b, _ := os.ReadFile(config + ".cuejack-backup"); string(b) != original || !strings.Contains(out, "kept the existing backup "+config+".cuejack-backup") {
		t.Fatalf("second integrate: %s\nbackup %q", out, b)
	}
	out, _, _ = run(state, "integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack")
	if !strings.Contains(out, "installed (current)") || !strings.Contains(out, "off (Codex decides by its own rules") {
		t.Fatalf("status without pre-approval:\n%s", out)
	}
	// A plain integrate keeps the owner's choice; its flag changes it.
	if out, _, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack"); err != nil || !strings.Contains(out, "pre-approval: off") {
		t.Fatal(out, err)
	}
	if out, _, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack", "--preapprove"); err != nil || !strings.Contains(out, "pre-approval: on") {
		t.Fatal(out, err)
	}
	// Status names the owner's own table beside the default.
	b, _ = os.ReadFile(config)
	const own = "\n[mcp_servers.cuejack.tools.providers]\napproval_mode = \"prompt\"\n"
	if err := os.WriteFile(config, append(slices.Clone(b), own...), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, _ := run(state, "integrate", "status", "--client", "codex"); !strings.Contains(out, "except a tool for which you set something else") ||
		!strings.Contains(out, "[mcp_servers.cuejack.tools.providers]") {
		t.Fatal(out)
	}
	if err := os.WriteFile(config, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(state, "integrate", "codex", "--preapprove", "--no-preapprove"); err == nil || !strings.Contains(err.Error(), "do not go together") {
		t.Fatal(err)
	}
	if out, _, err := run(state, "integrate", "codex", "--remove"); err != nil || !strings.Contains(out, "removed") ||
		!strings.Contains(out, "skill: removed "+skillDir) || !strings.Contains(out, "kept the exclusions") {
		t.Fatal(out, err)
	}
	if b, _ := os.ReadFile(config); string(b) != original+"\n[shell_environment_policy]\nexclude = ["+quotedNames(harnesses.ForeignCredentials(codex.Name))+"]\n" {
		t.Fatalf("after remove:\n%q", b)
	}
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Fatalf("skill left: %v", err)
	}
	// A skills/cuejack that Cuejack did not write is reported and left alone.
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack"); err != nil || !strings.Contains(out, "skill: left "+skillDir+" alone") {
		t.Fatal(out, err)
	}
	if out, _, _ := run(state, "integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack"); !strings.Contains(out, "a skill that Cuejack did not write") {
		t.Fatal(out)
	}
	if out, _, err := run(state, "integrate", "codex", "--remove"); err != nil || !strings.Contains(out, "skill: left "+skillDir+" alone") {
		t.Fatal(out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(skillDir, "SKILL.md")); string(b) != "mine" {
		t.Fatalf("the owner's skill changed: %q", b)
	}
}

// integrate claude drives only the claude binary it is given, here a fake
// script that records its arguments; it never edits Claude's settings, and it
// refuses a Claude Code without Mods. Status reports the plugin and the
// daemon's view.
func TestIntegrateClaude(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, bin := t.TempDir(), t.TempDir()
	log := filepath.Join(bin, "calls")
	fake := filepath.Join(bin, "claude")
	script := fakeClaudeInstallScript(bin)

	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "version"), []byte("2.1.286 (Claude Code)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(state, "integrate", "claude", "--claude", fake); err == nil || !strings.Contains(err.Error(), "2.1.287 or later") {
		t.Fatalf("old Claude Code: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "version"), []byte("2.1.290 (Claude Code)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := run(state, "integrate", "claude", "--claude", fake, "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, "installed cuejack@cuejack-local at user scope") {
		t.Fatalf("%v %s %s", err, out, stderr)
	}
	calls, _ := os.ReadFile(log)
	for _, want := range []string{"plugin marketplace add " + filepath.Join(state, "integrations", "claude") + " --scope user", "plugin install cuejack@cuejack-local --scope user"} {
		if !strings.Contains(string(calls), want) {
			t.Fatalf("calls:\n%s", calls)
		}
	}
	out, _, err = run(state, "integrate", "status", "--client", "claude", "--claude", fake, "--command", "/opt/bin/cuejack", "--json")
	var st integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Claude == nil || st.Codex != nil || st.Claude.Version != "2.1.290" ||
		!st.Claude.Supported || !st.Claude.Current || st.Claude.Skill != "current" || !strings.Contains(st.Claude.Daemon, "not reachable") ||
		len(st.Claude.Preapproved) != len(mcp.OriginatorToolNames()) {
		t.Fatalf("status: %v %s", err, out)
	}
	configJS := filepath.Join(state, "integrations", "claude", "plugin", "hooks", "config.js")
	tools, _ := json.Marshal(mcp.OriginatorToolNames())
	if b, _ := os.ReadFile(configJS); !strings.Contains(string(b), "export const preapproved = "+string(tools)+"\n") ||
		!strings.Contains(string(b), "export const originatorTools = "+string(tools)+"\n") {
		t.Fatalf("config.js:\n%s", b)
	}
	out, _, err = run(state, "integrate", "claude", "--claude", fake, "--command", "/opt/bin/cuejack", "--no-preapprove")
	if b, _ := os.ReadFile(configJS); err != nil || !strings.Contains(out, "pre-approval: off") || !strings.Contains(string(b), "export const preapproved = []\n") ||
		!strings.Contains(string(b), "export const originatorTools = "+string(tools)+"\n") {
		t.Fatalf("--no-preapprove: %v %s\n%s", err, out, b)
	}
	// The source tree's config.js, which `claude plugin test` loads, lists the
	// same originator tools.
	if b, err := os.ReadFile(filepath.Join("..", "..", "integrations", "claude-code", "plugin", "hooks", "config.js")); err != nil ||
		!strings.Contains(string(b), "export const originatorTools = "+string(tools)+"\n") {
		t.Fatalf("source config.js: %v\n%s", err, b)
	}
	if out, _, err := run(state, "integrate", "claude", "--remove", "--claude", fake); err != nil || !strings.Contains(out, "deleted") {
		t.Fatal(out, err)
	}
}

// This synthetic CLI tracks installation; successful install verification must
// read the actual declared folder rather than assuming an empty plugin list.
func fakeClaudeInstallScript(bin string) string {
	return fakeClaudePluginScript(bin, "cat "+filepath.Join(bin, "version"), "[]", filepath.Join(bin, "calls"), "")
}

func fakeClaudePluginScript(dir, version, list, log, prefix string) string {
	return `#!/bin/sh
echo "` + prefix + `$*" >> ` + log + `
case "$*" in
--version) ` + version + ` ;;
'plugin marketplace list --json')
 if [ -f ` + filepath.Join(dir, "market") + ` ]; then printf '[{"name":"cuejack-local","path":"%s"}]\n' "$(cat ` + filepath.Join(dir, "market") + `)"; else echo '[]'; fi ;;
'plugin list --json')
 if [ -f ` + filepath.Join(dir, "installed") + ` ]; then
  loaded="$(cat ` + filepath.Join(dir, "market") + `)/plugin"
  if [ -f ` + filepath.Join(dir, "read-from") + ` ]; then loaded="$(cat ` + filepath.Join(dir, "read-from") + `)"; fi
  printf '[{"id":"cuejack@cuejack-local","scope":"user","enabled":true,"readFromFolder":"%s"},{"id":"cuejack-notices@cuejack-local","scope":"user","enabled":true,"readFromFolder":"%s/notices"}]\n' "$loaded" "$(cat ` + filepath.Join(dir, "market") + `)"
 else echo '` + list + `'; fi ;;
plugin\ marketplace\ add*) printf '%s\n' "$4" > ` + filepath.Join(dir, "market") + ` ;;
plugin\ install*|plugin\ update*) touch ` + filepath.Join(dir, "installed") + ` ;;
plugin\ uninstall*) rm -f ` + filepath.Join(dir, "installed") + ` ;;
plugin\ marketplace\ remove*) rm -f ` + filepath.Join(dir, "market") + ` ;;
*--json) echo '[]' ;;
esac
`
}

// A command that reaches the owner's claude by accident fails loudly in
// tests: testenv puts a failing stub first on PATH.
func TestAccidentalHarnessCallFailsLoudly(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	if _, _, err := run(state, "integrate", "claude", "--command", "/opt/bin/cuejack"); err == nil || !strings.Contains(err.Error(), testenv.Marker) {
		t.Fatalf("integrate claude without --claude: %v", err)
	}
	out, _, err := run(state, "integrate", "status", "--client", "claude", "--json")
	var st integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Claude == nil || !strings.Contains(st.Claude.Error, testenv.Marker) {
		t.Fatalf("status: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(state, "integrations")); !os.IsNotExist(err) {
		t.Fatal("a failed integrate wrote files")
	}
}

func TestShowAdjustmentNamesSideEffects(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	tw := table(&b)
	showAdjustment(tw, service.Adjustment{Revision: 1, Applied: 1, Answered: 1,
		Effective:   map[string]string{"mode": "acceptEdits", "model": "sonnet", "effort": "xhigh"},
		SideEffects: []string{"effort: xhigh (changed by model switch)"}})
	tw.Flush()
	out := b.String()
	if !strings.Contains(out, "effort=xhigh") || !strings.Contains(out, "side effects  effort: xhigh (changed by model switch)") ||
		!strings.Contains(out, "revision 1 applied") {
		t.Fatalf("task show:\n%s", out)
	}
}

// integrate status shows each Codex thread's latest observation, never a
// status an earlier daemon stored: here no shared app-server answers, so the
// thread points at that row instead of an old reason.
func TestIntegrateStatusShowsTheLatestObservation(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshPath(t, filepath.Join(dir, "tasks.db"))
	home := t.TempDir()
	plugins, err := harness.NewRegistry(claude.Plugin{}, codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := testenv.NewReady()
	go func() { done <- local.ServeWithOptions(ctx, dir, ready, local.Options{Harnesses: plugins}) }()
	defer func() { stop(); <-done }()
	ready.Wait(t, done)
	store, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.RegisterOriginator(ctx, "codex:thr-1", json.RawMessage(`{"codexHome":"`+home+`"}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.SetOriginatorStatus(ctx, "codex:thr-1", "stale reason from an earlier daemon"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(dir, "integrate", "status", "--client", "codex", "--codex-home", home, "--command", "/opt/bin/cuejack", "--json")
	var st integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.Codex == nil || len(st.Codex.Threads) != 1 {
		t.Fatalf("status: %v %s", err, out)
	}
	if got := st.Codex.Threads[0].Status; strings.Contains(got, "stale") || !strings.Contains(got, "app-server") {
		t.Fatalf("thread status = %q", got)
	}
	if got := st.Codex.Threads[0].DispatcherStatus; got != "stale reason from an earlier daemon" {
		t.Fatalf("lost dispatcher observation = %q", got)
	}
	text, _, _ := run(dir, "integrate", "status", "--client", "codex", "--codex-home", home, "--command", "/opt/bin/cuejack")
	if !strings.Contains(text, "no content-hook call recorded") {
		t.Fatalf("status = %s", text)
	}
	if _, err := store.HandDigest(ctx, "codex:thr-1", "codex", "", task.DigestOptions{}); err != nil {
		t.Fatal(err)
	}
	text, _, _ = run(dir, "integrate", "status", "--client", "codex", "--codex-home", home, "--command", "/opt/bin/cuejack")
	if !strings.Contains(text, "hook") || !strings.Contains(text, "last called at ") || !strings.Contains(text, "handoff and model consumption are not confirmed") || !strings.Contains(text, "last recorded status: stale reason") || strings.Contains(text, "last recorded at") {
		t.Fatalf("status after a hook call = %s", text)
	}
	// A home with no thread lists none: [], not null.
	out, _, err = run(dir, "integrate", "status", "--client", "codex", "--codex-home", t.TempDir(), "--command", "/opt/bin/cuejack", "--json")
	var raw struct {
		Codex struct {
			Threads json.RawMessage `json:"threads"`
		} `json:"codex"`
	}
	if err != nil || json.Unmarshal([]byte(out), &raw) != nil || string(raw.Codex.Threads) != "[]" {
		t.Fatalf("threads of an empty home: %v %s", err, out)
	}
}

// The help lists every registered noun with every verb (a noun missing
// from the list once hid its commands).
func TestHelpListsEveryCommand(t *testing.T) {
	t.Parallel()
	var out, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"help"}, &out, &stderr, "test-version"); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	for _, c := range commands {
		if c.noun == "__host" {
			continue
		}
		if !strings.Contains(help, "\n"+fmt.Sprintf("%-9s ", c.noun)) {
			t.Errorf("noun %s is not in the help", c.noun)
		}
		if c.verb == "" {
			continue // the noun is the command; its line is the noun's
		}
		if !strings.Contains(nounUsage(c.noun), "\n"+fmt.Sprintf("  %-9s %s", c.verb, c.summary)) {
			t.Errorf("%s %s is not in the help", c.noun, c.verb)
		}
	}
	for _, want := range []string{"provider  ", "  list      List providers", "profile   ", "  check     Load profiles.json"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
}

// A peer task canceled at a close, whose report came late, reads
// as canceled with its basis first and the late report second, never as a
// success.
func TestCanceledTaskWithLateReport(t *testing.T) {
	t.Parallel()
	tk := service.Task{ID: "task_1", State: task.Canceled, CancelBasis: task.BasisClosed, Brief: "b",
		Report: &service.Report{Outcome: "succeeded", Summary: "done it\nmore"}}
	if got := state(tk) + "  " + summary(tk); got != "canceled (closed without stop evidence)  late report: succeeded: done it" {
		t.Fatalf("list row = %q", got)
	}
	var b bytes.Buffer
	showTask(&b, service.TaskDetail{Task: tk})
	out := b.String()
	if !strings.Contains(out, "canceled (closed without stop evidence)") || !strings.Contains(out, "late report") ||
		strings.Index(out, "late report") > strings.Index(out, "succeeded") {
		t.Fatalf("show:\n%s", out)
	}
	done := service.Task{State: task.Completed, Report: &service.Report{Outcome: "succeeded", Summary: "ok"}}
	if got := state(done) + "  " + summary(done); got != "completed  succeeded: ok" {
		t.Fatalf("completed row = %q", got)
	}
}

// provider list prints each profile's resolved mode with its source and
// mark, or why a call without a mode is refused.
func TestModeText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		m    *service.ModeView
		want string
	}{
		{nil, "-"},
		{&service.ModeView{Mode: "plan", Source: "profile"}, "plan (profile)"},
		{&service.ModeView{Mode: "bypassPermissions", Source: "Cuejack default", HighPermission: true}, "bypassPermissions (Cuejack default) [HIGH-PERMISSION]"},
		{&service.ModeView{Error: "the default mode x is not allowed"}, "refused: the default mode x is not allowed"},
	} {
		if got := modeText(c.m); got != c.want {
			t.Fatalf("modeText(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}

// A no-report task shows what the host saw at the idle turn end and the
// activity after it, in task show and agent show; its state stays.
func TestIdleDetailAndActivityAfterIdle(t *testing.T) {
	t.Parallel()
	after := &service.AfterIdle{Count: 3, LatestAt: "2026-10-08T10:00:00Z"}
	tk := service.Task{ID: "task_1", State: task.InputRequired, Reason: task.ReasonNoReport, ReasonDetail: task.IdleDetail(task.IdleView{Background: 2}), ActivityAfterIdle: after}
	var b bytes.Buffer
	showTask(&b, service.TaskDetail{Task: tk})
	line := "3 activity lines arrived after the turn ended, the latest at 2026-10-08T10:00:00Z"
	if out := b.String(); !strings.Contains(out, "input-required/no-report") || !strings.Contains(out, task.IdleDetail(task.IdleView{Background: 2})) || !strings.Contains(out, line) {
		t.Fatalf("task show:\n%s", out)
	}
	b.Reset()
	showAgent(&b, service.AgentDetail{Tasks: []service.AgentTaskView{{TaskID: "task_1", State: task.InputRequired, Reason: task.ReasonNoReport,
		ReasonDetail: task.IdleDetail(task.IdleView{Background: 2}), ActivityAfterIdle: after}}})
	if out := b.String(); !strings.Contains(out, "task_1 input-required (no-report)\n    "+task.IdleDetail(task.IdleView{Background: 2})+"\n    "+line) {
		t.Fatalf("agent show:\n%s", out)
	}
}

// inbox list names how to reply to a message: send for a session, task
// message for an executor's open task, task delegate --context after it.
func TestInboxNamesTheReplyRoute(t *testing.T) {
	t.Parallel()
	msg := func(fromTask, fromContext string) service.Notice {
		return service.Notice{ID: "ntc_1", Kind: task.NoticeMessage, Message: &service.PeerMessage{MessageID: "msg_1",
			Metadata: service.PeerMetadata{From: "fake-aaaaaa", FromTask: fromTask, FromContext: fromContext},
			Parts:    []service.TextPart{{Kind: "text", Text: "hello\nmore"}}}}
	}
	closedMsg := msg("", "ctx_1")
	closedMsg.Message.Metadata.Reply = delivery.ReplyAction(task.PeerMessage{FromContext: "ctx_1", FromClosed: true, FromLast: "tsk_1"})
	lost := func(end, note string) service.Notice {
		return service.Notice{Kind: task.NoticeUndeliverable, MessageEnd: end, Message: &service.PeerMessage{MessageID: "msg_1", Metadata: service.PeerMetadata{To: "h", Note: note}}}
	}
	for _, c := range []struct {
		n    service.Notice
		want string
	}{
		{lost(task.MessageNotDelivered, "no"), "message msg_1 to h was not sent: no"},
		{lost(task.MessageNotAcknowledged, "gone"), "message msg_1 to h was not acknowledged: gone"},
		{msg("", ""), "from fake-aaaaaa: hello"},
		{msg("tsk_1", "ctx_1"), "from executor fake-aaaaaa of task tsk_1 (reply with task message): hello"},
		{msg("", "ctx_1"), "from executor fake-aaaaaa, its task ended (reply with task delegate --context ctx_1): hello"},
		{closedMsg, "from executor fake-aaaaaa, its context is closed (reply with task delegate --ref tsk_1): hello"},
		{service.Notice{Kind: task.NoticeDropped, TaskID: "tsk_1", Detail: "Your message msg_1 was not delivered: it ended."}, "Your message msg_1 was not delivered: it ended."},
	} {
		if got := noticeSummary(c.n); got != c.want {
			t.Fatalf("summary = %q, want %q", got, c.want)
		}
	}
}

// agent show and agent list show the MCP era of a session's last calls.
func TestAgentShowsTheMCPEra(t *testing.T) {
	t.Parallel()
	m := &service.MCPUse{Era: "modern", Protocol: "2026-07-28", Client: "claude-code 2.1.300", SeenAt: "2026-10-08T10:00:00Z"}
	var b bytes.Buffer
	showAgent(&b, service.AgentDetail{AgentView: service.AgentView{Handle: "claude-cli-000001", MCP: m}})
	if out := b.String(); !strings.Contains(out, "modern, protocol 2026-07-28, client claude-code 2.1.300 (recorded 2026-10-08T10:00:00Z)") {
		t.Fatalf("agent show:\n%s", out)
	}
}

// integrate --dry-run lists what the run would change and writes nothing;
// --json gives the target and the changes.
func TestIntegrateDryRun(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	// A short state directory: the Mod's agent socket path is bounded.
	state, err := os.MkdirTemp("/tmp", "cj-dry-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	home := t.TempDir()
	config := filepath.Join(home, "config.toml")
	original := "# mine\nmodel = \"m\"\n"
	if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	skillDir := filepath.Join(user, ".agents", "skills", "cuejack")
	out, _, err := run(state, "integrate", "codex", "--dry-run", "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, "integrate would:") || !strings.Contains(out, "add the Cuejack MCP server to "+config) ||
		!strings.Contains(out, "save the previous config as "+config+".cuejack-backup") || !strings.Contains(out, "install the Cuejack skill in "+skillDir) ||
		!strings.Contains(out, "pre-approval: on") {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, _ := os.ReadFile(config); string(b) != original {
		t.Fatalf("a dry run wrote config.toml:\n%s", b)
	}
	for _, p := range []string{skillDir, config + ".cuejack-backup"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("a dry run wrote %s", p)
		}
	}
	if _, _, err := run(state, "integrate", "codex", "--dry-run", "--remove"); err == nil || !strings.Contains(err.Error(), "does not go with --remove") {
		t.Fatalf("--dry-run --remove: %v", err)
	}
	codexArgs := []string{"integrate", "codex", "--codex-home", home, "--command", "/opt/bin/cuejack"}
	if p, err := planOf(state, codexArgs...); err != nil || len(p.Changes) != 5 || p.Target != config || !strings.HasPrefix(p.Changes[1], "turn pre-approval on") ||
		!strings.HasPrefix(p.Changes[2], "exclude from Codex shell commands: ") {
		t.Fatalf("dry run: %v %+v", err, p)
	}
	if out, _, err := run(state, codexArgs...); err != nil || !strings.Contains(out, "added the Cuejack MCP server") {
		t.Fatalf("run: %v %s", err, out)
	}
	if p, err := planOf(state, codexArgs...); err != nil || len(p.Changes) != 0 {
		t.Fatalf("current: %v %+v", err, p)
	}
	// An update keeps the first backup.
	codexArgs[len(codexArgs)-1] = "/opt/other/cuejack"
	if p, err := planOf(state, codexArgs...); err != nil || len(p.Changes) != 2 ||
		p.Changes[0] != "update the Cuejack MCP server in "+config || !strings.HasPrefix(p.Changes[1], "keep the existing backup") {
		t.Fatalf("update: %v %+v", err, p)
	}

	// Claude Code: the plan names each step; only the fake claude runs, and
	// only to read.
	bin := t.TempDir()
	log, fake := filepath.Join(bin, "calls"), filepath.Join(bin, "claude")
	script := fakeClaudeInstallScript(bin)
	if err := os.WriteFile(filepath.Join(bin, "version"), []byte("2.1.290 (Claude Code)"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(state, "integrate", "claude", "--dry-run", "--claude", fake, "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, "write the plugins to "+filepath.Join(state, "integrations", "claude")) ||
		!strings.Contains(out, "add the cuejack-local marketplace") || !strings.Contains(out, "install cuejack@cuejack-local at user scope") ||
		!strings.Contains(out, "install cuejack-notices@cuejack-local at user scope") {
		t.Fatalf("%v\n%s", err, out)
	}
	calls, _ := os.ReadFile(log)
	if strings.Contains(string(calls), "marketplace add") || strings.Contains(string(calls), "plugin install") {
		t.Fatalf("a dry run changed Claude Code:\n%s", calls)
	}
	if _, err := os.Stat(filepath.Join(state, "integrations")); !os.IsNotExist(err) {
		t.Fatal("a dry run wrote the plugin")
	}
	out, _, err = run(state, "integrate", "claude", "--claude", fake, "--claude-home", os.Getenv("HOME"), "--command", "/opt/bin/cuejack")
	if err != nil || !strings.Contains(out, "installed cuejack@cuejack-local at user scope") {
		t.Fatalf("claude: %v %s", err, out)
	}
}

// integratePlan is integrate --dry-run --json's plan.
type integratePlan struct {
	Target  string   `json:"target"`
	Changes []string `json:"changes"`
}

// planOf runs an integrate command with --dry-run --json and reads its plan.
func planOf(state string, args ...string) (integratePlan, error) {
	out, _, err := run(state, append(slices.Clone(args), "--dry-run", "--json")...)
	if err != nil {
		return integratePlan{}, err
	}
	var p integratePlan
	err = json.Unmarshal([]byte(out), &p)
	return p, err
}

func TestSetupIntegrations(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	// A short state directory: the Mod's agent socket path is bounded.
	state, err := os.MkdirTemp("/tmp", "cj-setup-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	fake := filepath.Join(bin, "claude")
	script := "#!/bin/sh\ncase \"$*\" in\n--version) echo '2.1.290 (Claude Code)' ;;\n*--json) echo '[]' ;;\nesac\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	command, _ := os.Executable()
	if _, _, err := run(state, "integrate", "codex", "--command", command); err != nil {
		t.Fatal(err)
	}
	e := &env{plugins: harnesses, dir: state, version: "test-version"}
	got := readProbes(e.setupProbes())
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	if ag := got[2]; ag.Harness != "antigravity" || ag.State != "absent" || ag.Home != filepath.Join(user, ".gemini") || !strings.Contains(ag.Facts[1].Value, "not installed; run cuejack integrate antigravity") {
		t.Fatalf("antigravity: %+v", ag)
	}
	cx, cl := got[0], got[1]
	if cx.Harness != "codex" || cx.State != "current" || cx.Home != home || cx.Skill != "current" || cx.PreapprovalOff ||
		cx.Facts[1].Label != "entry" || !strings.Contains(cx.Facts[1].Value, "installed (current)") || cx.Command != command {
		t.Fatalf("codex: %+v", cx)
	}
	if cl.Harness != "claude" || cl.State != "absent" || cl.Binary != fake || !strings.Contains(cl.Facts[1].Value, "not installed; run cuejack integrate claude") {
		t.Fatalf("claude: %+v", cl)
	}
	// No claude on the daemon's PATH: not installed, said so.
	t.Setenv("PATH", t.TempDir())
	if got := readProbes(e.setupProbes()); got[1].State != "absent" || !strings.Contains(got[1].Facts[0].Value, "no claude command") {
		t.Fatalf("no claude: %+v", got[1])
	}
}

// An installed adapter set names the oldest Claude Code that an executor needs;
// integrate says once that this one is older, installs the plugin all the same,
// and keeps stdout one JSON document.
func TestIntegrateSaysTooOldForExecutors(t *testing.T) {
	const want = "Claude Code 2.1.290 is too old for executors: run `claude update` to get 2.1.327 or later.\n"
	state, err := os.MkdirTemp("/tmp", "cj-old-") // the agent socket's path is bounded
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	bin, _ := fakeClaude(t, "[]")
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, stderr, err := run(state, "integrate", "claude"); err != nil || strings.Contains(out+stderr, "too old") {
		t.Fatalf("no adapter set: %v %s %s", err, out, stderr)
	}
	store, err := adapterStore()
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(store.Dir, "current", "node_modules", "claude-agent-acp")
	for path, text := range map[string]string{filepath.Join(pkg, "package.json"): `{"name":"a","version":"1.0.0","minimumClaudeCodeVersion":"2.1.327"}`, filepath.Join(pkg, "index.js"): ""} {
		if err := os.MkdirAll(pkg, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Dir(store.Command("x")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../claude-agent-acp/index.js", store.Command("claude-agent-acp")); err != nil {
		t.Fatal(err)
	}
	out, stderr, err := run(state, "integrate", "claude")
	if err != nil || strings.Count(out, want) != 1 {
		t.Fatalf("%v %s %s", err, out, stderr)
	}
	out, stderr, err = run(state, "integrate", "claude", "--json")
	if err != nil || !json.Valid([]byte(out)) || !strings.Contains(stderr, want) {
		t.Fatalf("--json: %v %s %s", err, out, stderr)
	}
	if out, _, _ := run(state, "integrate", "claude", "--remove"); strings.Contains(out, "too old") {
		t.Fatal(out)
	}
	// --claude names the binary that counts; the one on PATH is not run.
	path, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(filepath.Join(path, "claude"), []byte("#!/bin/sh\ntouch "+ran+"\necho 2.1.100\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", path+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, stderr, err = run(state, "integrate", "claude", "--claude", bin)
	if _, ranErr := os.Stat(ran); err != nil || strings.Count(out, want) != 1 || ranErr == nil {
		t.Fatalf("--claude: %v %s %s", err, out, stderr)
	}
	// What stays for the owner comes from the setup's read alone: no program runs.
	t.Setenv("PATH", t.TempDir())
	e := &env{plugins: harnesses, dir: state, stdout: io.Discard, stderr: io.Discard}
	for version, n := range map[string]int{"2.1.290 (Claude Code)": 1, "2.1.327 (Claude Code)": 0, "": 0} {
		left := e.leftToOwner(context.Background(), service.Setup{Integrations: []service.SetupIntegration{{Harness: "claude", State: "current"}},
			Adapters: &adapters.Status{CLIs: []adapters.CLI{{Provider: "claude", Version: version}, {Provider: "claude", Version: version, Attached: "x"}, {Provider: "codex", Version: "codex-cli 0.1.0"}}}})
		if len(left) != n || n == 1 && left[0]+"\n" != want {
			t.Fatalf("what stays for the owner with %q: %q", version, left)
		}
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"minimumClaudeCodeVersion":"2.1.400\nrun x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := tooOld(claude.Plugin{}, "2.1.290"); got != "" {
		t.Fatalf("a minimum that is no plain version: %q", got)
	}
}

// fakeClaude writes a claude that records "HOME|CLAUDE_CONFIG_DIR|args"
// for each call and answers plugin list with list.
func fakeClaude(t *testing.T, list string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "claude"), filepath.Join(dir, "calls")
	script := fakeClaudePluginScript(dir, "echo '2.1.290 (Claude Code)'", list, log, "$HOME|$CLAUDE_CONFIG_DIR|")

	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

// --claude-home and --claude-config-dir pin Claude Code's configuration
// root in the children's own environment, never this process's; the
// target is named in the plan.
func TestClaudeRootIsPinned(t *testing.T) {
	state, err := os.MkdirTemp("/tmp", "cj-root-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	daemonHome, ownDir := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", ownDir) // this process's, which must not be used
	bin, log := fakeClaude(t, "[]")
	args := []string{"integrate", "claude", "--claude", bin, "--claude-home", daemonHome, "--claude-config-dir", filepath.Join(daemonHome, "cfg"),
		"--command", "/opt/bin/cuejack"}
	p, err := planOf(state, args...)
	if err != nil || p.Target != filepath.Join(daemonHome, "cfg") || len(p.Changes) != 7 ||
		p.Changes[6] != "turn pre-approval on: Cuejack's tools run without asking, except a tool for which you set something else" {
		t.Fatalf("dry run: %v %+v", err, p)
	}
	if _, _, err := run(state, args...); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	for _, line := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if !strings.HasPrefix(line, daemonHome+"|"+filepath.Join(daemonHome, "cfg")+"|") {
			t.Fatalf("a call outside the pinned root: %q", line)
		}
	}
	// Status uses the stored skill HOME, even from this process's other HOME.
	out, _, err := run(state, "integrate", "status", "--client", "claude", "--claude", bin, "--command", "/opt/bin/cuejack", "--json")
	var status integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &status) != nil || status.Claude.Skill != "current" || status.Claude.SkillLink != "current" ||
		status.Claude.SkillPath != filepath.Join(daemonHome, ".agents/skills/cuejack") {
		t.Fatalf("pinned status: %s %v", out, err)
	}
	// With only --claude-home, the children have no CLAUDE_CONFIG_DIR.
	os.Remove(log)
	if p, err := planOf(state, "integrate", "claude", "--claude", bin, "--claude-home", daemonHome, "--command", "/opt/bin/cuejack"); err != nil ||
		p.Target != filepath.Join(daemonHome, ".claude") {
		t.Fatalf("home root: %v %+v", err, p)
	}
	if calls, _ := os.ReadFile(log); !strings.HasPrefix(string(calls), daemonHome+"||") {
		t.Fatalf("calls: %s", calls)
	}
}

// An update keeps the installed pre-approval setting; a change to it is
// its own line in the plan.
func TestUpdateKeepsThePreapprovalSetting(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, err := os.MkdirTemp("/tmp", "cj-pre-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	command, _ := os.Executable()
	if _, _, err := run(state, "integrate", "codex", "--command", "/opt/old/cuejack", "--no-preapprove"); err != nil {
		t.Fatal(err)
	}
	e := &env{plugins: harnesses, dir: state, version: "test-version"}
	in := readProbes(e.setupProbes())[0]
	if in.State != "outdated" || !in.PreapprovalOff {
		t.Fatalf("setup: %+v", in)
	}
	codexArgs := []string{"integrate", "codex", "--codex-home", in.Home, "--command", in.Command}
	p, err := planOf(state, codexArgs...)
	if err != nil || len(p.Changes) != 2 || !strings.HasPrefix(p.Changes[0], "update the Cuejack MCP server") ||
		!strings.HasPrefix(p.Changes[1], "save the previous config") {
		t.Fatalf("kept: %v %+v", err, p)
	}
	if _, _, err := run(state, codexArgs...); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "config.toml")); strings.Contains(string(b), "approval_mode") || !strings.Contains(string(b), command) {
		t.Fatalf("the update changed pre-approval:\n%s", b)
	}
	// Asked to turn it on, the plan says so on its own line.
	p, err = planOf(state, "integrate", "codex", "--codex-home", in.Home, "--command", "/opt/new/cuejack", "--preapprove")
	if err != nil || !slices.Contains(p.Changes, "turn pre-approval on: Cuejack's tools run without asking, except a tool for which you set something else") {
		t.Fatalf("on: %v %+v", err, p)
	}

	// Claude Code installed with it off: an update keeps it off.
	bin, _ := fakeClaude(t, `[{"id":"cuejack@cuejack-local","scope":"user","enabled":true}]`)
	if _, _, err := run(state, "integrate", "claude", "--claude", bin, "--command", "/opt/old/cuejack", "--no-preapprove"); err != nil {
		t.Fatal(err)
	}
	claudeArgs := []string{"integrate", "claude", "--claude", bin, "--claude-home", home, "--command", "/opt/new/cuejack"}
	p, err = planOf(state, claudeArgs...)
	if err != nil || len(p.Changes) == 0 || slices.ContainsFunc(p.Changes, func(c string) bool { return strings.Contains(c, "pre-approv") }) {
		t.Fatalf("claude kept: %v %+v", err, p)
	}
	if p, err = planOf(state, append(slices.Clone(claudeArgs), "--preapprove")...); err != nil || !slices.Contains(p.Changes,
		"turn pre-approval on: Cuejack's tools run without asking, except a tool for which you set something else") {
		t.Fatalf("claude on: %v %+v", err, p)
	}
}

// readProbes reads each setup probe at once, as the service would.
func readProbes(ps []service.SetupProbe) []service.SetupIntegration {
	out := make([]service.SetupIntegration, len(ps))
	for i, p := range ps {
		out[i] = p.Read(context.Background())
	}
	return out
}

// A FIFO in place of SKILL.md cannot block the setup read. It is reported
// outdated without opening it, and Claude Code still answers.
func TestBlockedIntegrationReadIsBounded(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, err := os.MkdirTemp("/tmp", "cj-fifo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("PATH", t.TempDir()) // no claude: absent
	if _, _, err := run(state, "integrate", "codex", "--command", "/opt/bin/cuejack"); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(user, ".agents", "skills", "cuejack", "SKILL.md")
	if err := os.Remove(skillFile); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(skillFile, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Release the blocked reader.
		if f, err := os.OpenFile(skillFile, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
	})
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := &env{plugins: harnesses, dir: state, version: "test-version"}
	svc := service.New(store, host.ProfilesConfig(harnesses, nil), harnesses)
	svc.SetSetup(service.SetupOptions{Integrations: e.setupProbes(), Budget: 300 * time.Millisecond})
	for range 3 {
		start := time.Now()
		st, err := svc.Setup(context.Background(), service.Owner, service.SetupRequest{})
		if err != nil || time.Since(start) > 5*time.Second {
			t.Fatalf("%v after %s", err, time.Since(start))
		}
		if st.Integrations[0].Skill != "outdated" || st.Integrations[1].State != "absent" {
			t.Fatalf("%+v", st.Integrations)
		}
	}
}

// recordFS records the folder reads of the setup's checker.
type recordFS struct {
	mu   sync.Mutex
	read []string
}

func (f *recordFS) Read(dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, dir)
	return nil
}

func (f *recordFS) IsNetwork(string) (bool, error) { return false, nil }

// A Codex home and a Claude Code configuration root inside a protected
// folder are uses of it: the integrations read them in normal work, so a
// setup read reads them ungated, and the folder never shows "not used"
// while it does. The folder itself is still read only on a check.
func TestIntegrationConfigIsAFolderUse(t *testing.T) {
	user := t.TempDir()
	codexDir, claudeDir := filepath.Join(user, "Documents", "codex"), filepath.Join(user, "Documents", "claude")
	if err := os.MkdirAll(codexDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", user)
	t.Setenv("CODEX_HOME", codexDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("PATH", t.TempDir()) // no claude: absent
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := &env{plugins: harnesses, dir: t.TempDir(), version: "test-version"}
	f := &recordFS{}
	svc := service.New(store, host.ProfilesConfig(harnesses, nil), harnesses)
	svc.SetSetup(service.SetupOptions{Integrations: e.setupProbes(), Folders: f, Home: user})
	st, err := svc.Setup(context.Background(), service.Owner, service.SetupRequest{})
	if err != nil {
		t.Fatal(err)
	}
	d := st.Permissions.Folders[1]
	if d.Name != "Documents" || d.State != permissions.NotChecked || len(d.Uses) != 2 ||
		d.Uses[0] != (permissions.Use{Path: codexDir, Why: "Codex home", Harness: "Codex"}) || d.Uses[1] != (permissions.Use{Path: claudeDir, Why: "Claude config", Harness: "Claude Code"}) {
		t.Fatalf("documents: %+v", d)
	}
	if st.Integrations[0].State != "absent" || len(f.read) != 0 {
		t.Fatalf("codex %+v, folder reads %v", st.Integrations[0], f.read)
	}
}

// A relative Claude Code configuration root (CLAUDE_CONFIG_DIR=Documents/claude
// with the daemon in HOME) is the folder use it resolves to: Documents is
// used, not checked, with the Claude config listed.
func TestRelativeClaudeConfigIsAFolderUse(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CODEX_HOME", filepath.Join(user, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("Documents", "claude"))
	t.Setenv("PATH", t.TempDir()) // no claude: absent
	t.Chdir(user)
	store, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	e := &env{plugins: harnesses, dir: t.TempDir(), version: "test-version"}
	f := &recordFS{}
	svc := service.New(store, host.ProfilesConfig(harnesses, nil), harnesses)
	svc.SetSetup(service.SetupOptions{Integrations: e.setupProbes(), Folders: f, Home: user})
	st, err := svc.Setup(context.Background(), service.Owner, service.SetupRequest{})
	if err != nil {
		t.Fatal(err)
	}
	d := st.Permissions.Folders[1]
	want := permissions.Use{Path: filepath.Join(user, "Documents", "claude"), Why: "Claude config", Harness: "Claude Code"}
	if d.Name != "Documents" || d.State != permissions.NotChecked || len(d.Uses) != 1 || d.Uses[0] != want || len(f.read) != 0 {
		t.Fatalf("documents: %+v, folder reads %v", d, f.read)
	}
	if got := os.Getenv("CLAUDE_CONFIG_DIR"); got != filepath.Join("Documents", "claude") {
		t.Fatalf("the environment changed: %q", got)
	}
}

func TestShowUsage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	st := service.Status{Usage: []service.UsageView{
		{Provider: "codex", Supported: true, Source: "app-server", ObservedAt: "2026-10-10T11:58:00Z", Plan: "pro", Reached: "rate_limit_reached",
			Credits: &harness.UsageCredits{HasCredits: true, Balance: "12.50"}, Error: "the shared Codex app-server does not answer",
			Windows: []service.UsageWindowView{
				{UsageWindow: harness.UsageWindow{ID: "codex.primary", Label: "5h", UsedPercent: 42, ResetsAt: "2026-10-10T15:05:00Z"}},
				{UsageWindow: harness.UsageWindow{ID: "codex.secondary", Label: "week", UsedPercent: 91, ResetsAt: "2026-10-10T11:00:00Z"}, Reset: true}}},
		{Provider: "codex", Account: "/homes/b", Supported: true, Error: "Codex is signed out. Run `codex login`.", Windows: []service.UsageWindowView{}},
		{Provider: "codex", Account: "/homes/c", Supported: true, Source: "app-server", ObservedAt: "2026-10-10T11:00:00Z", Stale: true, Windows: []service.UsageWindowView{}},
		{Provider: "claude"},
		{Provider: "claude", Account: "/cfg/w", Supported: true, Error: service.NoUsageReading + ": no Claude session reported usage", Windows: []service.UsageWindowView{}}},
		Limits: []service.LimitView{{Provider: "codex", Kind: "usage", Scope: "account", State: "active", SeenAt: "2026-10-10T11:50:00Z", ResetsAt: "2026-10-10T15:05:00Z"}}}
	var b strings.Builder
	showUsage(&b, st, now)
	out := b.String()
	for _, want := range []string{
		"codex     default   5h      42%",
		"15:05",
		"week    reset",
		"app-server  2m",
		"/homes/b  -       no reading yet",
		"codex /homes/b: Codex is signed out. Run `codex login`.",
		"no subscription windows",
		"1h (stale)",
		"claude    -         -       not supported",
		"claude /cfg/w: no Claude session reported usage\n",
		"codex default: plan pro; credits 12.50; held: rate_limit_reached; the last read failed: the shared Codex app-server does not answer",
		"limits seen by Cuejack\ncodex usage (active); seen 2026-10-10T11:50:00Z; resets 2026-10-10T15:05:00Z",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("want %q in\n%s", want, out)
		}
	}
}

func TestShowUsageNextRead(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	win := []service.UsageWindowView{{UsageWindow: harness.UsageWindow{ID: "w", Label: "week", UsedPercent: 3, ResetsAt: "2026-11-30T00:00:00Z"}}}
	for name, c := range map[string]struct {
		v          service.UsageView
		want, none string
	}{
		"backoff": {service.UsageView{Error: "agy /usage exited 1 and printed nothing", RetryAt: "2026-11-23T12:02:00Z"},
			"the last read failed: agy /usage exited 1 and printed nothing; a read can start again at 12:02, when usage is asked for", "stopped"},
	} {
		v := c.v
		v.Provider, v.Supported, v.Source, v.ObservedAt, v.Windows = "antigravity", true, "agy-usage", "2026-11-23T11:30:00Z", win
		var b strings.Builder
		showUsage(&b, service.Status{Usage: []service.UsageView{v}}, now)
		if out := b.String(); !strings.Contains(out, c.want) || strings.Contains(out, c.none) {
			t.Errorf("%s: want %q, not %q, in\n%s", name, c.want, c.none, out)
		}
	}
}

// A grouped window names its group, and an epoch reset time
// (a source's "no reset time") prints as "-".
func TestShowUsageGroupsAndNoResetTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	v := service.UsageView{Provider: "antigravity", Supported: true, Source: "agy-usage", ObservedAt: "2026-12-04T11:49:00Z",
		Windows: []service.UsageWindowView{
			{UsageWindow: harness.UsageWindow{ID: "g.week", Label: "week", Group: "Gemini Models", UsedPercent: 35, ResetsAt: "2026-12-08T20:18:00Z"}},
			{UsageWindow: harness.UsageWindow{ID: "c.week", Label: "week", Group: "Claude and GPT models", Unused: true, ResetsAt: "1970-01-01T00:00:00Z"}, Reset: true}}}
	var b strings.Builder
	showUsage(&b, service.Status{Usage: []service.UsageView{v}}, now)
	out := b.String()
	for _, want := range []string{"Gemini Models · week", "Tue 8 Dec 20:18", "Claude and GPT models · week  reset  -"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "1970") || strings.Contains(out, "1 Jan") {
		t.Errorf("the epoch printed as a date:\n%s", out)
	}
}

func TestApprovalListShowsDetail(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		`{"title":"Run command","detail":"command: go test ./acme/..."}`: "command: go test ./acme/...",
		`{"title":"Run command","detail":"command: go test\ncwd: /w"}`:   "command: go test · cwd: /w",
		`{"title":"Run command"}`: "Run command",
	} {
		if got := title(json.RawMessage(raw)); got != want {
			t.Errorf("title(%s) = %q, want %q", raw, got, want)
		}
	}
}

// The text form of the session view names, for a retired session, the
// session that serves its role now with the role's handle and name: in a
// chain A -> B -> C both A and B name C, never B with C's handle.
func TestSessionViewTextNamesTheSuccessor(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	sessionViewText(&b, service.SessionView{Sessions: []service.SessionEntry{
		{SessionID: "a-id", Harness: "claude", Handle: "claude-cli-1", Name: "alpha orch", State: "active", Binding: "retired", Successor: "b-id", ServedBy: "c-id"},
		{SessionID: "b-id", Harness: "claude", Handle: "claude-cli-1", Name: "alpha orch", State: "active", Binding: "retired", Successor: "c-id", ServedBy: "c-id"},
		{SessionID: "c-id", Harness: "claude", Handle: "claude-cli-1", Name: "alpha orch", State: "active", Binding: "bound"},
		{SessionID: "plain-id", Harness: "claude", Handle: "claude-cli-2", State: "active", Binding: "retired", Successor: "next-id", ServedBy: "next-id"},
		{SessionID: "own-id", Harness: "claude", Handle: "claude-cli-3", State: "active"},
	}})
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 6 || !strings.HasSuffix(lines[0], "BINDING") {
		t.Fatalf("view:\n%s", b.String())
	}
	for i, want := range []string{
		"retired, role served by c-id (claude-cli-1, alpha orch)",
		"retired, role served by c-id (claude-cli-1, alpha orch)",
		"bound",
		"retired, role served by next-id (claude-cli-2)",
		"-",
	} {
		if !strings.HasSuffix(lines[i+1], want) {
			t.Errorf("line %d = %q, want the suffix %q", i+1, lines[i+1], want)
		}
	}
	if strings.Contains(b.String(), "b-id (") {
		t.Errorf("an intermediate successor is paired with the role's handle:\n%s", b.String())
	}
}

func TestClosedHarnessSessionLines(t *testing.T) {
	t.Parallel()
	no, yes := false, true
	for _, c := range []struct {
		h    service.HarnessSession
		want string
	}{
		{service.HarnessSession{Keep: &no, Cleanup: task.CleanupDeleted}, "deleted at close"},
		// A delete that left harness files says so.
		{service.HarnessSession{Keep: &no, Cleanup: task.CleanupDeleted, Detail: "child conversations stay"}, "deleted at close: child conversations stay"},
		{service.HarnessSession{Keep: &no, Cleanup: task.CleanupPending, Detail: host.KeptDeferred}, "pending: the delete runs in the background"},
		{service.HarnessSession{Keep: &no, Cleanup: task.CleanupKept, Detail: host.KeptNoSession}, "kept: no harness session was created"},
		{service.HarnessSession{Keep: &no, Cleanup: task.CleanupPending, Detail: host.KeptHarnessError}, "pending: the delete runs in the background"},
		{service.HarnessSession{Keep: &no, Cleanup: task.CleanupKept, Detail: host.KeptDeferred}, "kept: " + host.KeptDeferred},
		{service.HarnessSession{Keep: &yes}, "pending: kept as the context asks"},
		{service.HarnessSession{Keep: &no}, "pending: the delete runs in the background"},
	} {
		if got := closedHarnessSession(c.h); got != c.want {
			t.Errorf("%+v: %q, want %q", c.h, got, c.want)
		}
	}
	deferred := service.HarnessSession{Keep: &no, Cleanup: task.CleanupPending, Detail: host.KeptDeferred}
	if got := harnessSession(deferred); got != "pending: the delete runs in the background" {
		t.Errorf("task show of a deferred delete: %q", got)
	}
}

func TestPurgeLines(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		r                      service.PurgeSession
		failure, outcome, line string
	}{
		{service.PurgeSession{SessionID: "ses_a", Cleanup: task.CleanupDeleted}, "", "deleted", ""},
		{service.PurgeSession{SessionID: "ses_b", Cleanup: task.CleanupDeleted, Detail: "child conversations stay: agy's index could not be read"}, "",
			"deleted", "ses_b deleted: child conversations stay: agy's index could not be read"},
		{service.PurgeSession{SessionID: "ses_c", Cleanup: task.CleanupKept, Detail: "no harness session was created"}, "", "kept", "ses_c kept: no harness session was created"},
		{service.PurgeSession{SessionID: "ses_d"}, "the daemon is gone", "failed", "ses_d failed: the daemon is gone"},
	} {
		if outcome, line := purgeLine(c.r, c.failure); outcome != c.outcome || line != c.line {
			t.Errorf("%+v: %q %q, want %q %q", c.r, outcome, line, c.outcome, c.line)
		}
	}
}

func TestSetupReportsStaleLoadedClaudePayload(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, err := os.MkdirTemp("/tmp", "cj-loaded-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	bin := t.TempDir()
	fake := filepath.Join(bin, "claude")
	if err := os.WriteFile(filepath.Join(bin, "version"), []byte("2.1.316 (Claude Code)"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fake, []byte(fakeClaudeInstallScript(bin)), 0700); err != nil {
		t.Fatal(err)
	}
	command, _ := os.Executable()
	out, _, err := run(state, "integrate", "claude", "--claude", fake, "--command", command)
	if err != nil || !strings.Contains(out, "Source current: yes. Loaded current: yes.") || !strings.Contains(out, "Reload or resume") {
		t.Fatal(out, err)
	}
	cache := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "read-from"), []byte(cache), 0600); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(state, "integrate", "status", "--client", "claude", "--claude", fake, "--command", command, "--json")
	var status integrationStatus
	if err != nil || json.Unmarshal([]byte(out), &status) != nil || !status.Claude.SourceCurrent || status.Claude.LoadedCurrent || status.Claude.Current {
		t.Fatal(out, err)
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	e := &env{plugins: harnesses, dir: state}
	integration := claude.Plugin{}.SetupRead(t.Context(), e.integrationEnv(claude.Name, nil))
	facts := map[string]string{}
	for _, f := range integration.Facts {
		facts[f.Label] = f.Value
	}
	if integration.State != "outdated" || facts["source current"] != "true" || facts["loaded current"] != "false" || facts["loaded from"] != cache {
		t.Fatal(integration)
	}
}

func quotedNames(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = strconv.Quote(n)
	}
	return strings.Join(q, ", ")
}

func TestPluginCredentials(t *testing.T) {
	t.Parallel()
	shared := []string{"AWS_BEARER_TOKEN_BEDROCK", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"}
	cases := map[string]struct{ foreign, own []string }{
		codex.Name: {[]string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_FOUNDRY_API_KEY", "AZURE_CLIENT_SECRET"}, append([]string{"OPENAI_API_KEY", "CODEX_ACCESS_TOKEN"}, shared...)},
		"claude":   {[]string{"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}, append([]string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}, shared...)},
		"":         {append([]string{"OPENAI_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}, shared...), nil},
	}
	for name, c := range cases {
		got := harnesses.ForeignCredentials(name)
		for _, v := range c.foreign {
			if !slices.Contains(got, v) {
				t.Errorf("%q keeps %s", name, v)
			}
		}
		for _, v := range c.own {
			if slices.Contains(got, v) {
				t.Errorf("%q loses its own %s", name, v)
			}
		}
	}
}

func TestIntegrateShellEnvConflicts(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(user, ".claude"))
	state, err := os.MkdirTemp("/tmp", "cj-shenv-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	home := t.TempDir()
	config := filepath.Join(home, "config.toml")
	t.Setenv("CODEX_HOME", home)
	const value = "synthetic-value-7f3a"
	owner := "[shell_environment_policy.set]\nCLAUDE_CODE_OAUTH_TOKEN = \"" + value + "\"\n"
	if err := os.WriteFile(config, []byte(owner), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"integrate", "codex", "--command", "/opt/bin/cuejack"}
	for i, step := range [][]string{args, args, {"integrate", "status", "--client", "codex", "--command", "/opt/bin/cuejack"}} {
		out, _, err := run(state, step...)
		if err != nil || !strings.Contains(out, "Conflict: [shell_environment_policy] set gives every Codex shell command CLAUDE_CODE_OAUTH_TOKEN") ||
			strings.Contains(out, "do not get the credentials") || strings.Contains(out, value) {
			t.Fatalf("step %d: %v\n%s", i, err, out)
		}
	}
	out, _, err := run(state, append(slices.Clone(args), "--json")...)
	var got struct {
		ShellEnv shellEnvCheck `json:"shellEnv"`
	}
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.ShellEnv.State != "overridden" ||
		!slices.Equal(got.ShellEnv.Overridden, []string{"CLAUDE_CODE_OAUTH_TOKEN"}) || strings.Contains(out, value) {
		t.Fatalf("json: %v %s", err, out)
	}
	if b, _ := os.ReadFile(config); !strings.HasPrefix(string(b), owner) {
		t.Fatalf("the owner's set changed:\n%s", b)
	}

	filters := "[shell_environment_policy.filters]\nFOO = \"exclude\"\n"
	if err := os.WriteFile(config, []byte(filters), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(state, append(slices.Clone(args), "--dry-run")...)
	if err != nil || !strings.Contains(out, "shell environment: not changed:") || !strings.Contains(out, "one exclude filter each") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
}

// Also routing words with shell characters, which are quoted.
func TestNextCommand(t *testing.T) {
	t.Parallel()
	if got := shellWord("/tmp/a b/it's"); got != `'/tmp/a b/it'\''s'` {
		t.Fatal(got)
	}
	if got := shellWord("claude:abc-1"); got != "claude:abc-1" {
		t.Fatal(got)
	}
	for _, c := range []struct {
		next delivery.Action
		want string
	}{
		{delivery.Continue("ctx_1", "tsk_1"), "task delegate --context ctx_1 --ref tsk_1 --brief TEXT"},
		{delivery.Action{Tool: "delegate", Arguments: delivery.ActionArgs{ReferenceTaskIDs: []string{"tsk_1"}}}, "task delegate --profile PROFILE --ref tsk_1 --brief TEXT"},
		{delivery.Action{Tool: "send", Arguments: delivery.ActionArgs{To: "task_" + strings.Repeat("a", 32)}}, "task message --task task_" + strings.Repeat("a", 32) + " --text TEXT"},
		{delivery.Action{Tool: "agents"}, "agent list --scope machine"},
		{delivery.Action{Tool: "send", Arguments: delivery.ActionArgs{To: "x"}}, ""},
	} {
		if got := nextCommand(c.next); got != c.want {
			t.Errorf("%+v: %q, want %q", c.next, got, c.want)
		}
	}
}

func TestDelegatePrintsCutReferences(t *testing.T) {
	t.Parallel()
	var none strings.Builder
	referenceCuts(&none, service.Task{})
	if none.Len() != 0 {
		t.Fatal(none.String())
	}
	var b strings.Builder
	referenceCuts(&b, service.Task{ReferenceCuts: []service.ReferenceCut{{TaskID: "task_r", Bytes: 20000, Sent: 16300}}, ReferencesWaiting: []string{"task_w"}})
	want := "references task_r: its report has 20000 bytes; the brief carries the first 16300\n" +
		"references No report yet from task_w: its cut is not known, and the shares named here can get smaller when it comes\n" +
		"To give the executor more of a cut report, send that part with cuejack task message.\n"
	if b.String() != want {
		t.Fatal(b.String())
	}
	var repeat strings.Builder
	referenceCuts(&repeat, service.Task{ReferenceCutsNotRepeated: true})
	if repeat.String() != "references A repeat does not name the cut references; the first answer did\n" {
		t.Fatal(repeat.String())
	}
}

func TestAcceptCloseHelpNamesTheCleanup(t *testing.T) {
	t.Parallel()
	out, stderr, _ := run(t.TempDir(), "task", "accept", "--help")
	if help := out + stderr; !strings.Contains(help, "worktree") || !strings.Contains(help, "ignored files") {
		t.Fatalf("help = %s", help)
	}
}

// provider show names a model that only the last session offered, with its
// time; its efforts are unknown unless it was the session's model.
func TestProviderShowsSessionModels(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	showProvider(&out, service.ProviderView{Name: "codex", Available: true, Adapter: service.AdapterCatalog{
		Source: service.SourceAdapter, ProbedAt: "2026-12-12T10:00:00Z",
		Models: []service.ModelView{
			{CatalogModel: harness.CatalogModel{ID: "a", Description: "probed", Efforts: []string{}}},
			{CatalogModel: harness.CatalogModel{ID: "b", Name: "Model b"}, Source: service.SourceSession, OfferedAt: "2026-12-12T11:00:00Z"},
		}, SessionModelsLeftOut: 3}})
	s := out.String()
	if !strings.Contains(s, "probed; efforts none") || strings.Contains(s, "probed; from") ||
		!strings.Contains(s, "from the last session at 2026-12-12T11:00:00Z; Model b; efforts unknown") ||
		!strings.Contains(s, "3 more that the last session offered") {
		t.Fatalf("provider show:\n%s", s)
	}
}
