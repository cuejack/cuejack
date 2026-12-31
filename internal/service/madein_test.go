package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// madeInPush is a push plugin whose sessions do not report their surface:
// it reads where each was made, and counts the reads.
type madeInPush struct {
	inputPush
	mu     *sync.Mutex
	reads  *int
	madeIn map[string]harness.MadeIn
}

func (madeInPush) Name() string  { return "mip" }
func (madeInPush) Title() string { return "Made-in fixture" }
func (madeInPush) Surfaces() []harness.Surface {
	return []harness.Surface{{Name: "cli"}, {Name: "desktop", Desktop: true}}
}
func (madeInPush) Observe(_ context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	out := map[string]harness.Observation{}
	for _, t := range targets {
		out[t.Native] = harness.Observation{Status: task.StatusIdle}
	}
	return out
}
func (p madeInPush) MadeIn(_ context.Context, _ *harness.Pass, t harness.Target) (harness.MadeIn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.reads++
	m, ok := p.madeIn[t.Native]
	if !ok {
		return m, errors.New("not read yet")
	}
	return m, nil
}

func TestRosterRecordsWhereASessionWasMade(t *testing.T) {
	t.Parallel()
	reads := 0
	sess := &inputSession{openErr: fmt.Errorf("no shared app-server: %w", harness.ErrOutOfReach)}
	p := madeInPush{inputPush: inputPush{sess}, mu: &sync.Mutex{}, reads: &reads, madeIn: map[string]harness.MadeIn{
		"app": {Surface: "desktop", Raw: "Codex Desktop"}, "odd": {Surface: "web", Raw: "x"}, "shown": {Surface: "desktop", Raw: "Codex Desktop"}}}
	svc, store := openRoster(t, p)
	ctx := context.Background()
	handles := map[string]string{}
	for _, native := range []string{"app", "odd", "tui", "shown"} {
		a, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "mip", NativeKey: native})
		if err != nil {
			t.Fatal(err)
		}
		handles[native] = a.Handle
	}
	neutral := "Not stopped: Cuejack cannot stop this session's turn. Stop it where it runs."
	if st, err := svc.SendStop(ctx, Owner, "", StopRequest{To: handles["app"], TurnID: "turn-1", Key: "s0"}); err != nil || st.Reason != neutral {
		t.Fatal("a stop before the read", st, err)
	}
	// The first show of a session commits and returns where it was made.
	shown, err := svc.Agent(ctx, Owner, AgentRequest{AgentsRequest: AgentsRequest{Scope: "all"}, Agent: handles["shown"]})
	if err != nil || shown.Surface != "desktop" || shown.MadeIn != "Codex Desktop" {
		t.Fatalf("first show: %+v %v", shown.AgentView, err)
	}
	list := func() map[string]AgentView {
		t.Helper()
		l, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: "all"})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]AgentView{}
		for _, v := range l.Agents {
			out[v.Handle] = v
		}
		return out
	}
	v := list()
	if a := v[handles["app"]]; a.Surface != "desktop" || a.MadeIn != "Codex Desktop" {
		t.Fatalf("app, first list: %+v", a)
	}
	if a := v[handles["odd"]]; a.Surface != "cli" || a.MadeIn != "" {
		t.Fatalf("an undeclared surface was recorded: %+v", a)
	}
	if a := v[handles["tui"]]; a.Surface != "cli" || a.MadeIn != "" {
		t.Fatalf("tui: %+v", a)
	}
	p.mu.Lock()
	before := reads
	p.madeIn["tui"] = harness.MadeIn{Surface: "cli", Raw: "codex-tui"}
	p.mu.Unlock()
	list()
	list()
	p.mu.Lock()
	after := reads
	p.mu.Unlock()
	// Two lists read "odd" and "tui" once each, then only "odd" again: the
	// recorded ones are not read again.
	if after-before != 3 {
		t.Fatalf("reads after the record: %d", after-before)
	}
	for _, h := range []string{"app", "tui"} {
		st, err := svc.SendStop(ctx, Owner, "", StopRequest{To: handles[h], TurnID: "turn-1", Key: "s-" + h})
		if err != nil || st.Reason != neutral {
			t.Fatal(h, st, err)
		}
	}
}
