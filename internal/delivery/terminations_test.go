package delivery

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

var terminatedID = regexp.MustCompile(`^msg_terminated_[0-9a-f]{32}$`)

// A subscription whose handle ends is told once, with a control
// webhook-id the ledger made (msg_terminated_ and 128 random bits, the
// same on every attempt), retried as a push, then its row goes; another
// end's id never removes it. One that had expired is not told; one past
// its horizon goes without a POST; a stale list never sends a finished
// one again.
func TestTerminations(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, opt PushOptions, expired bool) (*channelEnv, *channels) {
		e := startChannel(t)
		c, _ := outboxOf(t, e, opt)
		if expired {
			e.expireAt(time.Now().Add(-time.Minute))
		}
		if _, _, err := e.store.RevokeGrant(context.Background(), e.grant); err != nil {
			t.Fatal(err)
		}
		return e, c
	}
	pass := func(c *channels) {
		c.terminations()
		c.pushes.Wait()
	}
	rows := func(t *testing.T, e *channelEnv) []task.Terminated {
		t.Helper()
		l, err := e.store.Terminations(context.Background(), 16)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	t.Run("once", func(t *testing.T) {
		e, c := setup(t, PushOptions{}, false)
		l := rows(t, e)
		if len(l) != 1 || !terminatedID.MatchString(l[0].MessageID) {
			t.Fatalf("the termination: %+v", l)
		}
		if err := e.store.EndTerminated(context.Background(), l[0].ID, "msg_terminated_00000000000000000000000000000000"); err != nil || len(rows(t, e)) != 1 {
			t.Fatalf("another id removed it: %v", err)
		}
		pass(c)
		pass(c)
		if got := e.ch.terminations(); len(got) != 1 || got[0] != l[0].MessageID || len(rows(t, e)) != 0 {
			t.Fatalf("sent %v, rows %d", got, len(rows(t, e)))
		}
		// A list read before the end, handed on after it: nothing is sent.
		c.terminate(l[0].ID+"\n"+l[0].MessageID, l[0], &ending{running: true})
		if got := e.ch.terminations(); len(got) != 1 {
			t.Fatalf("a stale list sent it again: %v", got)
		}
	})
	t.Run("retry", func(t *testing.T) {
		e, c := setup(t, PushOptions{FirstRetry: time.Nanosecond}, false)
		e.ch.terminateErrs = []error{errors.New("HTTP 503")}
		pass(c)
		if len(rows(t, e)) != 1 {
			t.Fatal("a failed send ended it")
		}
		pass(c)
		if got := e.ch.terminations(); len(got) != 2 || got[0] != got[1] || len(rows(t, e)) != 0 {
			t.Fatalf("sent %v, rows %d", got, len(rows(t, e)))
		}
	})
	t.Run("expired", func(t *testing.T) {
		e, c := setup(t, PushOptions{}, true)
		pass(c)
		if got := e.ch.terminations(); len(got) != 0 || len(rows(t, e)) != 0 {
			t.Fatalf("an expired subscription was told: %v", got)
		}
	})
	t.Run("horizon", func(t *testing.T) {
		e, c := setup(t, PushOptions{Horizon: time.Nanosecond}, false)
		pass(c)
		if got := e.ch.terminations(); len(got) != 0 || len(rows(t, e)) != 0 {
			t.Fatalf("past its horizon: sent %v, rows %d", got, len(rows(t, e)))
		}
	})
}
