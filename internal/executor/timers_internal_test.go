package executor

import (
	"errors"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/task"
)

func TestSessionTimers(t *testing.T) {
	const interval = 200 * time.Millisecond
	type step struct {
		out    outcome
		failed bool
		want   time.Duration
	}
	live := outcome{live: true}
	for name, steps := range map[string][]step{
		"held reads": {{out: live}, {out: live}},
		"no host":    {{out: outcome{}}, {out: outcome{}}},
		"failures": {{failed: true, want: interval}, {failed: true, want: 2 * interval}, {failed: true, out: outcome{starting: true}, want: 4 * interval},
			{failed: true, want: 8 * interval}, {failed: true, want: 16 * interval}, {failed: true, want: retryMax}, {failed: true, want: retryMax},
			{out: live}, {failed: true, want: interval}},
		"starting": {{out: outcome{starting: true}, want: interval}, {out: outcome{starting: true}, want: 2 * interval}, {out: live}},
		"steer":    {{out: outcome{live: true, again: true}, want: interval}, {out: outcome{live: true, again: true}, want: interval}},
	} {
		var tm timers
		for i, s := range steps {
			if got := tm.delay(s.out, s.failed, interval); got != s.want {
				t.Fatalf("%s step %d: delay %s, want %s", name, i, got, s.want)
			}
		}
	}
}

// A pre-wake and a followUp hand-over to a host that does not know the method.
func TestUnknownHostMethodFails(t *testing.T) {
	notFound := &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "unknown method"}
	call := func(time.Duration, string, any, any) error { return notFound }
	d := &driver{opt: Options{Sleepers: NewSleepers()}}
	if err := d.prewake(task.Session{ContextID: "ctx"}, call, "test", nil); !errors.Is(err, notFound) || rpcCode(err) != acp.CodeMethodNotFound {
		t.Fatalf("pre-wake: %v, want the method-not-found refusal", err)
	}
	hold, err := holdFollowUp(task.FollowUpControl{}, func(string, any, any) error { return notFound })
	if rpcCode(err) != acp.CodeMethodNotFound || hold.Held || hold.Reason != "" {
		t.Fatalf("followUp: %+v, %v, want the method-not-found refusal", hold, err)
	}
}
