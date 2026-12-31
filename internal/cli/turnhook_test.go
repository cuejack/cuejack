package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// agy's hook command takes the waiting notices from a real daemon once, and
// never fails agy's turn: without a daemon, or for an executor, it asks for
// nothing.
func TestTurnHookCommand(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-hook-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	const conv = "aaaaaaaa-0000-4000-8000-000000000001"
	event := fmt.Sprintf(`{"hookEventName":"PreInvocation","invocationNum":0,"conversationId":%q,"rootConversationId":%q}`, conv, conv)
	hook := func() string {
		t.Helper()
		var out string
		withStdin(t, event, func() {
			var stderr string
			if out, stderr, err = run(dir, harness.TurnHookCommand, "--client", "antigravity"); err != nil || stderr != "" {
				t.Fatalf("%v %s", err, stderr)
			}
		})
		if !json.Valid([]byte(out)) {
			t.Fatalf("agy cannot read %q", out)
		}
		return strings.TrimSpace(out)
	}
	if got := hook(); got != "{}" {
		t.Errorf("without a daemon: %s", got)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := testenv.NewReady()
	go func() { done <- local.ServeWithOptions(ctx, dir, ready, local.Options{Harnesses: harnesses}) }()
	defer func() { stop(); <-done }()
	ready.Wait(t, done)
	store, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	handles := map[string]string{}
	for _, id := range []string{conv, "bbbbbbbb-0000-4000-8000-000000000002"} {
		a, err := store.RegisterAgent(ctx, task.AgentRegistration{Harness: "antigravity", NativeKey: id, Cwd: "/w", Repository: "/w"})
		if err != nil {
			t.Fatal(err)
		}
		handles[id] = a.Handle
	}
	// The reason a push waits is on the record: the state in which the hook
	// is the way in.
	if err := store.SetOriginatorStatus(ctx, "antigravity:"+conv, "the server does not fit"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Send(ctx, task.SendIn{Sender: handles["bbbbbbbb-0000-4000-8000-000000000002"], Key: "k", To: handles[conv], Recipient: handles[conv], Body: "the build is green"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(harness.EnvRole, harness.RoleExecutor)
	if got := hook(); got != "{}" {
		t.Errorf("an executor's hook took notices: %s", got)
	}
	os.Unsetenv(harness.EnvRole)
	if got := hook(); !strings.Contains(got, "the build is green") || !strings.Contains(got, "injectSteps") {
		t.Errorf("the notices: %s", got)
	}
	if got := hook(); got != "{}" {
		t.Errorf("a second hook got them again: %s", got)
	}
}
