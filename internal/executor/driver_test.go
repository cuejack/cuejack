package executor_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The whole path: delegate, a host and adapter start, the prompt carries the
// task id and attempt fence, task_done reaches the host through the bridge,
// and the report becomes the result and a notice.
func TestDelegateReportEndToEnd(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report please")
	d := e.wait(tk, "completed", state(task.Completed))
	r := d.Report
	if r == nil || r.Outcome != "succeeded" || r.Summary != "fake report" || r.Branch != "fake/branch" || len(r.Commits) != 1 || r.Source != "executor" {
		t.Fatalf("report = %+v", r)
	}
	if e.prompts("Cuejack task: "+tk.ID) != 1 || e.prompts("Cuejack attempt: "+d.AttemptID) != 1 {
		t.Fatal("the prompt does not name the task and attempt exactly once")
	}
	n := e.notices()
	if kinds(n) != "result" || n[0].Summary != "fake report" {
		t.Fatalf("notices = %s", kinds(n))
	}
	// The adapter's initialize answer, journaled by the host, is the profile's
	// discovered capabilities.
	if cat, err := e.svc.Providers(e.ctx, service.Agent); err != nil || len(cat.Profiles) != 1 || !strings.Contains(string(cat.Profiles[0].Capabilities), "loadSession") || !cat.Profiles[0].Available {
		t.Fatalf("profiles = %+v %v", cat, err)
	}
	if _, err := e.svc.Accept(e.ctx, service.Agent, tk.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	// Closing the context closes the host, which then exits.
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(tk)
	if count(e.hostDir(tk), host.RecClosed) != 1 {
		t.Fatal("the host did not journal close")
	}
}

func TestTypedReportEndToEnd(t *testing.T) {
	e := newEnv(t)
	out, err := exec.Command("git", "-C", e.work, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	tk := e.delegate("fake:typed-report=NOGO head=" + head)
	d := e.wait(tk, "completed", state(task.Completed))
	b, _ := os.ReadFile(filepath.Join(e.agent, "reports.log"))
	if !strings.Contains(string(b), "report rejected: verdict must be GO or NOGO. Fix it and call task_done again") {
		t.Fatalf("reports.log:\n%s", b)
	}
	r := d.Report
	if r == nil || r.Verdict != "NOGO" || r.Head != head || r.HeadUnverified != "" || len(r.Findings) != 1 || r.Findings[0].ID != "F1" || r.Findings[0].Cause != "unknown is not no" || r.Findings[0].Fix != "keep unknown" ||
		len(r.Run) != 1 || len(r.NotRun) != 1 || r.NotRun[0].Reason != "no shared state" {
		t.Fatalf("report = %+v", r)
	}
	n := e.notices()
	if kinds(n) != "result" || n[0].Verdict != "NOGO" || n[0].Head != head || n[0].HeadUnverified != "" {
		t.Fatalf("notices = %+v", n)
	}
	fix := e.delegate("fake:report fix", func(in *service.DelegateRequest) { in.ReferenceTaskIDs = []string{tk.ID} })
	e.wait(fix, "completed", state(task.Completed))
	quoted := func(s string) string { return strings.Trim(strconv.Quote(s), `"`) }
	want := "~~~\nVerdict: NOGO\nHead: " + head + "\nFindings:\n- F1 P2 a.go:1: empty input Cause: unknown is not no Fix: keep unknown\nfake review\n" +
		"Run:\n- make check: pass\nNot run:\n- make race: no shared state"
	if e.prompts(quoted(want)) != 1 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("prompts:\n%s", b)
	}
}

func TestFabricatedHeadIsMarkedNotVerified(t *testing.T) {
	e := newEnv(t)
	const head = "0123456789abcdef0123456789abcdef01234567"
	tk := e.delegate("fake:typed-report=GO head=" + head)
	d := e.wait(tk, "completed", state(task.Completed))
	const why = "not a commit in the repository of the work tree"
	// The fake agent logs the bridge's answer after the report is in.
	e.eventually("the head refusal, then the not verified answer", func() bool {
		b, _ := os.ReadFile(filepath.Join(e.agent, "reports.log"))
		refused := strings.Index(string(b), "head "+head+" is not a commit in this repository. Run git rev-parse HEAD")
		return refused >= 0 && strings.Index(string(b), "Its head is not verified: "+why) > refused
	})
	if r := d.Report; r == nil || r.Verdict != "GO" || r.Head != head || r.HeadUnverified != why {
		t.Fatalf("report = %+v", r)
	}
	if n := e.notices(); kinds(n) != "result" || n[0].Head != head || n[0].HeadUnverified != why {
		t.Fatalf("notices = %+v", n)
	}
	fix := e.delegate("fake:report fix", func(in *service.DelegateRequest) { in.ReferenceTaskIDs = []string{tk.ID} })
	e.wait(fix, "completed", state(task.Completed))
	if e.prompts(`Head: `+head+` (not verified: `+why+`)`) != 1 {
		t.Fatal("the referencing brief does not mark the head")
	}
}

func TestSecondInvalidTypedReportCompletesTheTask(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:typed-invalid-twice")
	d := e.wait(tk, "completed", state(task.Completed))
	// The host journals the report before it answers the bridge, and the
	// fake logs the answer after it: wait for the second line.
	log := func() string { b, _ := os.ReadFile(filepath.Join(e.agent, "reports.log")); return string(b) }
	e.eventually("the second answer logged", func() bool { return strings.Count(log(), "\n") >= 2 })
	b := log()
	if !strings.Contains(b, "A second invalid call is recorded without the typed fields") ||
		!strings.Contains(b, "without the typed fields (verdict must be GO or NOGO): they are unknown") {
		t.Fatalf("reports.log:\n%s", b)
	}
	if r := d.Report; r == nil || r.Summary != "fake review" || r.Verdict != "" || r.Head != "" {
		t.Fatalf("report = %+v", r)
	}
	if n := e.notices(); kinds(n) != "result" || n[0].Verdict != "" {
		t.Fatalf("notices = %+v", n)
	}
}

// The full transcript of a turn comes from its host journal: the prompt
// without the attempt footer, thinking, a message streamed in parts,
// the plan, and the tool call with its input and its output verbatim (the
// renderer, not the ledger, makes it terminal-safe), then the report.
//
// The host flushes buffered message text on a 200 ms tick, so how many
// entries a streamed message becomes depends on timing (both parts within
// one tick make one entry, as seen under -race): the order of
// kinds is fixed, a message is one or more consecutive entries, and every
// entry after its first continues it.
func TestTranscriptFromJournal(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:transcript fake:report please")
	e.wait(tk, "completed", state(task.Completed))
	page, err := e.svc.Watch(e.ctx, service.Agent, service.WatchRequest{Originator: "orig", TaskID: tk.ID, Full: true})
	if err != nil || page.Snapshot == nil {
		t.Fatal(err)
	}
	var kinds []string
	var command, input, output, text, prompt string
	for _, l := range page.Snapshot.Lines {
		en := l.Entry
		if n := len(kinds); en.Kind == "message" && n > 0 && kinds[n-1] == "message" {
			if !en.Cont {
				t.Fatalf("a later part of a streamed message is not a continuation: %+v", en)
			}
		} else {
			kinds = append(kinds, en.Kind)
		}
		switch en.Kind {
		case "turn":
			prompt = en.Text
		case "message":
			text += en.Text
		case "tool":
			command += en.Tool.Command
			input += en.Tool.Input
			output += en.Tool.Output
		}
	}
	got := strings.Join(kinds, " ")
	if !strings.HasPrefix(got, "turn thought message plan tool tool") || !strings.Contains(got, "report") {
		t.Fatalf("entry kinds = %s", got)
	}
	if !strings.Contains(prompt, "fake:transcript fake:report please") || strings.Contains(prompt, "Cuejack attempt") || !strings.HasPrefix(text, "Running the tests now.\nThen I report.") ||
		command != "go test ./..." || input != "timeout: 60" || !strings.Contains(output, "\x1b]0;pwned\x07") {
		t.Fatalf("prompt %q, text %q, command %q, input %q, output %q", prompt, text, command, input, output)
	}
}

// A backlog the host journaled while the daemon was down, larger
// than one link frame when read as one page (400 tool calls of 8 KiB of
// control characters, six bytes each in JSON), is imported on reconnect page
// by page, every record, and the task's report lands. The agent starts the
// backlog only once the prompt is journaled and the daemon is down.
func TestOfflineBacklogImportsInPages(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:bigcalls=400 fake:report backlog")
	dir := e.hostDir(tk)
	// The backlog is written and imported in steps: a wait fails only when
	// step (the journal's size, the import cursor) has not moved for
	// stepLimit. Under -race at load 40, 356 of the 400 calls were
	// journaled after 60 s.
	until := func(what string, step func() int64, ok func() bool) {
		t.Helper()
		last, since := step(), time.Now()
		for !ok() {
			if now := step(); now != last {
				last, since = now, time.Now()
			}
			if time.Since(since) > stepLimit {
				e.stall(dir, "no step for %v waiting for %s", stepLimit, what)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	journalSize := func() int64 {
		info, err := os.Stat(filepath.Join(dir, host.JournalFile))
		if err != nil {
			return 0
		}
		return info.Size()
	}
	// The prompt intent is durable before the prompt reaches the agent, and
	// the host sends it whether or not the daemon is up.
	until("the prompt intent", journalSize, func() bool { return count(dir, host.RecPromptIntent) == 1 })
	e.shutdown()
	if err := os.WriteFile(filepath.Join(e.agent, "bigcalls.start"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The whole journal is parsed only when it grew, so polling does not
	// compete with the host for the CPU.
	parsed := int64(-1)
	until("the turn's end", journalSize, func() bool {
		if size := journalSize(); size != parsed {
			parsed = size
			return count(dir, host.RecTurnEnd) == 1
		}
		return false
	})
	if info, err := os.Stat(filepath.Join(dir, host.JournalFile)); err != nil || info.Size() < acp.MaxFrame {
		t.Fatalf("the backlog is not larger than a frame: %v %v", info.Size(), err)
	}
	var end int64
	for _, r := range records(dir) {
		if r.Type == host.RecTurnEnd {
			end = r.Seq
		}
	}
	e.daemon()
	c, _ := e.store.Context(e.ctx, tk.ContextID)
	cursor := func() int64 {
		ses, _ := e.store.Session(e.ctx, c.SessionID)
		return ses.JournalCursor
	}
	until("the import", cursor, func() bool { return cursor() >= end })
	if d := e.task(tk.ID); d.State != task.Completed {
		t.Fatalf("task = %s", d.State)
	}
}

// 18 parallel permission requests of about 950 KB each
// pass through the daemon. The driver's hello stays small, the list carries
// sizes, each approval its whole body, and a decision and a cancel reach the
// host. A journal page carries about four of these approvals, and under
// -race on a loaded machine one page takes seconds to import, so the wait
// fails when no approval arrives for a step.
func TestManyLargeApprovalsFlow(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:permits=18:950000")
	var page service.ApprovalPage
	seen, since := 0, time.Now()
	for len(page.Approvals) < 18 {
		if n := len(page.Approvals); n != seen {
			seen, since = n, time.Now()
		}
		if time.Since(since) > stepLimit {
			e.stall(e.hostDir(tk), "no approval imported for %v, %d of 18", stepLimit, seen)
		}
		time.Sleep(50 * time.Millisecond)
		var err error
		if page, err = e.svc.Approvals(e.ctx, service.Agent, "orig", "", false); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range page.Approvals {
		full, err := e.svc.Approval(e.ctx, service.Agent, "orig", a.ID)
		if len(a.Request) != 0 || a.RequestBytes < 950000 || err != nil || len(full.Request) != a.RequestBytes {
			t.Fatalf("approval %s: listed %d bytes of %d, read %d: %v", a.ID, len(a.Request), a.RequestBytes, len(full.Request), err)
		}
	}
	if _, err := e.svc.Decide(e.ctx, service.Agent, page.Approvals[0].ID, service.DecideRequest{Originator: "orig", Option: "allow", Reason: "fixture"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "the decision relayed", func(service.TaskDetail) bool { return e.approval(page.Approvals[0].ID).Outcome == "allow" })
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "enough"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "canceled", state(task.Canceled))
}

func closed(e *env, tk service.Task) bool {
	c, _ := e.store.Context(e.ctx, tk.ContextID)
	s, _ := e.store.Session(e.ctx, c.SessionID)
	return s.State == "closed"
}

func (e *env) waitClosed(tk service.Task) {
	e.t.Helper()
	e.wait(tk, "session closed", func(service.TaskDetail) bool { return closed(e, tk) })
	dir := e.hostDir(tk)
	e.wait(tk, "host exit", func(service.TaskDetail) bool { running, _ := host.Running(dir); return !running })
}

// An approval carries its payload to the originator and back; a followUp sent
// while the turn runs waits until the turn ends, then runs as the next turn of
// the same task. The idle notice in between is superseded by the result.
func TestApprovalAndQueuedMessageAcrossTurns(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:permit")
	e.wait(tk, "approval", state(task.InputRequired+"/"+task.ReasonApproval))
	n := e.notices()
	if kinds(n) != "approval" || n[0].Summary != "command: printf fixture > effect-fixture" {
		t.Fatalf("notices = %s %+v", kinds(n), n)
	}
	ap, err := e.svc.Approval(e.ctx, service.Agent, "orig", n[0].ApprovalID)
	if err != nil || !strings.Contains(string(ap.Request), "printf fixture > effect-fixture") || !strings.Contains(string(ap.Request), "FIXTURE_PATCH_BODY") {
		t.Fatalf("approval payload = %s %v", ap.Request, err)
	}
	const detail = `"detail":"command: printf fixture > effect-fixture"`
	page, err := e.svc.Approvals(e.ctx, service.Agent, "orig", "", false)
	if err != nil || len(page.Approvals) != 1 || !strings.Contains(string(page.Approvals[0].ToolCall), detail) || !strings.Contains(string(ap.ToolCall), detail) {
		t.Fatalf("approval list = %+v %v", page, err)
	}
	st, err := e.svc.Status(e.ctx, service.Owner, service.StatusRequest{})
	if err != nil || len(st.Approvals) != 1 || st.Approvals[0].Detail != "command: printf fixture > effect-fixture" {
		t.Fatalf("status approvals = %+v %v", st.Approvals, err)
	}
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report now", Delivery: task.DeliveryQueue})
	if err != nil || m.State != "queued" {
		t.Fatalf("message = %+v %v", m, err)
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "x", Delivery: task.Reject}); service.CodeOf(err) != service.Conflict {
		t.Fatal("reject while busy", err)
	}
	if _, err := e.svc.Decide(e.ctx, service.Agent, ap.ID, service.DecideRequest{Originator: "orig", Option: "allow", Reason: "harmless fixture"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if len(d.Attempts) != 2 || d.Attempts[1].MessageID != m.ID || d.Attempts[0].Phase != task.PhaseEnded || !d.Attempts[0].Idle {
		t.Fatalf("attempts = %+v", d.Attempts)
	}
	if got := e.approval(ap.ID); got.Outcome != "allow" || got.OutcomeBy != "link" || !got.Relayed {
		t.Fatalf("approval after relay = %+v", got)
	}
	if !strings.Contains(strings.Join(d.Activity, "\n"), "permission allowed") {
		t.Fatalf("activity = %v", d.Activity)
	}
	if kinds(e.notices()) != "result" {
		t.Fatalf("notices = %s", kinds(e.notices()))
	}
}

func (e *env) approval(id string) service.Approval {
	e.t.Helper()
	a, err := e.svc.Approval(e.ctx, service.Owner, "", id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a
}

// Cancel of a running turn completes only with the host's stop evidence.
func TestCancelWithStopEvidence(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:slow")
	e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	got, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "no longer needed"})
	if err != nil || got.State != task.Working || !got.CancelRequested {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	d := e.wait(tk, "canceled", state(task.Canceled))
	if d.Attempts[0].Phase != task.PhaseCancelled {
		t.Fatalf("attempt = %+v", d.Attempts[0])
	}
	if count(e.hostDir(tk), host.RecStopEvidence) != 1 {
		t.Fatal("canceled without stop evidence")
	}
	if kinds(e.notices()) != "canceled" {
		t.Fatalf("notices = %s", kinds(e.notices()))
	}
}

// An uncertain turn waits for the owner. A message cannot clear it. Resolution
// is confirmed by the host; the task then waits for an explicit message, the
// brief is never re-run, and the session is free for the next task.
func TestUncertainThenOwnerResolve(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:crash-early")
	e.wait(tk, "uncertain", state(task.InputRequired+"/"+task.ReasonOwnerResolution))
	if kinds(e.notices()) != "uncertain" {
		t.Fatalf("notices = %s", kinds(e.notices()))
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "continue"}); service.CodeOf(err) != service.Conflict {
		t.Fatal("a message cleared owner resolution", err)
	}
	inContext := func(r *service.DelegateRequest) { r.ContextID, r.Profile, r.Cwd = tk.ContextID, "", "" }
	next := e.delegate("fake:report next", inContext)
	zero := int64(0)
	if _, err := e.svc.Resolve(e.ctx, service.Agent, tk.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "r"}); service.CodeOf(err) != service.PermissionDenied {
		t.Fatal("an agent resolved", err)
	}
	got, err := e.svc.Resolve(e.ctx, service.Owner, tk.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "owner checked: adapter gone"})
	if err != nil || got.State != task.InputRequired || got.Reason != task.ReasonNoReport || got.Generation != 1 {
		t.Fatalf("resolve = %+v %v", got, err)
	}
	e.wait(next, "next task completed", state(task.Completed))
	if d := e.task(tk.ID); len(d.Attempts) != 1 || d.State != task.InputRequired {
		t.Fatalf("the brief re-ran: %+v", d)
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report finish"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(tk, "completed after the message", state(task.Completed))
	if len(d.Attempts) != 2 || d.Attempts[1].Generation != 1 || d.Attempts[0].Phase != task.PhaseResolved {
		t.Fatalf("attempts = %+v", d.Attempts)
	}
	// Cancel first, then resolve: the task ends canceled.
	gone := e.delegate("fake:crash-early", inContext)
	e.wait(gone, "uncertain", state(task.InputRequired+"/"+task.ReasonOwnerResolution))
	if _, err := e.svc.Cancel(e.ctx, service.Agent, gone.ID, service.CancelRequest{Originator: "orig", Reason: "give up"}); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Resolve(e.ctx, service.Owner, gone.ID, service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "owner checked again"}); err != nil || got.State != task.Canceled {
		t.Fatalf("resolve after cancel = %+v %v", got, err)
	}
	if count(e.hostDir(tk), host.RecResolved) != 2 {
		t.Fatal("resolutions were not relayed to the host")
	}
}

// Resolve while the uncertain turn's adapter still runs is a
// conflict; the session stays occupied and queued work waits. Once the
// processes are gone the same resolve succeeds.
func TestResolveRefusedWhileExecutionLives(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:slow fake:linger")
	e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	// The adapter must hold the prompt before its host dies, or it exits at
	// stdin EOF instead of outliving the host.
	e.eventually("prompt received", func() bool { return e.prompts("Cuejack task: "+tk.ID) == 1 })
	dir := e.hostDir(tk)
	h, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.signal(h.PID, syscall.SIGKILL)
	e.wait(tk, "uncertain", state(task.InputRequired+"/"+task.ReasonOwnerResolution))
	next := e.delegate("fake:report next", func(r *service.DelegateRequest) { r.ContextID, r.Profile, r.Cwd = tk.ContextID, "", "" })
	zero := int64(0)
	req := service.ResolveRequest{Generation: &zero, ConfirmStopped: true, Reason: "owner says stopped"}
	if _, err := e.svc.Resolve(e.ctx, service.Owner, tk.ID, req); service.CodeOf(err) != service.Conflict || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("resolve with live execution: %v", err)
	}
	if d := e.task(tk.ID); d.Reason != task.ReasonOwnerResolution || d.Attempts[0].ResolutionRefused == "" {
		t.Fatalf("task after the refusal = %+v", d)
	}
	if e.task(next.ID).State != task.Submitted || count(dir, host.RecResolved) != 0 {
		t.Fatal("a refused resolution freed the session")
	}
	e.killOwned("agent")
	if got, err := e.svc.Resolve(e.ctx, service.Owner, tk.ID, req); err != nil || got.Reason != task.ReasonNoReport {
		t.Fatalf("resolve after the processes died = %+v %v", got, err)
	}
	e.wait(next, "next task completed", state(task.Completed))
}

// With process listing failing, a cancelled turn's stop is
// unverifiable and an escaped child outlives the adapter. Resolve conflicts and
// the next task waits, until the owner asserts the stop; the resolution is then
// recorded as owner evidence, not host verification.
func TestUnverifiableStopNeedsOwnerAssertion(t *testing.T) {
	psDir, err := os.MkdirTemp("/tmp", "cj-ps-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(psDir) })
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "PATH="+psDir+":/usr/bin:/bin")
	tk := e.delegate("fake:escape")
	var pid int
	e.wait(tk, "escaped child", func(service.TaskDetail) bool {
		b, err := os.ReadFile(filepath.Join(e.agent, "escape.pid"))
		_, perr := fmt.Sscan(strings.TrimSpace(string(b)), &pid)
		return err == nil && perr == nil && pid > 0
	})
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "uncertain", state(task.InputRequired+"/"+task.ReasonOwnerResolution))
	next := e.delegate("fake:report next", func(r *service.DelegateRequest) { r.ContextID, r.Profile, r.Cwd = tk.ContextID, "", "" })
	zero := int64(0)
	req := service.ResolveRequest{Generation: &zero, Reason: "owner killed the escaped child"}
	if _, err := e.svc.Resolve(e.ctx, service.Owner, tk.ID, req); service.CodeOf(err) != service.Conflict || !strings.Contains(err.Error(), "unverifiable") {
		t.Fatalf("resolve of an unverifiable stop: %v", err)
	}
	if e.task(next.ID).State != task.Submitted {
		t.Fatal("the next task ran on an unverifiable stop")
	}
	e.signal(pid, syscall.SIGKILL)
	req.ConfirmStopped = true
	got, err := e.svc.Resolve(e.ctx, service.Owner, tk.ID, req)
	if err != nil || got.State != task.Canceled {
		t.Fatalf("asserted resolve = %+v %v", got, err)
	}
	if a := e.task(tk.ID).Attempts[0]; a.ResolutionBasis != "owner-asserted" {
		t.Fatalf("attempt = %+v", a)
	}
	e.wait(next, "next task completed", state(task.Completed))
}

// An attempt committed but cancelled before the host recorded
// its intent is never sent; the host records cancellation evidence instead.
func TestCancelBeforeReceiptNeverStartsWork(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	s, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{e.prof}), nil)
	svc.SetWorktreeRoot(filepath.Join(e.root, "worktrees"))
	tk, err := svc.Delegate(e.ctx, service.Agent, service.DelegateRequest{Originator: "orig", Profile: "fake", Brief: "fake:report work", Cwd: e.work})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(e.ctx, tk.ContextID)
	if _, err := s.SetIncarnation(e.ctx, c.SessionID, "inc_probe"); err != nil {
		t.Fatal(err)
	}
	if a, err := s.NextAttempt(e.ctx, c.SessionID, func(task.Framing) string { return "fake:report work" }); err != nil || a == nil {
		t.Fatal("attempt", err)
	}
	if _, err := svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "changed my mind"}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	e.daemon()
	d := e.wait(tk, "canceled", state(task.Canceled))
	dir := e.hostDir(tk)
	if d.Report != nil || count(dir, host.RecPromptCancelled) != 1 || count(dir, host.RecPromptIntent) != 0 || e.prompts(tk.ID) != 0 {
		t.Fatalf("the cancelled work started: %+v\n%s", d, e.dump(dir))
	}
}

// A daemon restart while a turn waits on an approval reconnects to the live
// host: nothing is resent, the host is not restarted, and the decision made
// after the restart reaches the same turn.
func TestDaemonRestartMidTurnWithLiveHost(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:permit")
	e.wait(tk, "approval", state(task.InputRequired+"/"+task.ReasonApproval))
	dir := e.hostDir(tk)
	before, err := hello(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.shutdown()
	e.daemon()
	n := e.notices()
	if kinds(n) != "approval" {
		t.Fatalf("notices after restart = %s", kinds(n))
	}
	if _, err := e.svc.Decide(e.ctx, service.Agent, n[0].ApprovalID, service.DecideRequest{Originator: "orig", Option: "reject", Reason: "not today"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	after, err := hello(dir)
	if err != nil || after.PID != before.PID || after.Generation != before.Generation {
		t.Fatalf("the host was restarted: %+v -> %+v %v", before, after, err)
	}
	if e.prompts("Cuejack task: "+tk.ID) != 1 || count(dir, host.RecAdapterStarted) != 1 {
		t.Fatal("a prompt or adapter was started again")
	}
	if kinds(e.notices()) != "idle" {
		t.Fatalf("notices = %s", kinds(e.notices()))
	}
}

// Host death with a surviving adapter is uncertain; with the adapter gone and
// the prompt found in its history it is interrupted, handing over the turn.
// Neither resends the prompt.
func TestHostDeath(t *testing.T) {
	for _, c := range []struct {
		brief, want string
	}{
		{"fake:slow fake:linger", task.InputRequired + "/" + task.ReasonOwnerResolution},
		{"fake:slow", task.InputRequired + "/" + task.ReasonNoReport},
	} {
		t.Run(c.want, func(t *testing.T) {
			e := newEnv(t)
			tk := e.delegate(c.brief)
			e.wait(tk, "running", func(d service.TaskDetail) bool {
				return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
			})
			// The adapter must hold the prompt before its host dies: a
			// lingering one then outlives the host, and a plain one has the
			// nonce in its history.
			e.eventually("prompt received", func() bool { return e.prompts("Cuejack task: "+tk.ID) == 1 })
			dir := e.hostDir(tk)
			h, err := hello(dir)
			if err != nil {
				t.Fatal(err)
			}
			e.signal(h.PID, syscall.SIGKILL)
			d := e.wait(tk, c.want, state(c.want))
			if e.prompts("Cuejack task: "+tk.ID) != 1 {
				t.Fatal("recovery resent the prompt")
			}
			want := map[string]string{task.ReasonOwnerResolution: "uncertain", task.ReasonNoReport: "interrupted"}[d.Reason]
			if kinds(e.notices()) != want {
				t.Fatalf("notices = %s, want %s", kinds(e.notices()), want)
			}
		})
	}
}

// A late report after a forced cancel wins over the cancel: the turn ended
// cancelled, but the report arrived in the drain window.
func TestReportWinsOverForcedCancel(t *testing.T) {
	e := lateReportEnv(t)
	tk := e.delegate("fake:force-cancel fake:late=50")
	e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "stop"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if d.Report == nil || !d.Report.Late || d.Report.Summary != "late report after forced cancel" {
		t.Fatalf("report = %+v", d.Report)
	}
}

// lateReportEnv gives a forced cancel's late report one step bound to reach
// the host: the report starts a bridge process, which under load took
// longer than the 300 ms window, and a report sent after the window loses
// to the stop by design. The task settles once the report is imported, so a
// test never waits the window out.
func lateReportEnv(t *testing.T) *env {
	e := newEnv(t)
	e.shutdown()
	e.drainMillis = int(stepLimit / time.Millisecond)
	e.daemon()
	return e
}

// envOldHost makes a test host act as an older build.
const envOldHost = "CUEJACK_TEST_OLD_HOST"

// The executable path holds a host of another build, one that ignores the
// lock its launcher hands it.
func TestHostOfAnotherBuildWaits(t *testing.T) {
	e := newEnv(t, envOldHost+"=1")
	e.shutdown()
	e.unreachableAfter = 300 * time.Millisecond
	e.daemon()
	start := time.Now()
	tk := e.delegate("fake:report swapped")
	d := e.wait(tk, "host unreachable", func(d service.TaskDetail) bool { return d.HostUnreachable != nil })
	// Which of the driver's two reasons shows depends on the moment of the
	// read: the launched child holds the lock for an instant before it
	// exits ("its lock is held") or is already gone ("does not serve its
	// link"). The rule is the typed condition and the waiting task (a gate
	// run got the first reason, and a text check failed).
	if d.State != task.Submitted {
		t.Fatalf("task = %s %+v", d.State, d.HostUnreachable)
	}
	hosts := func() int {
		owned, _ := testenv.ReadOwned(e.owned)
		n := 0
		for _, o := range owned {
			if o.Role == "host" {
				n++
			}
		}
		return n
	}
	e.wait(tk, "relaunches", func(service.TaskDetail) bool { return hosts() >= 4 })
	dir := e.hostDir(tk)
	e.shutdown()
	elapsed, starts := time.Since(start), hosts()
	t.Logf("%d host starts in %v while the executable was another build", starts, elapsed)
	if n := e.prompts("Cuejack task: " + tk.ID); n != 0 {
		t.Fatalf("prompt sent %d times while no host started", n)
	}
	b, _ := os.ReadFile(filepath.Join(dir, host.JournalFile))
	if strings.Contains(string(b), host.RecHostStarted) {
		t.Fatalf("a host of another build started:\n%s", b)
	}

	// The daemon restarts on the executable's build; the task waited.
	e.hostEnv = nil
	e.daemon()
	if got := e.task(tk.ID); got.State != task.Submitted {
		t.Fatalf("task = %s, want it waiting", got.State)
	}
	e.wait(tk, "completed", state(task.Completed))
	if n := e.prompts("Cuejack task: " + tk.ID); n != 1 {
		t.Fatalf("prompt sent %d times", n)
	}
}

// Work that waits on a host the driver cannot reach (its lock held
// by a process still exiting) shows host-unreachable with the reason in the
// task and context views and in watch once the bound passes. Nothing is sent
// meanwhile; after the lock is released the host starts, the condition
// clears, and the task runs once.
func TestHostUnreachableIsVisible(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	_, release := e.lockDeadHost(tk)
	defer release()
	e.unreachableAfter = 300 * time.Millisecond
	e.daemon()
	next := e.delegate("fake:report two", inContext(tk))
	d := e.wait(next, "host unreachable", func(d service.TaskDetail) bool { return d.HostUnreachable != nil })
	if !strings.Contains(d.HostUnreachable.Reason, "lock is held") || d.HostUnreachable.Since == "" || d.State != task.Submitted {
		t.Fatalf("task = %s %+v", d.State, d.HostUnreachable)
	}
	if c, err := e.store.Context(e.ctx, tk.ContextID); err != nil || c.HostUnreachable == nil {
		t.Fatalf("context = %+v %v", c.HostUnreachable, err)
	}
	w, err := e.svc.Watch(e.ctx, service.Agent, service.WatchRequest{Originator: "orig", TaskID: next.ID})
	if err != nil || len(w.Snapshot.Tasks) != 1 || w.Snapshot.Tasks[0].HostUnreachable == "" {
		t.Fatalf("watch = %+v %v", w.Snapshot, err)
	}
	if done := e.task(tk.ID); done.HostUnreachable != nil {
		t.Fatal("a terminal task shows the condition")
	}
	if n := e.prompts("Cuejack task: " + next.ID); n != 0 {
		t.Fatalf("prompt sent %d times while the host was unreachable", n)
	}

	release()
	// The watch learns that the condition cleared as a status delta.
	cursor := w.Cursor
	for deadline := time.Now().Add(stepLimit); ; {
		p, err := e.svc.Watch(e.ctx, service.Agent, service.WatchRequest{Originator: "orig", TaskID: next.ID, Cursor: cursor, Wait: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		cursor = p.Cursor
		if len(p.Tasks) == 1 && p.Tasks[0].HostUnreachable == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watch never showed the condition cleared")
		}
	}
	d = e.wait(next, "completed", state(task.Completed))
	if d.HostUnreachable != nil || e.prompts("Cuejack task: "+next.ID) != 1 {
		t.Fatalf("after recovery: %+v, prompts %d", d.HostUnreachable, e.prompts("Cuejack task: "+next.ID))
	}
	kinds := map[string]int{}
	evs, err := e.store.Events(e.ctx, next.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		kinds[ev.Kind]++
	}
	if kinds["host.unreachable"] != 1 || kinds["host.unreachable.ended"] != 1 {
		t.Fatalf("events = %v", kinds)
	}
}

// lockDeadHost waits for tk's turn to end, stops the driver, kills the
// context's host (by its recorded identity) and holds its lock from a
// separate process, as a host still exiting would: no host can start until
// release. The driver stays stopped.
func (e *env) lockDeadHost(tk service.Task) (dir string, release func()) {
	e.t.Helper()
	// Kill only after the turn settled: an unsettled one still waits on the
	// host, which would keep the session wanted.
	e.wait(tk, "turn settled", func(d service.TaskDetail) bool {
		return len(d.Attempts) > 0 && d.Attempts[len(d.Attempts)-1].Phase == task.PhaseEnded
	})
	dir = e.hostDir(tk)
	h, err := hello(dir)
	if err != nil {
		e.t.Fatal(err)
	}
	e.shutdown()
	e.signal(h.PID, syscall.SIGKILL)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if running, err := host.Running(dir); err != nil || !running {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatal("the killed host still holds its lock")
		}
	}
	return dir, e.holdLock(dir)
}

// holdLock holds the host lock of dir from a separate process, as a host
// still running or exiting would, until release.
func (e *env) holdLock(dir string) (release func()) {
	e.t.Helper()
	locker := exec.Command(e.bin, dir)
	locker.Env = append(os.Environ(), roleEnv+"=locker")
	stdin, err := locker.StdinPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	out, err := locker.StdoutPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := locker.Start(); err != nil {
		e.t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "locked\n" {
		_ = locker.Process.Kill()
		_ = locker.Wait()
		e.t.Fatalf("locker: %q %v", line, err)
	}
	var once sync.Once
	return func() { once.Do(func() { stdin.Close(); _ = locker.Wait() }) }
}

// The queued task is canceled while the session's socket accepts
// connections but hello fails; another session never started, as its
// context has no configuration snapshot.
func TestHostConditionClearsWhenNoWorkWaits(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report one")
	e.wait(tk, "completed", state(task.Completed))
	dir, release := e.lockDeadHost(tk)
	defer release()
	e.unreachableAfter = 300 * time.Millisecond
	e.daemon()
	next := e.delegate("fake:report two", inContext(tk))
	e.wait(next, "host unreachable", func(d service.TaskDetail) bool { return d.HostUnreachable != nil })
	// A socket that accepts and hangs up: dial succeeds, hello fails.
	sock := filepath.Join(dir, host.SocketFile)
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	if _, err := e.svc.Cancel(e.ctx, service.Agent, next.ID, service.CancelRequest{Originator: "orig", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	e.waitConditionEnded(tk.ContextID, next.ID)

	// A session that never started: its context has no configuration
	// snapshot.
	other := e.unsnapshotted("fake:report three")
	e.wait(other, "host unreachable", func(d service.TaskDetail) bool {
		return d.HostUnreachable != nil && strings.Contains(d.HostUnreachable.Reason, "no configuration snapshot")
	})
	if _, err := e.svc.Cancel(e.ctx, service.Agent, other.ID, service.CancelRequest{Originator: "orig", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	e.waitConditionEnded(other.ContextID, other.ID)
}

// waitConditionEnded waits until the context shows no host condition and its
// task records exactly one end, because no work waits.
func (e *env) waitConditionEnded(contextID, taskID string) {
	e.t.Helper()
	for deadline := time.Now().Add(stepLimit); ; time.Sleep(25 * time.Millisecond) {
		c, err := e.store.Context(e.ctx, contextID)
		if err != nil {
			e.t.Fatal(err)
		}
		if c.HostUnreachable == nil {
			break
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the condition stayed after the work went away: %+v", c.HostUnreachable)
		}
	}
	evs, err := e.store.Events(e.ctx, taskID, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	var ends []string
	for _, ev := range evs {
		if ev.Kind == "host.unreachable.ended" {
			ends = append(ends, ev.Detail)
		}
	}
	if len(ends) != 1 || ends[0] != task.NoWorkWaits {
		e.t.Fatalf("end events = %q", ends)
	}
}

// The incarnation is committed but preparing the host
// fails (no spec), then the task is canceled and the context closed. The
// driver closes the session without a host, which ends the step: the closed
// session never takes the condition again, so it ends balanced.
func TestClosedSessionNeverRetakesCondition(t *testing.T) {
	e := newEnv(t)
	e.shutdown()
	if err := os.WriteFile(filepath.Join(e.root, "hosts"), []byte("blocks host directories"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.unreachableAfter = time.Nanosecond
	e.daemon()
	tk := e.delegate("fake:report one")
	e.wait(tk, "host unreachable", func(d service.TaskDetail) bool { return d.HostUnreachable != nil })
	c, err := e.store.Context(e.ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := e.store.Session(e.ctx, c.SessionID); err != nil || s.Incarnation == "" {
		t.Fatalf("session = %+v %v", s, err)
	}
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(stepLimit); ; time.Sleep(25 * time.Millisecond) {
		s, err := e.store.Session(e.ctx, c.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if s.State == "closed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session stayed %s", s.State)
		}
	}
	time.Sleep(300 * time.Millisecond) // several more driver passes
	if s, _ := e.store.Session(e.ctx, c.SessionID); s.Unreachable != nil {
		t.Fatalf("the closed session took the condition again: %+v", s.Unreachable)
	}
	evs, err := e.store.Events(e.ctx, tk.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The condition may end when no work waits after the cancel and start
	// again for the close, whose session also waits on the host: the
	// cancel's result runs git first. Each start has its end, and none
	// follows the session's close.
	var starts, ends int
	closedSeen := false
	for _, ev := range evs {
		switch ev.Kind {
		case "host.unreachable":
			if closedSeen {
				t.Fatal("the closed session took the condition again")
			}
			starts++
		case "host.unreachable.ended":
			ends++
			closedSeen = closedSeen || ev.Detail == "session closed"
		}
		if starts != ends && starts != ends+1 {
			t.Fatalf("condition events out of order at %s: %d starts, %d ends", ev.Kind, starts, ends)
		}
	}
	if starts == 0 || starts != ends {
		t.Fatalf("condition events: %d starts, %d ends", starts, ends)
	}
}

// An originator's message with whenBusy interrupt ends the running turn
// through the host's cancel, with stop evidence: the attempt is
// interrupted, the task is not canceled, and the message runs as the next
// attempt in a fresh adapter; the brief is never sent again.
func TestInterruptRedirectsTheExecutor(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:slow")
	e.wait(tk, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report now", Delivery: task.DeliveryInterrupt})
	if err != nil || m.State != "queued" {
		t.Fatalf("message = %+v %v", m, err)
	}
	d := e.wait(tk, "completed", state(task.Completed))
	if len(d.Attempts) != 2 || d.Attempts[0].Phase != task.PhaseInterrupted || d.Attempts[1].MessageID != m.ID || d.CancelRequested {
		t.Fatalf("attempts = %+v", d.Attempts)
	}
	if count(e.hostDir(tk), host.RecStopEvidence) != 1 || count(e.hostDir(tk), host.RecPromptIntent) != 2 {
		t.Fatal("the turn ended without stop evidence, or a prompt was sent again")
	}
	if kinds(e.notices()) != "result" {
		t.Fatalf("notices = %s", kinds(e.notices()))
	}
}

// A sibling send goes from the executor's bridge to its host's journal and,
// at import, to the task its sibling governs, naming the sender; an adapter
// that cannot steer gets it queued for its next turn. The framing names the
// siblings; the tool returns the receipt only.
func TestSiblingSendThroughTheJournal(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=none")
	b := e.delegate("sibling work fake:slow", func(in *service.DelegateRequest) { in.Title = "Sibling work" })
	e.wait(b, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	executor := func(contextID string) string {
		list, _, err := e.store.Agents(e.ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range list {
			if a.Kind == task.KindExecutor && a.NativeKey == contextID {
				return a.Handle
			}
		}
		t.Fatal("no executor for", contextID)
		return ""
	}
	hb := executor(b.ContextID)
	a := e.delegate("fake:send=" + hb + " fake:report")
	d := e.wait(a, "completed", state(task.Completed))
	ha := executor(a.ContextID)
	var prompt string
	for _, r := range records(e.hostDir(a)) {
		if r.Type == host.RecPromptIntent {
			var intent struct{ Text string }
			if err := json.Unmarshal(r.Data, &intent); err != nil {
				t.Fatal(err)
			}
			prompt = intent.Text
		}
	}
	if !strings.Contains(prompt, "- "+hb+`, working, title "Sibling work", workspace sibling-work, directory "/`) || !strings.Contains(prompt, `/sibling-work"`+"\n") || strings.Contains(prompt, "sibling work") {
		t.Fatalf("framing = %s", prompt)
	}
	got := e.wait(b, "the message", func(d service.TaskDetail) bool { return len(d.Messages) == 1 })
	if m := got.Messages[0]; m.Sender != ha || m.Text != "hello from "+d.Attempts[0].ID || m.State != "queued" || m.Delivery != task.DeliveryQueue {
		t.Fatalf("message = %+v", m)
	}
	if count(e.hostDir(a), host.RecSend) != 1 {
		t.Fatal("the send was not journaled once")
	}
}

// A sibling's message names its pair thread and hop; from hop 10 it tells
// the executor to wrap up.
func TestSiblingMessageFramingCarriesTheLoopNote(t *testing.T) {
	tk := task.Task{ID: "tsk_1", ContextID: "ctx_1"}
	m := &task.Message{Text: "ping", Sender: "fake-aaaaaa", Thread: "thr_1", Hop: 9}
	text := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{*m}, Siblings: []task.Sibling{{Handle: "fake-aaaaaa", State: "working"}}, Originator: "claude-cli-bbbbbb"})
	if !strings.Contains(text, "Message from sibling executor fake-aaaaaa") || !strings.Contains(text, "Thread thr_1, message 9.") ||
		strings.Contains(text, "this thread has") || !strings.Contains(text, "\n- fake-aaaaaa, working\nYour originator: claude-cli-bbbbbb.") {
		t.Fatal(text)
	}
	m.Hop = task.HopNote
	if text := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{*m}}); strings.Contains(text, "originator:") ||
		strings.Contains(text, "send tool") {
		t.Fatal(text)
	}
	if text := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{*m}}); !strings.Contains(text, "Note: this thread has 10 messages. Reply only with an answer or an action that the other agent still needs; else let the thread end.") {
		t.Fatal(text)
	}
	if text := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{{Text: "from the originator", Hop: 0}}}); strings.Contains(text, "Thread") {
		t.Fatal(text)
	}
}

func TestFramingNamesTheOriginatorWithoutSiblings(t *testing.T) {
	tk := task.Task{ID: "tsk_1", ContextID: "ctx_1"}
	text := executor.Compose(task.Framing{Task: tk, Brief: true, Originator: "claude-cli-bbbbbb"})
	if !strings.HasSuffix(text, "\nYour originator: claude-cli-bbbbbb.\n"+
		"To message it, call the send tool of the cuejack_executor MCP server with its handle.") {
		t.Fatalf("text = %q", text)
	}
	text = executor.Compose(task.Framing{Task: tk, Brief: true, Siblings: []task.Sibling{{Handle: "fake-aaaaaa", State: "working"}}, Originator: "claude-cli-bbbbbb"})
	if strings.Count(text, "Your originator:") != 1 || strings.Count(text, "send tool") != 1 || strings.Contains(text, "To message it,") {
		t.Fatal(text)
	}
	msg := []task.Message{{Text: "go on"}}
	for _, sib := range [][]task.Sibling{nil, {{Handle: "fake-aaaaaa", State: "working"}}} {
		text = executor.Compose(task.Framing{Task: tk, Messages: msg, Siblings: sib, Originator: "claude-cli-bbbbbb"})
		if !strings.HasSuffix(text, "\nYour originator: claude-cli-bbbbbb.") || strings.Contains(text, "send tool") {
			t.Fatalf("message turn = %q", text)
		}
	}
}

// A turn that carries several messages shows each oldest first, numbered,
// in its own fence and labelled with its sender.
func TestComposeCarriesEveryMessageOfTheTurn(t *testing.T) {
	tk := task.Task{ID: "tsk_1", ContextID: "ctx_1"}
	text := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{
		{Text: "first ~~~ inside"}, {Text: "second", Sender: "fake-aaaaaa", Thread: "thr_1", Hop: 2}, {Text: "third", WhenBusy: task.Interrupt},
	}})
	want := "Cuejack task: tsk_1\nContext: ctx_1\nMessage 1 of 3 from the originator:\n~~~~\nfirst ~~~ inside\n~~~~\n" +
		"Message 2 of 3 from sibling executor fake-aaaaaa (not from the originator):\n~~~\nsecond\n~~~\nThread thr_1, message 2.\n" +
		"Message 3 of 3 from the originator:\n~~~\nthird\n~~~"
	if text != want {
		t.Fatalf("text = %q", text)
	}
	text = executor.Compose(task.Framing{Task: task.Task{ID: "tsk_1", ContextID: "ctx_1", Brief: "go"}, Brief: true,
		Messages: []task.Message{{Text: "early", Sender: "fake-aaaaaa", Thread: "thr_1", Hop: 1}}})
	want = "Cuejack task: tsk_1\nContext: ctx_1\nBrief:\n~~~\ngo\n~~~\n" +
		"Message from sibling executor fake-aaaaaa (not from the originator):\n~~~\nearly\n~~~\nThread thr_1, message 1.\n" + executor.ProcessRule
	if text != want {
		t.Fatalf("text = %q", text)
	}
}

// Without the whole path, first/src and second/src both show "src", and two
// spaces show as one.
func TestSiblingDirectoryIdentifiesTheCwd(t *testing.T) {
	tk := task.Task{ID: "tsk_1", ContextID: "ctx_1"}
	long := "/" + strings.Repeat("é", executor.MaxSiblingDir) + "/end"
	text := executor.Compose(task.Framing{Task: tk, Siblings: []task.Sibling{
		{Handle: "fake-aaaaaa", State: "working", Dir: "/work/first/src"},
		{Handle: "fake-bbbbbb", State: "working", Dir: "/work/second/src"},
		{Handle: "fake-cccccc", State: "working", Dir: "/work/a  b\tc"},
		{Handle: "fake-dddddd", State: "working", Dir: long}}})
	for _, want := range []string{`- fake-aaaaaa, working, directory "/work/first/src"` + "\n",
		`- fake-bbbbbb, working, directory "/work/second/src"` + "\n", `- fake-cccccc, working, directory "/work/a  b\tc"` + "\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("want %q in:\n%s", want, text)
		}
	}
	var last string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "- fake-dddddd") {
			last = l
		}
	}
	dir, err := strconv.Unquote(strings.TrimPrefix(last, "- fake-dddddd, working, directory "))
	if err != nil || !strings.HasPrefix(dir, "…") || !strings.HasSuffix(dir, "/end") || len(dir) > executor.MaxSiblingDir+len("…") || !utf8.ValidString(dir) {
		t.Fatalf("long directory = %q (%v)", last, err)
	}
}

// A kill by pattern can end another agent's test run.
func TestBriefTurnCarriesTheProcessRule(t *testing.T) {
	tk := task.Task{ID: "tsk_1", ContextID: "ctx_1", Brief: "go"}
	for _, f := range []task.Framing{{Task: tk, Brief: true}, {Task: tk, Brief: true, Siblings: []task.Sibling{{Handle: "fake-aaaaaa", State: "working"}}}} {
		if text := executor.Compose(f); strings.Count(text, executor.ProcessRule) != 1 {
			t.Fatalf("text = %q", text)
		}
	}
	if !strings.Contains(executor.ProcessRule, "never kill processes by name or pattern.") ||
		!strings.Contains(executor.ProcessRule, "End only processes you started (your own process group or a pid you recorded).") {
		t.Fatal(executor.ProcessRule)
	}
	if text := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{{Text: "more"}}}); strings.Contains(text, executor.ProcessRule) {
		t.Fatalf("message turn = %q", text)
	}
	if n := len("\n" + executor.ProcessRule); n > 200 {
		t.Fatalf("the rule adds %d bytes to each brief turn", n)
	}
}

// A model that retries a sibling send through a new bridge (a reconnect
// after a lost reply) journals it twice; the import stores one message and
// counts one hop.
func TestSiblingRetryAfterReconnectStoresOnce(t *testing.T) {
	e := newEnv(t)
	b := e.delegate("sibling work fake:slow", func(in *service.DelegateRequest) { in.Title = "Sibling work" })
	e.wait(b, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	var hb string
	list, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Kind == task.KindExecutor && x.NativeKey == b.ContextID {
			hb = x.Handle
		}
	}
	a := e.delegate("fake:send=" + hb + " fake:send-again fake:report")
	e.wait(a, "completed", state(task.Completed))
	if n := count(e.hostDir(a), host.RecSend); n != 2 {
		t.Fatalf("journaled %d sends", n)
	}
	e.wait(a, "the retry imported", func(service.TaskDetail) bool {
		events, err := e.svc.Events(e.ctx, service.Owner, a.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if ev.Kind == "sibling.repeat" {
				return true
			}
		}
		return false
	})
	if d := e.task(b.ID); len(d.Messages) != 1 || d.Messages[0].Hop != 1 {
		t.Fatalf("messages = %+v", d.Messages)
	}
}

// A sibling without a name or a title is its handle and state alone, and
// one that works in the reader's workspace says so; nothing of a brief
// reaches the prompt, not even the slug a workspace takes from an unnamed
// task's brief.
func TestSiblingLineCarriesNothingFromABrief(t *testing.T) {
	e := newEnv(t)
	running := func(tk service.Task) service.TaskDetail {
		return e.wait(tk, "running", func(d service.TaskDetail) bool {
			return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
		})
	}
	// b creates its workspace from its brief; c works in another one.
	b := e.delegate("BRIEF_ONLY_DELETE_SIBLING_FILE fake:slow")
	wb := running(b).Workspace
	c := e.delegate("OTHER_BRIEF_EDIT_FILES fake:slow")
	running(c)
	if wb == nil || !strings.Contains(wb.Name, "brief-only") {
		t.Fatalf("workspace of b = %+v", wb)
	}
	a := e.delegate("fake:report", func(in *service.DelegateRequest) { in.Workspace = wb.ID })
	e.wait(a, "completed", state(task.Completed))
	handle := func(contextID string) string {
		list, _, err := e.store.Agents(e.ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list {
			if x.Kind == task.KindExecutor && x.NativeKey == contextID {
				return x.Handle
			}
		}
		t.Fatal("no executor for", contextID)
		return ""
	}
	var prompt string
	for _, r := range records(e.hostDir(a)) {
		if r.Type == host.RecPromptIntent {
			var intent struct{ Text string }
			if err := json.Unmarshal(r.Data, &intent); err != nil {
				t.Fatal(err)
			}
			prompt = intent.Text
		}
	}
	if !strings.Contains(prompt, "\n- "+handle(b.ContextID)+", working, in your workspace\n- "+handle(c.ContextID)+", working\n") {
		t.Fatalf("framing = %s", prompt)
	}
	for _, leak := range []string{"BRIEF", "brief-only", "OTHER", "other-brief", wb.Name} {
		if strings.Contains(prompt, leak) {
			t.Fatalf("the framing carries %q:\n%s", leak, prompt)
		}
	}
}

func TestSiblingListFraming(t *testing.T) {
	tk := task.Task{ID: "tsk_1", ContextID: "ctx_1"}
	long := strings.Repeat("word ", 40)
	text := executor.Compose(task.Framing{Task: tk, Siblings: []task.Sibling{
		{Handle: "fake-aaaaaa", Name: "parser", State: "input-required/approval", Title: "Review the parser", SameWorkspace: true},
		{Handle: "fake-bbbbbb", State: "working", Title: long},
		{Handle: "fake-cccccc", State: "submitted"},
		{Handle: "fake-dddddd", State: "working", Workspace: "todo-dir"},
		{Handle: "fake-eeeeee", State: "working", Workspace: "fe", Dir: "/work/first/src"}}, MoreSiblings: 3})
	if !strings.Contains(text, "\n"+executor.SiblingsLead+"\n- fake-aaaaaa") {
		t.Fatalf("siblings list:\n%s", text)
	}
	var listed []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "- ") {
			listed = append(listed, l)
		}
	}
	if len(listed) != 6 || listed[0] != `- fake-aaaaaa (parser), input-required/approval, title "Review the parser", in your workspace` ||
		!strings.HasPrefix(listed[1], `- fake-bbbbbb, working, title "word word`) || !strings.HasSuffix(listed[1], `…"`) ||
		len(listed[1]) > len(`- fake-bbbbbb, working, title ""`)+80 || listed[2] != "- fake-cccccc, submitted" ||
		listed[3] != "- fake-dddddd, working, workspace todo-dir" || listed[4] != `- fake-eeeeee, working, workspace fe, directory "/work/first/src"` ||
		listed[5] != "- and 3 more" {
		t.Fatalf("siblings list:\n%s", text)
	}
	if strings.Contains(executor.Compose(task.Framing{Task: tk, Originator: "lead"}), "siblings") {
		t.Fatal("a list without siblings")
	}
}

func TestBriefCarriesReferencedReports(t *testing.T) {
	e := newEnv(t)
	worker := e.delegate("fake:report work")
	e.wait(worker, "completed", state(task.Completed))
	review := e.delegate("fake:report review", func(in *service.DelegateRequest) { in.ReferenceTaskIDs = []string{worker.ID} })
	e.wait(review, "completed", state(task.Completed))
	// The fake logs each prompt quoted.
	quoted := func(s string) string { return strings.Trim(strconv.Quote(s), `"`) }
	header := "Report of task " + worker.ID + " (context " + worker.ContextID + ", completed, outcome succeeded):\n~~~\nfake report\nBranch: fake/branch\nCommits:\n- "
	if e.prompts(quoted(header)) != 1 || e.prompts(quoted("Brief:\n~~~\nfake:report review\n~~~\n"+executor.ReferencesLead)) != 1 || e.prompts("cannot read them") != 0 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("prompts:\n%s", b)
	}
	again := e.delegate("fake:report again", func(in *service.DelegateRequest) {
		in.Profile, in.ContextID, in.ReferenceTaskIDs = "", worker.ContextID, []string{worker.ID, review.ID}
	})
	e.wait(again, "completed", state(task.Completed))
	if e.prompts("Report of task "+worker.ID) != 1 || e.prompts("Report of task "+review.ID+" (context "+review.ContextID) != 1 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("prompts:\n%s", b)
	}
	idle := e.delegate("just answer", func(in *service.DelegateRequest) { in.ReferenceTaskIDs = []string{worker.ID} })
	e.wait(idle, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	if _, err := e.svc.Message(e.ctx, service.Agent, idle.ID, service.MessageRequest{Originator: "orig", Text: "fake:report go on"}); err != nil {
		t.Fatal(err)
	}
	e.wait(idle, "completed", state(task.Completed))
	if e.prompts("Report of task "+worker.ID) != 2 || e.prompts(quoted("go on\n~~~\n\n---")) != 1 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("a message turn repeats the references:\n%s", b)
	}
}

func TestReferencedReportsAreCapped(t *testing.T) {
	long := strings.Repeat("é", executor.MaxReferenceText) // two bytes a rune
	refs := []task.Reference{
		{TaskID: "tsk_a", ContextID: "ctx_a", State: task.Completed, Result: &task.Result{Outcome: "succeeded", Summary: "short ~~~ one", Questions: []string{"q1", "q2"}}},
		{TaskID: "tsk_b", ContextID: "ctx_b", State: task.Failed, Result: &task.Result{Outcome: "failed", Summary: long}},
		{TaskID: "tsk_c", ContextID: "ctx_c", State: task.InputRequired, Reason: task.ReasonApproval},
		{TaskID: "tsk_d", ContextID: "ctx_d", State: task.Completed, Result: &task.Result{Outcome: "succeeded", Summary: long, Checks: []string{"make check"}}},
		{TaskID: "tsk_e", Unavailable: true},
	}
	text := executor.Compose(task.Framing{Task: task.Task{ID: "tsk_1", ContextID: "ctx_1", Brief: "go"}, Brief: true, References: refs})
	if !strings.Contains(text, "outcome succeeded):\n~~~~\nshort ~~~ one\nQuestions:\n- q1\n- q2\n~~~~\n") ||
		!strings.Contains(text, "\n- tsk_c (context ctx_c): input-required/approval, no report.\n") ||
		!strings.HasSuffix(text, "\n- tsk_e: not available to this task's originator.\n"+executor.ProcessRule) || !utf8.ValidString(text) {
		t.Fatal(text)
	}
	short := len("short ~~~ one\nQuestions:\n- q1\n- q2")
	share, total := (executor.MaxReferenceText-short)/2, short
	cuts := executor.ReferenceCuts(refs)
	if len(cuts) != 2 || cuts[0].TaskID != "tsk_b" || cuts[1].TaskID != "tsk_d" {
		t.Fatalf("cuts = %+v", cuts)
	}
	for n, ref := range []struct {
		id   string
		full int
	}{{"tsk_b", len(long)}, {"tsk_d", len(long) + len("\nChecks:\n- make check")}} {
		_, body, _ := strings.Cut(text, "Report of task "+ref.id)
		_, body, _ = strings.Cut(body, "~~~\n")
		body, _, _ = strings.Cut(body, "\n~~~")
		kept, more, ok := strings.Cut(body, "\n(report cut; ")
		// The note counts in the share; a rune boundary moves a cut by a
		// byte, which the next share gets.
		if !ok || len(body) > share+1 || len(body) < share-2 || more != fmt.Sprintf("%d bytes more; the task tool reads it whole)", ref.full-len(kept)) {
			t.Fatalf("%s: kept %d of %d, share %d: %q", ref.id, len(body), ref.full, share, more)
		}
		if c := cuts[n]; c.Bytes != ref.full || c.Sent != len(kept) {
			t.Fatalf("%s: cut %+v, brief kept %d of %d", ref.id, c, len(kept), ref.full)
		}
		total += len(body)
	}
	if total > executor.MaxReferenceText {
		t.Fatalf("the reports take %d bytes", total)
	}
}

// A turn that ends without a report while a background job runs: the idle
// notice and the task view say what the host saw, and activity that comes
// after the turn end shows with its latest time. The task stays
// input-required(no-report): nothing infers that work resumed or ended.
func TestIdleWithBackgroundJobAndLaterActivity(t *testing.T) {
	e := newEnv(t)
	plain := e.delegate("just answer")
	d := e.wait(plain, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	if d.ReasonDetail != task.IdleText("") || d.ActivityAfterIdle != nil {
		t.Fatalf("idle without background = %q %+v", d.ReasonDetail, d.ActivityAfterIdle)
	}
	tk := e.delegate("fake:background fake:wake")
	d = e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	want := "The turn ended without a report. 1 background process still runs. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d.ReasonDetail != want || d.ActivityAfterIdle != nil {
		t.Fatalf("view = %q %+v", d.ReasonDetail, d.ActivityAfterIdle)
	}
	var details []string
	for _, n := range e.notices() {
		if n.Kind == task.NoticeIdle {
			details = append(details, n.Detail)
		}
	}
	if len(details) != 2 || details[0] != "" || details[1] != want {
		t.Fatalf("idle notice details = %q", details)
	}
	if err := os.WriteFile(filepath.Join(e.agent, "wake"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d = e.wait(tk, "activity after idle", func(d service.TaskDetail) bool {
		return d.ActivityAfterIdle != nil && d.ActivityAfterIdle.Count == 2
	})
	if d.State != task.InputRequired || d.Reason != task.ReasonNoReport || d.ActivityAfterIdle.LatestAt == "" || d.ReasonDetail != want {
		t.Fatalf("after wake = %s/%s %+v %q", d.State, d.Reason, d.ActivityAfterIdle, d.ReasonDetail)
	}
	if _, err := time.Parse(time.RFC3339Nano, d.ActivityAfterIdle.LatestAt); err != nil {
		t.Fatal(err)
	}
}

// When the host cannot list processes at the turn end (ps fails or times
// out under load), the idle is still recorded, and the notice and the task
// view say that the list is unavailable instead of implying that nothing
// runs.
func TestIdleWithoutAProcessListSaysSo(t *testing.T) {
	psDir, err := os.MkdirTemp("/tmp", "cj-ps-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(psDir) })
	if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "PATH="+psDir+":/usr/bin:/bin")
	tk := e.delegate("just answer")
	d := e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	want := "The turn ended without a report. Process list unavailable: background processes may still run. A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d.ReasonDetail != want {
		t.Fatalf("view = %q", d.ReasonDetail)
	}
	var details []string
	for _, n := range e.notices() {
		if n.Kind == task.NoticeIdle {
			details = append(details, n.Detail)
		}
	}
	if len(details) != 1 || details[0] != want {
		t.Fatalf("idle notice details = %q", details)
	}
}

// A turn that ended at once on a harness error (the model at capacity):
// the idle notice and the task view carry the error in one line and say
// what to do; nothing reads it as work in progress.
func TestIdleNoticeCarriesTheHarnessError(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:capacity")
	d := e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	want := "The turn ended without a report. Harness error: Selected model is at capacity. Please try a different model. " +
		"A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d.ReasonDetail != want {
		t.Fatalf("view = %q", d.ReasonDetail)
	}
	var details []string
	for _, n := range e.notices() {
		if n.Kind == task.NoticeIdle {
			details = append(details, n.Detail)
		}
	}
	if len(details) != 1 || details[0] != want {
		t.Fatalf("idle notice details = %q", details)
	}
}

// A turn the provider refused: as claude-agent-acp ends it, with stopReason
// refusal after the classifier's explanation or silently after a progress
// message, and as codex-acp 2.16.0 does, with the typed -32603 cyberPolicy
// error after a plain message. The task waits no-report with refused set;
// the task view and the idle notice (which the digest entry shows,
// task.IdleText) say the provider refused it. Only the RPC error, whose
// source is known, is quoted as the provider's message, never the streamed
// text.
func TestIdleNoticeSaysTheProviderRefused(t *testing.T) {
	e := newEnv(t)
	const lead = "The provider refused the turn, and the turn ended without a report. "
	for _, c := range []struct{ prompt, quote string }{
		{"fake:refusal", ""},
		{"fake:silent-refusal", ""},
		{"fake:codex-refusal", `Provider message: rpc error -32603: Internal error ({"codexErrorInfo":"cyberPolicy","message":"Codex turn failed."}). `},
	} {
		tk := e.delegate(c.prompt)
		d := e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
		want := lead + c.quote + task.IdleMessage
		if d.ReasonDetail != want || !d.Refused {
			t.Fatalf("%s: view = %v %q", c.prompt, d.Refused, d.ReasonDetail)
		}
		var details []string
		for _, n := range e.notices() {
			if n.Kind == task.NoticeIdle && n.TaskID == tk.ID {
				details = append(details, n.Detail)
			}
		}
		if len(details) != 1 || details[0] != want {
			t.Fatalf("%s: idle notice details = %q", c.prompt, details)
		}
	}
	// A turn that is not refused keeps the plain no-report, also with the
	// Codex refusal text alone, as codex-acp 2.15.0 ended it (end_turn and
	// no typed error).
	for _, prompt := range []string{"just answer", "fake:codex-refusal-end-turn"} {
		tk := e.delegate(prompt)
		d := e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
		if d.Refused || d.ReasonDetail != task.IdleText("") {
			t.Fatalf("%s: view = %v %q", prompt, d.Refused, d.ReasonDetail)
		}
	}
}

func TestIdleNoticeSaysEveryToolCallFailed(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:tools-fail=3")
	d := e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	want := "The turn ended without a report. Every tool call in this turn failed (3 of 3). The task's activity shows the error. " +
		"A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d.ReasonDetail != want {
		t.Fatalf("view = %q", d.ReasonDetail)
	}
	var details []string
	for _, n := range e.notices() {
		if n.Kind == task.NoticeIdle && n.TaskID == tk.ID {
			details = append(details, n.Detail)
		}
	}
	if len(details) != 1 || details[0] != want {
		t.Fatalf("idle notice details = %q", details)
	}
	for _, prompt := range []string{"fake:tools-fail=2 fake:transcript", "just answer"} {
		tk := e.delegate(prompt)
		d := e.wait(tk, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
		if d.ReasonDetail != task.IdleText("") {
			t.Fatalf("%s: view = %q", prompt, d.ReasonDetail)
		}
	}
}

// An executor whose attempt is idle may still send: a background job woke
// it, and its attempt is still the task's current one.
func TestIdleExecutorSends(t *testing.T) {
	e := newEnv(t)
	b := e.delegate("sibling work\nfake:slow")
	e.wait(b, "running", func(d service.TaskDetail) bool {
		return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
	})
	var hb string
	list, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Kind == task.KindExecutor && x.NativeKey == b.ContextID {
			hb = x.Handle
		}
	}
	a := e.delegate("fake:background fake:wake fake:wake-send=" + hb)
	d := e.wait(a, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
	if err := os.WriteFile(filepath.Join(e.agent, "wake"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// What matters is that the idle sender was eligible and the message
	// arrived once; whether it is still queued or already steered into
	// b's turn depends on timing.
	got := e.wait(b, "the message, settled", func(d service.TaskDetail) bool {
		return len(d.Messages) > 0 && d.Messages[0].Steer != task.SteerPending
	})
	if m := got.Messages[0]; len(got.Messages) != 1 || m.Text != "woke up in "+d.AttemptID || m.Sender == "" ||
		(m.State != "queued" && m.State != "sent") {
		t.Fatalf("messages = %+v", got.Messages)
	}
	if count(e.hostDir(a), host.RecSend) != 1 || count(e.hostDir(b), host.RecSteerIntent) > 1 {
		t.Fatal("the send was not journaled once, or steered twice")
	}
	if d := e.task(a.ID); d.State != task.InputRequired || d.Reason != task.ReasonNoReport {
		t.Fatalf("sender = %s/%s", d.State, d.Reason)
	}
}

// Canceling an idle task reaches the ledger only, so its woken
// executor can still journal a send. The import refuses it, to a sibling
// and to the originator alike, with a sibling notice and an event.
func TestCanceledIdleExecutorSendIsRefused(t *testing.T) {
	for _, target := range []string{"sibling", "originator"} {
		t.Run(target, func(t *testing.T) {
			e := newEnv(t)
			const orig = "claude:lead"
			e.orig = orig
			lead := func(d *service.DelegateRequest) { d.Originator = orig }
			if _, err := e.store.RegisterWaiter(e.ctx, orig, "wtr_lead",
				&task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "lead", Cwd: e.work, Repository: e.work}); err != nil {
				t.Fatal(err)
			}
			b := e.delegate("sibling work\nfake:slow", lead)
			e.wait(b, "running", func(d service.TaskDetail) bool {
				return len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseRunning
			})
			list, _, err := e.store.Agents(e.ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			var to string
			for _, x := range list {
				if (target == "sibling" && x.Kind == task.KindExecutor && x.NativeKey == b.ContextID) ||
					(target == "originator" && x.Kind != task.KindExecutor && x.Originator == orig) {
					to = x.Handle
				}
			}
			if to == "" {
				t.Fatal("no handle for", target)
			}
			a := e.delegate("fake:background fake:wake fake:wake-send="+to, lead)
			e.wait(a, "idle", func(d service.TaskDetail) bool { return d.Reason == task.ReasonNoReport })
			if c, err := e.svc.Cancel(e.ctx, service.Agent, a.ID, service.CancelRequest{Originator: orig, Reason: "not needed"}); err != nil || c.State != task.Canceled {
				t.Fatalf("cancel = %+v %v", c, err)
			}
			if err := os.WriteFile(filepath.Join(e.agent, "wake"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			var refused service.Notice
			e.wait(a, "the refusal", func(service.TaskDetail) bool {
				if m := e.task(b.ID).Messages; len(m) != 0 {
					t.Fatalf("the canceled task's send was delivered: %+v", m)
				}
				for _, x := range e.notices() {
					if x.Kind == task.NoticeSibling && x.TaskID == a.ID {
						refused = x
						return true
					}
					if x.Kind == task.NoticeMessage {
						t.Fatalf("the canceled task's send was delivered: %+v", x)
					}
				}
				return false
			})
			if !strings.Contains(refused.Detail, "the sending task is canceled") || !strings.Contains(refused.Detail, "Its text: woke up in") {
				t.Fatalf("refusal = %q", refused.Detail)
			}
			if d := e.task(b.ID); len(d.Messages) != 0 {
				t.Fatalf("sibling messages = %+v", d.Messages)
			}
			events, err := e.store.Events(e.ctx, a.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, ev := range events {
				kinds = append(kinds, ev.Kind)
			}
			if !strings.Contains(strings.Join(kinds, " "), "sibling.refused") {
				t.Fatalf("events = %v", kinds)
			}
		})
	}
}

func TestAdapterTitleStaysBelowTaskName(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:title fake:report", func(in *service.DelegateRequest) { in.Title = "Review parser" })
	e.wait(tk, "completed", state(task.Completed))
	list, err := e.svc.Agents(e.ctx, service.Owner, service.AgentsRequest{Scope: service.ScopeMachine})
	if err != nil {
		t.Fatal(err)
	}
	var handle string
	for _, a := range list.Agents {
		if a.Kind == task.KindExecutor {
			handle = a.Handle
			if string(a.Name) != task.Nickname(a.Handle)+" · Review parser" || a.NameSource != task.NameTask {
				t.Fatal(a)
			}
		}
	}
	d, err := e.svc.Agent(e.ctx, service.Owner, service.AgentRequest{Agent: handle})
	if err != nil || d.AutoName != "Adapter title" {
		t.Fatal(d, err)
	}
	for _, line := range d.Activity.Lines {
		if strings.Contains(line.Text, "Adapter title") {
			t.Fatal("title entered the activity timeline")
		}
	}
}
