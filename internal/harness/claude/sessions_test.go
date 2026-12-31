package claude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// recordsEnv is a temporary Cuejack state dir whose config.js names a
// temporary Claude Code config dir; the records are synthetic and the
// processes are children the test starts.
type recordsEnv struct {
	t     *testing.T
	state string
	dir   string
}

func newRecordsEnv(t *testing.T) recordsEnv {
	t.Helper()
	if !recordsOS {
		t.Skip("session records are checked on macOS only")
	}
	e := recordsEnv{t: t, state: t.TempDir(), dir: t.TempDir()}
	dir, _ := json.Marshal(e.dir)
	config := filepath.Join(Dir(e.state), "plugin/hooks/config.js")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(configDirLine+string(dir)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(recordsDir(e.dir), 0o700); err != nil {
		t.Fatal(err)
	}
	return e
}

// child starts a process that lives until the test ends or kill is called,
// and returns its pid and its procStart as ps prints it.
func (e recordsEnv) child() (pid int, start string, kill func()) {
	e.t.Helper()
	cmd := exec.Command("sleep", "600")
	if err := cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	done := false
	kill = func() {
		if !done {
			done = true
			cmd.Process.Kill()
			cmd.Wait()
		}
	}
	e.t.Cleanup(kill)
	start, err := harness.ProcessStart(context.Background(), cmd.Process.Pid)
	if err != nil || start == "" {
		e.t.Fatal(start, err)
	}
	return cmd.Process.Pid, start, kill
}

// write writes a record for pid with the given fields over the checked
// defaults.
func (e recordsEnv) write(pid int, fields map[string]any) {
	e.t.Helper()
	r := map[string]any{"pid": pid, "version": "2.1.302", "pidDomain": "darwin", "kind": "interactive",
		"peerFeatures": []string{"notify_idle"}, "unknownField": 7}
	for k, v := range fields {
		r[k] = v
	}
	b, _ := json.Marshal(r)
	if err := os.WriteFile(recordPath(e.dir, pid), b, 0o644); err != nil {
		e.t.Fatal(err)
	}
	// The token file beside it is never read (mode 000: a read fails).
	key := filepath.Join(recordsDir(e.dir), strconv.Itoa(pid)+".key")
	if _, err := os.Stat(key); os.IsNotExist(err) {
		if err := os.WriteFile(key, []byte("not json"), 0o000); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e recordsEnv) observe(t harness.Target) harness.Observation {
	return e.observeIn(context.Background(), t)
}

// observeIn is observe under ctx: a cancelled ctx makes every ps fail.
func (e recordsEnv) observeIn(ctx context.Context, t harness.Target) harness.Observation {
	t.StateDir = e.state
	if t.Address == nil {
		// Records give end evidence only for a transcript whose end is
		// ordinary: the session's own last row is a user row.
		path := e.transcript(t.Native, `{"type":"user","sessionId":"`+t.Native+`"}`+"\n")
		t.Address, _ = json.Marshal(Address{TranscriptPath: path})
	}
	return Plugin{}.Observe(ctx, harness.NewPass(), []harness.Target{t}, false)[t.Native]
}

// transcript writes session's transcript in the config dir's project.
func (e recordsEnv) transcript(session, text string) string {
	project := filepath.Join(e.dir, "projects", "-work")
	if err := os.MkdirAll(project, 0o755); err != nil {
		e.t.Fatal(err)
	}
	path := filepath.Join(project, session+".jsonl")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func TestSessionRecordsGiveStateAndEndEvidence(t *testing.T) {
	e := newRecordsEnv(t)
	pid, start, kill := e.child()
	idleReport := json.RawMessage(`{"state":"idle","at":"2026-10-18T06:00:00Z"}`)
	newer := time.Date(2026, 10, 18, 6, 0, 5, 0, time.UTC).UnixMilli()

	// Never sighted, no record: no evidence, the Mod's state as today.
	if o := e.observe(harness.Target{Native: "s1", Report: idleReport}); o.Status != task.StatusIdle || o.Ended || o.Sighting != nil {
		t.Fatalf("%+v", o)
	}
	// A first write without a status is unknown: the Mod's state stays,
	// and the live record is sighted.
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start, "status": nil})
	o := e.observe(harness.Target{Native: "s1", Report: idleReport})
	var seen sighting
	if o.Status != task.StatusIdle || json.Unmarshal(o.Sighting, &seen) != nil || seen != (sighting{pid, start}) {
		t.Fatalf("%+v %s", o, o.Sighting)
	}
	// A newer record status wins over the Mod's; waiting says on what.
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start, "status": "waiting", "waitingFor": "permission prompt", "statusUpdatedAt": newer})
	if o := e.observe(harness.Target{Native: "s1", Report: idleReport}); o.Status != task.StatusWaitingOnUser || !strings.Contains(o.Why, "permission prompt") ||
		!o.LastActive.Equal(time.UnixMilli(newer)) {
		t.Fatalf("%+v", o)
	}
	// An older one does not.
	older := time.Date(2026, 10, 18, 5, 0, 0, 0, time.UTC).UnixMilli()
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start, "status": "busy", "statusUpdatedAt": older})
	if o := e.observe(harness.Target{Native: "s1", Report: idleReport}); o.Status != task.StatusIdle {
		t.Fatalf("an older record status replaced the Mod's state: %+v", o)
	}
	// A silent Mod gives no state; the record does (shell is idle).
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start, "status": "shell", "statusUpdatedAt": older})
	if o := e.observe(harness.Target{Native: "s1", Report: json.RawMessage(`{"state":"working","at":"2026-10-18T06:00:00Z"}`), Silent: true}); o.Status != task.StatusIdle {
		t.Fatalf("%+v", o)
	}
	if o := e.observe(harness.Target{Native: "s1", Report: idleReport, Silent: true, Sighting: o.Sighting}); o.Status != task.StatusIdle || o.Ended {
		t.Fatalf("%+v", o)
	}
	// A release not checked gives no evidence, live or not.
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start, "status": "busy", "version": "2.2.0"})
	if o := e.observe(harness.Target{Native: "s1", Silent: true, Sighting: o.Sighting}); o.Status != task.StatusUnverifiable || o.Ended || o.Sighting != nil {
		t.Fatalf("%+v", o)
	}
	sighted := json.RawMessage(`{"pid":` + strconv.Itoa(pid) + `,"procStart":"` + start + `"}`)

	// /clear in the same process: the record names another session id.
	e.write(pid, map[string]any{"sessionId": "s2", "procStart": start, "status": "idle"})
	if o := e.observe(harness.Target{Native: "s1", Sighting: sighted}); !o.Ended || o.Why != endedMoved {
		t.Fatalf("%+v", o)
	}
	// The record removed while the process lives (an exit in progress).
	os.Remove(recordPath(e.dir, pid))
	if o := e.observe(harness.Target{Native: "s1", Sighting: sighted}); !o.Ended || o.Why != endedRecord {
		t.Fatalf("%+v", o)
	}
	// A record not yet written for a session never sighted is not missing.
	if o := e.observe(harness.Target{Native: "s1", Report: idleReport}); o.Ended || o.Status != task.StatusIdle {
		t.Fatalf("%+v", o)
	}
	// An unreadable record (a partial write) is no evidence.
	os.WriteFile(recordPath(e.dir, pid), []byte(`{"pid":`), 0o644)
	if o := e.observe(harness.Target{Native: "s1", Sighting: sighted}); o.Ended {
		t.Fatalf("%+v", o)
	}
	// The pid now holds a process that started at another time (reuse).
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start})
	reused := json.RawMessage(`{"pid":` + strconv.Itoa(pid) + `,"procStart":"Mon Jan  5 09:00:00 2026"}`)
	if o := e.observe(harness.Target{Native: "s1", Sighting: reused}); o.Ended || o.Sighting == nil {
		t.Fatalf("the live record holds the session: %+v", o)
	}
	// A stale record of the old process at the reused pid may be the new
	// process's before its first write: unresolved, no evidence.
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": "Mon Jan  5 09:00:00 2026", "status": "idle"})
	if o := e.observe(harness.Target{Native: "s1", Sighting: reused}); o.Ended {
		t.Fatalf("a stale record at a reused pid gave end evidence: %+v", o)
	}
	// The new process wrote its own record, of another session: replaced.
	e.write(pid, map[string]any{"sessionId": "s9", "procStart": start, "status": "idle"})
	if o := e.observe(harness.Target{Native: "s1", Sighting: reused}); !o.Ended || o.Why != endedProcess {
		t.Fatalf("a reused pid did not end the sighted process: %+v", o)
	}
	// A resume in another process: the new live record holds the id.
	pid2, start2, _ := e.child()
	e.write(pid2, map[string]any{"sessionId": "s1", "procStart": start2, "status": "busy"})
	e.write(pid, map[string]any{"sessionId": "s1", "procStart": start, "status": "idle"})
	kill()
	if o := e.observe(harness.Target{Native: "s1", Sighting: sighted}); o.Ended || o.Status != task.StatusWorking ||
		json.Unmarshal(o.Sighting, &seen) != nil || seen.PID != pid2 {
		t.Fatalf("%+v", o)
	}
	// The sighted process died (SIGKILL: its record stays).
	os.Remove(recordPath(e.dir, pid2))
	if o := e.observe(harness.Target{Native: "s1", Sighting: sighted}); !o.Ended || o.Why != endedProcess {
		t.Fatalf("%+v", o)
	}
	// Off without a state dir or an installed config dir.
	if o := (Plugin{}).Observe(context.Background(), harness.NewPass(), []harness.Target{{Native: "s1", Sighting: sighted}}, false)["s1"]; o.Ended {
		t.Fatalf("%+v", o)
	}
}

func TestRecordClassificationTable(t *testing.T) {
	e := newRecordsEnv(t)
	live, start, _ := e.child()
	dead, deadStart, kill := e.child()
	kill()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	gated := func(pid int, start, session string) record {
		return record{PID: pid, ProcStart: start, SessionID: session, Version: "2.1.302", PIDDomain: "darwin"}
	}
	with := func(r record, f func(*record)) record { f(&r); return r }
	for _, c := range []struct {
		name string
		ctx  context.Context
		r    record
		want holding
	}{
		{"dead pid, ungated, no session", nil, record{PID: dead}, excluded},
		{"dead pid, checked, the session", nil, gated(dead, deadStart, "s1"), excluded},
		{"live, checked, another session", nil, gated(live, start, "s2"), excluded},
		{"live, checked, the session", nil, gated(live, start, "s1"), holder},
		{"live, version 2.2.0, another session", nil, with(gated(live, start, "s2"), func(r *record) { r.Version = "2.2.0" }), unresolved},
		{"live, version 2.1.301, the session", nil, with(gated(live, start, "s1"), func(r *record) { r.Version = "2.1.301" }), unresolved},
		{"live, no version", nil, with(gated(live, start, "s2"), func(r *record) { r.Version = "" }), unresolved},
		{"live, pidDomain linux", nil, with(gated(live, start, "s2"), func(r *record) { r.PIDDomain = "linux" }), unresolved},
		{"live, checked, no session id", nil, gated(live, start, ""), unresolved},
		{"live, checked, another session, another start", nil, gated(live, "Mon Jan  5 09:00:00 2026", "s2"), unresolved},
		{"live, checked, the session, another start", nil, gated(live, "Mon Jan  5 09:00:00 2026", "s1"), unresolved},
		{"live, checked, unchecked procStart format", nil, gated(live, "1760774400", "s2"), unresolved},
		{"live, checked, no procStart", nil, gated(live, "", "s2"), unresolved},
		{"live, checked, process check interrupted", canceled, gated(live, start, "s2"), unresolved},
	} {
		ctx := c.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		set := &recordSet{checks: map[sighting]processState{}}
		if got := set.classify(ctx, c.r, "s1"); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// The left-arrow ghosts: the empty session a ← leaves, and one like it, are
// sighted live; then their processes end and their records stay, as after a
// kill.
func TestProcessGoneIsTheSightedProcessAlone(t *testing.T) {
	e := newRecordsEnv(t)
	project := filepath.Join(e.dir, "projects", "-work")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	type ghost struct {
		session string
		addr    json.RawMessage
		sighted json.RawMessage
	}
	var ghosts []ghost
	var kills []func()
	for _, session := range []string{"b748f3fe", "d18d2283"} {
		pid, start, kill := e.child()
		kills = append(kills, kill)
		e.write(pid, map[string]any{"sessionId": session, "procStart": start, "status": "idle"})
		addr, _ := json.Marshal(Address{TranscriptPath: filepath.Join(project, session+".jsonl")})
		o := e.observe(harness.Target{Native: session, Address: addr, Report: json.RawMessage(`{"state":"idle"}`)})
		if o.Status != task.StatusIdle || o.Sighting == nil || o.Ended || o.ProcessGone {
			t.Fatalf("%s live: %+v", session, o)
		}
		ghosts = append(ghosts, ghost{session, addr, o.Sighting})
	}
	for _, kill := range kills {
		kill() // the records stay, as after a kill
	}
	for _, g := range ghosts {
		o := e.observe(harness.Target{Native: g.session, Address: g.addr, Sighting: g.sighted, Silent: true})
		if !o.ProcessGone || o.Ended {
			t.Fatalf("%s: want the process gone and no end evidence: %+v", g.session, o)
		}
	}
	// An unresolved record (here a partial write) may be a live process
	// that holds the session now: no ProcessGone.
	if err := os.WriteFile(recordPath(e.dir, 999999), []byte(`{"pid":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if o := e.observe(harness.Target{Native: ghosts[0].session, Address: ghosts[0].addr, Sighting: ghosts[0].sighted}); o.ProcessGone {
		t.Fatalf("a partial scan gave ProcessGone: %+v", o)
	}
	os.Remove(recordPath(e.dir, 999999))
	// Another live process holds the session now (Claude Code's daemon
	// started the spare again): not gone.
	pid, start, _ := e.child()
	e.write(pid, map[string]any{"sessionId": ghosts[0].session, "procStart": start, "status": "idle"})
	if o := e.observe(harness.Target{Native: ghosts[0].session, Address: ghosts[0].addr, Sighting: ghosts[0].sighted}); o.ProcessGone || o.Ended {
		t.Fatalf("a session a live process holds is gone: %+v", o)
	}
}
