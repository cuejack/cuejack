package route

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type boundChannel struct{ closed atomic.Bool }

func (c *boundChannel) Close() error { c.closed.Store(true); return nil }

// The last step looks at the race's bound itself. A claimant whose attempts
// are all joined is installed just before the bound and not at or after it,
// also when the race's loop never saw the timer.
func TestInstallAtTheBound(t *testing.T) {
	for _, age := range []time.Duration{RaceTimeout - time.Nanosecond, RaceTimeout, RaceTimeout + time.Nanosecond} {
		t.Run(age.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				mem := NewMemory()
				tk, _ := mem.begin("peer", []string{"a"})
				c := &boundChannel{}
				a := &attempt[*boundChannel]{cand: Candidate[*boundChannel]{Kind: KindDirect, Host: "a"},
					started: true, returned: true, joined: true, asked: true, held: true, val: c}
				r := &race[*boundChannel]{mem: mem, peer: "peer", ticket: tk, attempts: []*attempt[*boundChannel]{a}, winner: a}
				res, err := r.install(context.Background(), time.Now().Add(-age))
				if age < RaceTimeout {
					if err != nil || res.Channel != c || c.closed.Load() {
						t.Fatalf("before the bound: channel %v, error %v, closed %v; want it installed", res.Channel, err, c.closed.Load())
					}
					return
				}
				if !errors.Is(err, ErrTimeout) || res.Channel != nil || !c.closed.Load() {
					t.Fatalf("at %s: channel %v, error %v, closed %v; want ErrTimeout and the channel closed", age, res.Channel, err, c.closed.Load())
				}
				if s, _ := mem.Streak("peer", "a"); s != 0 {
					t.Fatalf("streak %d: a claimant that came too late is no failure of its address", s)
				}
			})
		})
	}
}
