package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
)

// serviceLink is the agent socket in process: the production hook talks to
// the real prompt book. dropAnswer loses the first Wait response that
// carries a choice, after the service handed it.
type serviceLink struct {
	svc        *Service
	dropAnswer atomic.Bool
}

func (l *serviceLink) Open(ctx context.Context, session string, p harness.Prompt) (string, error) {
	out, err := l.svc.OpenPrompt(ctx, Agent, PromptOpenRequest{Originator: session, Prompt: p})
	return out.Originator, err
}

func (l *serviceLink) Wait(ctx context.Context, originator, id string, wait time.Duration) (harness.PromptChoice, bool, error) {
	w, err := l.svc.WaitPrompt(ctx, Agent, PromptRef{originator, id}, wait)
	if err != nil || !w.Answered {
		return harness.PromptChoice{}, false, err
	}
	if l.dropAnswer.CompareAndSwap(true, false) {
		return harness.PromptChoice{}, false, errors.New("the connection dropped")
	}
	return *w.Choice, true, nil
}

func (l *serviceLink) Close(ctx context.Context, originator, id, outcome string) error {
	_, err := l.svc.ClosePrompt(ctx, Agent, PromptClose{PromptRef{originator, id}, outcome})
	return err
}

// claudeHookSession is a registered Claude session with a synthetic
// session record that shows its dialog.
type claudeHookSession struct {
	t      *testing.T
	svc    *Service
	handle string
	config string
	link   *serviceLink
}

func newClaudeHookSession(t *testing.T) *claudeHookSession {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("session records are checked on macOS only")
	}
	svc, store := openRoster(t, claude.Plugin{})
	ctx := context.Background()
	if _, err := svc.RegisterWaiter(ctx, Agent, WaiterRequest{Originator: "claude:sess-1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	list, _ := store.AgentsOf(ctx, "claude:sess-1")
	s := &claudeHookSession{t: t, svc: svc, config: t.TempDir(), link: &serviceLink{svc: svc}}
	for _, a := range list {
		if a.Originator == "claude:sess-1" {
			s.handle = a.Handle
		}
	}
	os.MkdirAll(filepath.Join(s.config, "sessions"), 0o755)
	s.record("waiting")
	return s
}

func (s *claudeHookSession) record(status string) { s.recordAt(status, 1000) }

// recordAt writes the record as Claude Code does on a status transition,
// with its statusUpdatedAt stamp.
func (s *claudeHookSession) recordAt(status string, at int64) {
	b, _ := json.Marshal(map[string]any{"pid": 4242, "sessionId": "sess-1", "version": "2.1.311", "pidDomain": "darwin", "status": status,
		"waitingFor": "permission prompt", "statusUpdatedAt": at})
	if err := os.WriteFile(filepath.Join(s.config, "sessions", "4242.json"), b, 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// hook runs the production hook for one Bash dialog; done gets its output.
func (s *claudeHookSession) hook(command string, done chan<- string) {
	s.hookWith(context.Background(), s.link, command, done)
}

func (s *claudeHookSession) hookWith(ctx context.Context, link harness.PromptLink, command string, done chan<- string) {
	in, _ := json.Marshal(map[string]any{"session_id": "sess-1", "hook_event_name": "PermissionRequest", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command}})
	env := map[string]string{"CLAUDE_CONFIG_DIR": s.config, "CLAUDE_PID": strconv.Itoa(4242)}
	go func() {
		var out bytes.Buffer
		claude.Plugin{}.RunPromptHook(ctx, harness.HookIO{In: bytes.NewReader(in), Out: &out, Getenv: func(k string) string { return env[k] }}, link)
		done <- out.String()
	}()
}

// prompt waits for the session's prompt with this title.
func (s *claudeHookSession) prompt(title string) harness.Prompt {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ps, _ := s.svc.prompts.list("claude:sess-1")
		for _, p := range ps {
			if p.Title == "Bash: "+title {
				return p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Fatalf("no prompt %q", title)
	return harness.Prompt{}
}

func (s *claudeHookSession) answer(id, option string) (PromptResult, error) {
	return s.svc.AnswerPrompt(context.Background(), Owner, PromptAnswerRequest{Handle: s.handle, PromptID: id, Choice: harness.PromptChoice{Option: option}})
}

// The production hook and the service together: a Wait response is lost after
// the service handed the choice.
func TestHookAndServiceLostWaitIsUnknown(t *testing.T) {
	t.Parallel()
	s := newClaudeHookSession(t)
	done := make(chan string, 1)
	s.hook("touch a.txt", done)
	p := s.prompt("touch a.txt")
	s.link.dropAnswer.Store(true)
	r, err := s.answer(p.ID, "allow")
	if err != nil || r.Outcome != PromptUnknown {
		t.Fatalf("answer = %+v %v", r, err)
	}
	if out := <-done; out != "" {
		t.Fatalf("the hook wrote %q", out)
	}
	if _, err := s.answer(p.ID, "allow"); CodeOf(err) != NotFound {
		t.Fatalf("a released prompt claims an answer: %v", err)
	}
}

// The terminal approved, and the owner's deny comes 157 ms later, whether the
// hook saw the record first or the choice.
func TestHookAndServiceLateAnswerIsSettled(t *testing.T) {
	t.Parallel()
	s := newClaudeHookSession(t)
	done := make(chan string, 1)
	s.hook("touch k1.txt", done)
	p := s.prompt("touch k1.txt")
	s.record("busy")
	time.Sleep(157 * time.Millisecond)
	r, err := s.answer(p.ID, "deny")
	if err != nil || r.Outcome != PromptSettled {
		t.Fatalf("late answer = %+v %v", r, err)
	}
	if out := <-done; out != "" {
		t.Fatalf("the hook wrote %q", out)
	}
}

func TestHookAndServiceTwoPromptsAreUnknown(t *testing.T) {
	t.Parallel()
	s := newClaudeHookSession(t)
	first, second := make(chan string, 1), make(chan string, 1)
	s.hook("touch one.txt", first)
	s.hook("touch two.txt", second)
	p := s.prompt("touch one.txt")
	s.prompt("touch two.txt")
	r, err := s.answer(p.ID, "allow")
	if err != nil || r.Outcome != PromptUnknown {
		t.Fatalf("answer = %+v %v", r, err)
	}
	if out := <-first; out == "" {
		t.Fatal("the first hook wrote nothing")
	}
	s.record("busy")
	if out := <-second; out != "" {
		t.Fatalf("the second hook wrote %q", out)
	}
}

// A is answered in the terminal; a fast B restores waiting (busy, then a new
// waiting write) before A's hook polls; B's hook then stops (released) while
// its dialog stays.
func TestHookAndServiceFollowingPromptIsNotA(t *testing.T) {
	t.Parallel()
	s := newClaudeHookSession(t)
	a := make(chan string, 1)
	s.hook("touch a.txt", a)
	pa := s.prompt("touch a.txt")
	s.recordAt("busy", 2000)    // the terminal's Enter for A
	s.recordAt("waiting", 2001) // B's dialog, before A polls
	ctx, stopB := context.WithCancel(context.Background())
	b := make(chan string, 1)
	s.hookWith(ctx, s.link, "touch b.txt", b)
	s.prompt("touch b.txt")
	stopB() // B's hook stops: released, its dialog stays
	if out := <-b; out != "" {
		t.Fatalf("B wrote %q", out)
	}
	r, err := s.answer(pa.ID, "deny")
	if err != nil || r.Outcome != PromptSettled {
		t.Fatalf("late answer to A = %+v %v", r, err)
	}
	if out := <-a; out != "" {
		t.Fatalf("A wrote %q", out)
	}
}

// Two dialogs can follow each other with no record write at all; B releases.
func TestHookAndServiceOverlapOutlivesARelease(t *testing.T) {
	t.Parallel()
	s := newClaudeHookSession(t)
	a := make(chan string, 1)
	s.hook("touch a.txt", a)
	pa := s.prompt("touch a.txt")
	ctx, stopB := context.WithCancel(context.Background())
	b := make(chan string, 1)
	s.hookWith(ctx, s.link, "touch b.txt", b)
	s.prompt("touch b.txt")
	stopB()
	<-b
	if ps, _ := s.svc.prompts.list("claude:sess-1"); len(ps) != 1 {
		t.Fatalf("B's prompt stayed: %+v", ps)
	}
	r, err := s.answer(pa.ID, "allow")
	if err != nil || r.Outcome != PromptUnknown {
		t.Fatalf("answer = %+v %v", r, err)
	}
	if out := <-a; out == "" {
		t.Fatal("A wrote nothing")
	}
}
