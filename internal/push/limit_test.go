package push

import (
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// limitStatus is a snapshot with the limits given.
func limitStatus(rev string, limits ...service.LimitView) service.Status {
	return service.Status{Revision: rev, Limits: limits}
}

func usageLimit(model, resetsAt string, seen time.Time) service.LimitView {
	return service.LimitView{Provider: "claude", Account: "/Users/someone/.claude-work", Model: model, Kind: task.LimitUsage, Scope: task.ScopeAccount,
		Name: "five_hour", State: service.LimitActive, ResetsAt: resetsAt, SeenAt: task.Stamp(seen), Source: "errorKind",
		Detail: "Claude AI usage limit reached|1763139000 private detail"}
}

// Two models at one reset, a limit that clears and comes back, a rate
// limit, an inactive limit and one that clears within the grace.
func TestLimitReachedPush(t *testing.T) {
	t.Parallel()
	b := newBench(t, true)
	phone := b.device("phone")
	w := New(b.store, b.src, Options{StateDir: b.state, Log: b.log, NewSender: b.apns.sender, Now: b.clock, Zone: time.UTC})
	w.loadKey()
	t.Cleanup(func() { w.sender.Close() })
	start := fixtureAt
	reset := start.Add(80 * time.Minute).UTC().Format(time.RFC3339)
	opus, sonnet := usageLimit("opus", reset, start), usageLimit("sonnet", reset, start.Add(-time.Minute))
	rate := opus
	rate.Kind, rate.Account = task.LimitRate, "/r"
	lifted := opus
	lifted.State, lifted.Account = service.LimitMayBeLifted, "/m"
	st := limitStatus("r1", opus, sonnet, rate, lifted)
	b.run(w, st, start.Add(5*time.Second))
	if rows := b.rows(phone); rows != "" {
		t.Fatalf("a row before the grace: %s", rows)
	}
	b.run(w, st, start.Add(30*time.Second))
	reqs := b.apns.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests, want 1", len(reqs))
	}
	d := decode(t, reqs[0].Payload)
	at := start.Add(80 * time.Minute).UTC().Format("15:04")
	if d.APS.Alert.Title != "Claude" || d.APS.Alert.Body != "Limit reached · resets "+at+" · "+testMachine.Name || d.APS.Level != "active" ||
		d.CJ.Kind != KindLimit || d.CJ.Open != OpenLimits || d.CJ.Handle != "" || len(d.CJ.ID) != 32 {
		t.Fatalf("payload = %s", reqs[0].Payload)
	}
	for _, not := range []string{"opus", "sonnet", "someone", "private", "five_hour", "errorKind"} {
		if strings.Contains(string(reqs[0].Payload), not) {
			t.Fatalf("%q left the machine: %s", not, reqs[0].Payload)
		}
	}
	if got := reqs[0].Header.Get("apns-collapse-id"); got != limitItem(opus) {
		t.Fatalf("collapse id %q", got)
	}
	// Cleared, then refused again with the same reset: no second push.
	b.run(w, limitStatus("r2"), start.Add(time.Minute))
	b.run(w, limitStatus("r3", opus), start.Add(2*time.Minute))
	if n := len(b.apns.requests()); n != 1 {
		t.Fatalf("%d requests after the limit came back, want 1", n)
	}
	// A new reset time is a new item.
	next := usageLimit("opus", start.Add(6*time.Hour).UTC().Format(time.RFC3339), start.Add(3*time.Minute))
	b.run(w, limitStatus("r4", next), start.Add(4*time.Minute))
	if n := len(b.apns.requests()); n != 2 {
		t.Fatalf("%d requests after a new reset, want 2", n)
	}
	// One that clears within the grace sends nothing.
	gone := usageLimit("opus", start.Add(9*time.Hour).UTC().Format(time.RFC3339), start.Add(10*time.Minute))
	b.run(w, limitStatus("r5", gone), start.Add(10*time.Minute+5*time.Second))
	b.run(w, limitStatus("r6"), start.Add(10*time.Minute+40*time.Second))
	if n := len(b.apns.requests()); n != 2 {
		t.Fatalf("%d requests after a limit cleared in its grace, want 2", n)
	}
}

func TestLimitAlertWords(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 14, 15, 30, 0, 0, time.UTC)
	far := usageLimit("", "2026-11-17T09:00:00Z", now)
	if a := limitAlert(far, time.UTC, now); a.State != "Limit reached · resets Tue 09:00" || a.Urgent || a.Open != OpenLimits {
		t.Fatalf("alert = %+v", a)
	}
	// No reset time: it says so, and when the limit was seen.
	if a := limitAlert(usageLimit("", "", now), time.UTC, now); a.State != "Limit reached · reset time unknown · seen 15:30" {
		t.Fatalf("alert = %+v", a)
	}
	old := usageLimit("", "", now)
	old.SeenAt = "2026-11-12T09:00:00Z"
	if a := limitAlert(old, time.UTC, now); a.State != "Limit reached · reset time unknown · seen Thu 09:00" {
		t.Fatalf("alert = %+v", a)
	}
}
