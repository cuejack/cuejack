package service

import (
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// A waiter that registered and is late or released is Registered,
// so the binder tells it from a session whose waiter never registered.
func TestLivenessTellsLateFromNeverRegistered(t *testing.T) {
	t.Parallel()
	at := time.Now()
	old := at.Add(-2 * task.WaiterTimeout).Format(time.RFC3339Nano)
	for _, c := range []struct {
		o          task.Originator
		registered bool
	}{
		{task.Originator{}, false},
		{task.Originator{Waiter: "w", SeenAt: old}, true},
		{task.Originator{Waiter: "w", SeenAt: old, ReleasedAt: old}, true},
	} {
		if l := liveness(c.o, at); l.Live || l.Registered != c.registered {
			t.Fatalf("%+v: %+v", c.o, l)
		}
	}
	if l := liveness(task.Originator{Waiter: "w", SeenAt: at.Format(time.RFC3339Nano)}, at); !l.Live {
		t.Fatalf("live: %+v", l)
	}
}
