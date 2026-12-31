package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// scheduleDaemon starts a daemon with the session claude:s1 on its roster, and
// gives its directory, an agent client, that session's handle and a runner of
// commands that checks for a text in their output.
func scheduleDaemon(t *testing.T) (string, *local.Client, string, func(want string, args ...string) string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	dir, err := os.MkdirTemp("/tmp", "cj-sch-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"--state-dir", dir, "daemon", "serve"}, io.Discard, io.Discard, "test-version")
	}()
	t.Cleanup(func() { cancel(); <-done })
	agent := local.NewClient(dir, service.Agent)
	t.Cleanup(agent.Close)
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := agent.Health(ctx); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon did not start")
		}
	}
	if _, err := agent.RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:s1", Waiter: "w1", Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	// A session that ran a turn is listed.
	var observed service.Observed
	if err := agent.Call(ctx, "POST", "/v1/agents/observe", service.ObserveRequest{Originator: "claude:s1", Waiter: "w1", Seq: 1,
		Activity: json.RawMessage(`{"state":"idle","turnId":"t0"}`)}, &observed); err != nil {
		t.Fatal(err)
	}
	list, err := agent.Agents(ctx, service.AgentsRequest{Originator: "claude:s1", Scope: service.ScopeMachine})
	if err != nil || len(list.Agents) == 0 {
		t.Fatal(list, err)
	}
	handle := list.Agents[0].Handle
	run := func(want string, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		err := Run(ctx, append([]string{"--state-dir", dir}, args...), &out, &errOut, "test-version")
		text := out.String() + errOut.String()
		if err != nil {
			text += "error: " + err.Error()
		}
		if !strings.Contains(text, want) {
			t.Fatalf("cuejack %s:\n%s\nwant %q", strings.Join(args, " "), text, want)
		}
		return text
	}
	return dir, agent, handle, run
}

func TestScheduleCommandsThroughTheDaemon(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, agent, handle, run := scheduleDaemon(t)
	run("schedule beat", "schedule", "create", "beat", "--agent", handle, "--text", "check the build", "--every", "1h", "--tz", "UTC")
	run("set by the owner", "schedule", "show", "beat")
	run("schedule mine", "schedule", "create", "mine", "--originator", "claude:s1", "--agent", handle, "--text", "hi", "--cron", "0 9 * * 1-5")
	out := run("mine", "schedule", "list", "--originator", "claude:s1")
	if strings.Contains(out, "beat") {
		t.Fatal("an agent listed the owner's schedule:\n" + out)
	}
	run("acting as originator claude:s1", "schedule", "list", "--originator", "claude:s1")
	if out := run("beat", "schedule", "list"); !strings.Contains(out, "sch_") || !strings.Contains(out, "acting as the owner") {
		t.Fatal("the list has no id, or does not say whose it is:\n" + out)
	}
	run("once at", "schedule", "create", "later", "--agent", handle, "--text", "x", "--at", "+2h")
	run("+2h", "schedule", "create", "bad-time", "--agent", handle, "--text", "x", "--at", "2h")
	run("paused", "schedule", "pause", "beat")
	run("active", "schedule", "resume", "beat")
	run("every 2h", "schedule", "edit", "beat", "--every", "2h")
	run("run 1:", "schedule", "run", "beat")
	run("The run was not started: the session has not read the last message.", "schedule", "run", "beat")
	run("Schedules run on this machine only.", "schedule", "create", "far", "--agent", handle, "--text", "x", "--every", "1h", "--machine", "mini")
	run("the task flags", "schedule", "create", "bad", "--agent", handle, "--text", "x", "--every", "1h", "--cwd", dir)
	show := run("route claude:s1", "schedule", "show", "mine", "--originator", "claude:s1")
	id := strings.Fields(show)[2]
	run("it can be used only after that session registered", "schedule", "claim", id, "--originator", "claude:s2")
	if _, err := agent.RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:s2", Waiter: "w2", Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	run("route claude:s2", "schedule", "claim", id, "--originator", "claude:s2")
	run("ended (deleted)", "schedule", "delete", "beat")
	run("Usage: cuejack schedule create [NAME] [FLAGS]", "schedule", "create", "--help")
}

// Without a daemon the session of the shell cannot be read: that is an error,
// never the owner. t.Setenv: not parallel.
func TestScheduleOfASessionNeedsTheDaemon(t *testing.T) {
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	var out bytes.Buffer
	err := Run(context.Background(), []string{"--state-dir", t.TempDir(), "schedule", "list"}, &out, &out, "test-version")
	if err == nil || !strings.Contains(err.Error(), "/v1/caller") {
		t.Fatal(err, out.String())
	}
	// The verb's own checks come first, with no request.
	err = Run(context.Background(), []string{"--state-dir", t.TempDir(), "schedule", "show"}, &out, &out, "test-version")
	if err == nil || err.Error() != "--name is required" {
		t.Fatal(err)
	}
}

func TestRoutineFlags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		err := Run(ctx, append([]string{"--state-dir", dir}, args...), &out, &errOut, "test-version")
		text := out.String() + errOut.String()
		if err != nil {
			text += "error: " + err.Error()
		}
		return text
	}
	if out := run("task", "delegate", "--originator", "me", "--profile", "p", "--cwd", dir, "--brief", "b", "--until", "2026-10-27T09:00"); !strings.Contains(out,
		"--tz, --until, --max-runs and --grace go with --every or --cron") {
		t.Fatal(out)
	}
	if out := run("task", "delegate", "--help"); !strings.Contains(out, "-every") || !strings.Contains(out, "-max-runs") {
		t.Fatal(out)
	}
	if out := run("schedule", "create", "--help"); !strings.Contains(out, "-routine") {
		t.Fatal(out)
	}
	line := routineLine(service.RoutineView{ScheduleID: "sch_1", Name: "mail", Cadence: "every 1h", State: "active", NextRun: "2026-10-26T15:00:00Z",
		Runs: 2, MaxRuns: 8})
	if !strings.HasPrefix(line, "'mail' (sch_1)  every 1h  active  next run ") || !strings.HasSuffix(line, "runs 2 of 8") {
		t.Fatal(line)
	}
}

// In a shell of a session the schedule verbs act for that session. t.Setenv:
// not parallel.
func TestScheduleActsForTheSessionOfItsShell(t *testing.T) {
	_, agent, handle, run := scheduleDaemon(t)
	create := func(name string, more ...string) []string {
		return append([]string{"schedule", "create", name, "--text", "x", "--every", "1h"}, more...)
	}
	run("set by the owner", create("day", "--agent", handle)...)
	run("set by the owner", create("owners", "--agent", handle)...)
	run("Give exactly one target", create("none")...)

	// Without a target create sends to that session.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")
	if out := run("route claude:s1", create("day")...); !strings.Contains(out, "acting as session "+handle) || !strings.Contains(out, "target session "+handle) {
		t.Fatal(out)
	}
	if out := run("day", "schedule", "list"); strings.Contains(out, "owners") {
		t.Fatal("a session listed the owner's schedule:\n" + out)
	}
	if out := run("No schedule of yours", "schedule", "delete", "owners"); !strings.Contains(out, "acting as session "+handle) {
		t.Fatal("a refusal does not say for whom:\n" + out)
	}
	run("acting as the owner, on every originator's schedules", "schedule", "show", "owners", "--owner")
	run("acting as the owner\n", "schedule", "list", "--owner", "--originator", "claude:s1")
	if out := run(`"route": "claude:s1"`, "schedule", "show", "day", "--json"); strings.Contains(out, "acting") {
		t.Fatal("JSON output with a line of text:\n" + out)
	}
	// A flag that is given but empty is never this session.
	run("Give exactly one target", create("ping", "--task", "")...)
	run("Give exactly one target", create("ping", "--agent", "")...)
	run("target session "+handle, create("one", "--owner", "--agent", handle, "--task", "")...)
	run("--originator is empty", create("ping", "--originator", "")...)
	for _, who := range [][]string{{"--owner"}, {"--originator", "claude:s1"}} {
		run("Give exactly one target", create("ping", who...)...)
	}

	// A session that Cuejack does not know keeps the owner's socket.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s9\nx")
	run("schedules; Cuejack does not know the session of this shell, claude:s9 x\n", "schedule", "list")

	// Two harnesses' sessions: nothing says which one runs the command.
	t.Setenv("CODEX_THREAD_ID", "t1")
	run("more than one session: claude:s9 x, codex:t1;", "schedule", "list")
	run("owners", "schedule", "list", "--owner")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "s1")

	// An executor's shell is nobody by default, whatever it inherited; other
	// commands stay as they are.
	t.Setenv(harness.EnvRole, harness.RoleExecutor)
	for _, args := range [][]string{create("nested"), {"schedule", "list"}, {"schedule", "delete", "day"}, {"schedule", "claim", "day"}} {
		run("this shell is in an executor session of Cuejack", args...)
	}
	run("schedule owners", "schedule", "show", "owners", "--owner")
	if out := run("", "task", "list"); strings.Contains(out, "error") || strings.Contains(out, "acting") {
		t.Fatal(out)
	}
	t.Setenv(harness.EnvRole, "")

	// The shell outlives its session: neither the owner nor that session.
	if _, err := agent.ReleaseWaiter(context.Background(), service.WaiterRequest{Originator: "claude:s1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	run("ended; give --owner or --originator", "schedule", "delete", "day")
	if out := run("day", "schedule", "list", "--owner"); strings.Count(out, "  active") != 4 {
		t.Fatal("a schedule ended:\n" + out)
	}
}
