package service

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// End evidence releases only the registration it observed. A pass sights s1's
// process; /clear then moves the process to s2, so the next pass forms end
// evidence (the transcript ends in an ordinary way). Without a resume that
// pass releases the session. When the session is released and resumed in one
// Mod load during the pass (the same waiter registers again), the pass's
// evidence must not release the resumed registration.
func TestEndEvidenceReleasesOnlyTheObservedRegistration(t *testing.T) {
	t.Parallel()
	t.Run("no resume", func(t *testing.T) {
		t.Parallel()
		f := newEndEvidenceFixture(t)
		if a := f.endPass(nil); a.State != task.AgentGone || a.ReleasedAt == "" {
			t.Fatalf("end evidence did not release the observed registration: state=%s waiter=%s released=%s", a.State, a.Waiter, a.ReleasedAt)
		}
	})
	t.Run("same-load resume", func(t *testing.T) {
		t.Parallel()
		f := newEndEvidenceFixture(t)
		a := f.endPass(func() {
			if ok, err := f.store.ReleaseWaiter(f.ctx, "claude:s1", "same-load"); err != nil || !ok {
				t.Fatal(ok, err)
			}
			// A same-process resume uses the same Mod load's WAITER constant.
			f.write("s1")
			f.register()
			list, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine})
			if err != nil || len(list.Agents) != 1 || list.Agents[0].Status != task.StatusWorking {
				t.Fatalf("fresh resume: %+v %v", list, err)
			}
		})
		if a.State != task.AgentActive || !a.WaiterLive(time.Now()) {
			t.Fatalf("old observation ended a confirmed live same-load resume: state=%s waiter=%s released=%s sighting=%s", a.State, a.Waiter, a.ReleasedAt, a.Sighting)
		}
	})
}

// endEvidenceFixture is a service with the real Claude plugin over a
// temporary config dir: a live child process with a checked session record
// of s1, s1's transcript, and s1 registered and sighted under the waiter
// "same-load".
type endEvidenceFixture struct {
	t       *testing.T
	ctx     context.Context
	store   *task.Store
	svc     *Service
	p       reloadClaude
	record  string
	pid     int
	start   string
	address json.RawMessage
	handle  string
	// kill ends the child; ledger and transcript are the files' paths.
	kill               func()
	ledger, transcript string
}

func newEndEvidenceFixture(t *testing.T) *endEvidenceFixture {
	if runtime.GOOS != "darwin" {
		t.Skip("Claude Code session records are read on macOS only")
	}
	f := &endEvidenceFixture{t: t, ctx: context.Background(), p: reloadClaude{during: new(func())}}
	state, dir := t.TempDir(), t.TempDir()
	config := filepath.Join(claude.Dir(state), "plugin/hooks/config.js")
	project := filepath.Join(dir, "projects", "-work")
	for _, d := range []string{filepath.Join(dir, "sessions"), filepath.Dir(config), project} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(dir)
	if err := os.WriteFile(config, []byte("export const configDir = "+string(b)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(project, "s1.jsonl")
	if err := os.WriteFile(transcript, []byte(`{"type":"user","sessionId":"s1"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f.address, _ = json.Marshal(claude.Address{TranscriptPath: transcript})
	cmd := exec.Command("sleep", "600")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f.kill = sync.OnceFunc(func() { cmd.Process.Kill(); cmd.Wait() })
	t.Cleanup(f.kill)
	f.pid = cmd.Process.Pid
	ps := exec.Command("/bin/ps", "-o", "lstart=", "-p", strconv.Itoa(f.pid))
	ps.Env = []string{"LC_ALL=C", "TZ=UTC"}
	start, err := ps.Output()
	if err != nil {
		t.Fatal(err)
	}
	f.start = strings.TrimSpace(string(start))
	f.record = filepath.Join(dir, "sessions", strconv.Itoa(f.pid)+".json")
	reg, err := newRegistry(f.p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	f.ledger, f.transcript = path, transcript
	f.store, err = task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.store.Close() })
	f.svc = New(f.store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	f.svc.setup.StateDir = state
	f.write("s1")
	f.register()
	// The session ran a turn and called Cuejack: it is listed.
	if _, err := f.svc.RecordMCP(f.ctx, Agent, MCPRequest{Originator: "claude:s1", Era: EraModern}); err != nil {
		t.Fatal(err)
	}
	list, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || len(list.Agents) != 1 || list.Agents[0].Status != task.StatusWorking {
		t.Fatal(list, err)
	}
	f.handle = list.Agents[0].Handle
	if a, err := f.store.AgentByHandle(f.ctx, f.handle); err != nil || len(a.Sighting) == 0 {
		t.Fatalf("not sighted: %+v %v", a, err)
	}
	return f
}

// write writes the child's checked session record naming sid.
func (f *endEvidenceFixture) write(sid string) {
	b, _ := json.Marshal(map[string]any{"pid": f.pid, "procStart": f.start, "sessionId": sid, "version": "2.1.302", "pidDomain": "darwin", "status": "busy"})
	if err := os.WriteFile(f.record, b, 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *endEvidenceFixture) register() {
	if _, err := f.svc.RegisterWaiter(f.ctx, Agent, WaiterRequest{Originator: "claude:s1", Waiter: "same-load", Cwd: "/", Address: f.address}); err != nil {
		f.t.Fatal(err)
	}
}

// endPass moves the process to s2 (/clear), runs one roster pass with
// during called after the plugin's observation, and returns the agent.
func (f *endEvidenceFixture) endPass(during func()) task.Agent {
	f.write("s2")
	*f.p.during = during
	if _, err := f.svc.Agents(f.ctx, Owner, AgentsRequest{Scope: ScopeMachine}); err != nil {
		f.t.Fatal(err)
	}
	a, err := f.store.AgentByHandle(f.ctx, f.handle)
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

func TestNewReportFencesStaleName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p := reloadClaude{during: new(func())}
	reg, err := newRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.Copy(t, path)
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := New(store, host.ProfilesConfig(reg, []host.Profile{fixtureProfile}), reg)
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "claude:s1", Waiter: "w1", Cwd: "/"}); err != nil {
		t.Fatal(err)
	}
	report := func(seq int64, name string) {
		b, _ := json.Marshal(map[string]any{"state": "working", "name": name, "nameSource": "user"})
		if _, err := svc.Observe(ctx, Agent, ObserveRequest{Originator: "claude:s1", Waiter: "w1", Seq: seq, Activity: b}); err != nil {
			t.Fatal(err)
		}
	}
	request := AgentsRequest{Scope: ScopeMachine}
	report(1, "Old title")
	var handle string
	*p.during = func() {
		report(2, "New title")
		list, err := svc.Agents(ctx, Owner, request)
		if err != nil || len(list.Agents) != 1 || list.Agents[0].Name != "New title" {
			t.Fatalf("fresh report: %+v %v", list, err)
		}
		handle = list.Agents[0].Handle
	}
	if _, err := svc.Agents(ctx, Owner, request); err != nil {
		t.Fatal(err)
	}
	a, err := store.AgentByHandle(ctx, handle)
	if err != nil {
		t.Fatal(err)
	}
	if a.Waiter != "w1" || a.Generation != "w1" || a.ReportSeq != 2 || a.Name.Name != "New title" {
		t.Fatalf("stale name won: %+v", a)
	}
}
