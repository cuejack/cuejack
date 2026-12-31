package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/task"
)

// hangBound only catches a real hang: the steered and queued receipts wait
// this long for the synthetic host, so a slow machine cannot turn them
// into pending.
const hangBound = time.Minute

func TestMessageReceiptCarriesTheSteer(t *testing.T) {
	t.Parallel()
	// The host answers within the wait: the wait is long, so only the
	// host's answer ends it.
	p, taskID, answer := steeringTask(t, hangBound)
	done := answer(task.SteerSteered, "")
	m := ok(t, use(t, p, "send", map[string]any{"to": taskID, "text": "steer me"}, nil))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m["steer"] != task.SteerSteered || m["delivery"] != task.DeliverySteer || m["state"] != "sent" ||
		!strings.Contains(m["deliveryNote"].(string), "Steered into the running turn") {
		t.Fatalf("steered receipt = %v", m)
	}
	done = answer(task.SteerQueued, "the turn ended first")
	m = ok(t, use(t, p, "send", map[string]any{"to": taskID, "text": "too late"}, nil))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if m["steer"] != task.SteerQueued || m["delivery"] != task.DeliveryQueue || m["state"] != "queued" ||
		!strings.Contains(m["deliveryNote"].(string), "the turn ended first") {
		t.Fatalf("queued receipt = %v", m)
	}
	// No host answers: the receipt is pending once the wait ends, at any
	// machine speed, so the wait can be short.
	p, taskID, _ = steeringTask(t, 100*time.Millisecond)
	m = ok(t, use(t, p, "send", map[string]any{"to": taskID, "text": "nobody answers"}, nil))
	if m["steer"] != task.SteerPending || m["state"] != "queued" ||
		!strings.Contains(m["deliveryNote"].(string), "has not confirmed delivery yet (steer pending). Read the task later") {
		t.Fatalf("pending receipt = %v", m)
	}
}

// steeringTask serves a daemon whose message waits steerWait for a steer's
// outcome, delegates a task whose turn runs on an adapter that supports
// steering, and returns the originator, the task, and answer. answer
// answers the next steer the ledger holds, as the host would; its channel
// gets nil once the answer is imported, or the error.
func steeringTask(t *testing.T, steerWait time.Duration) (*acp.Peer, string, func(outcome, reason string) <-chan error) {
	t.Helper()
	dir := stateDir(t)
	serveDaemon(t, dir, local.Options{Config: host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), SteerWait: steerWait})
	store := ledger(t, dir)
	ctx := context.Background()
	p := originatorPeer(t, dir, Explicit("me"))
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "work", "worktree": false}, nil))
	c, _ := store.Context(ctx, d["contextId"].(string))
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{
		{Kind: task.ObsCapabilities, Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)},
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	cursor := int64(2)
	answer := func(outcome, reason string) <-chan error {
		done := make(chan error, 1)
		go func() {
			for deadline := time.Now().Add(hangBound); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				ctl, err := store.Controls(ctx, c.SessionID)
				if err == nil && len(ctl.Steers) > 0 {
					obs := task.Observation{Kind: task.ObsSteer, AttemptID: a.ID,
						Steer: &task.ObservedSteer{MessageID: ctl.Steers[0].Message.ID, Outcome: outcome, Reason: reason}}
					err := store.Import(ctx, c.SessionID, cursor, cursor+1, []task.Observation{obs})
					cursor++
					done <- errors.Join(err, daemonCommits(dir))
					return
				}
			}
			done <- context.DeadlineExceeded
		}()
		return done
	}
	return p, d["taskId"].(string), answer
}
