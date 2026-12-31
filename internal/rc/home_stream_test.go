package rc_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

// nowOf is the now line of task id in a view's Home rows.
func nowOf(t *testing.T, body []byte, id string) string {
	t.Helper()
	var v rc.View
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	for _, r := range v.Repos {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				for _, tk := range a.Tasks {
					if tk.TaskID == id && tk.Now != nil {
						return tk.Now.Text
					}
				}
			}
		}
	}
	return ""
}

func TestHomeActivityReachesStatusStream(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	tk, ses, _ := r.work("k1")
	r.observe(ses, line(t, task.ObsActivity, "message: first", host.Entry{Kind: "message", Text: "First line\nmore"}))
	conn, err := direct(r.url, "", priv, r.mac)
	if err != nil {
		t.Fatal(err)
	}
	p := newPeer(t, conn)
	p.send(relay.Sub{Stream: relay.StreamStatus})
	first := p.event(relay.StreamStatus)
	if got := nowOf(t, first.Body, tk.ID); got != "First line" {
		t.Fatalf("first now %q", got)
	}
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: first.Seq})
	// Only activity: the semantic revision stays, the delivery cursor moves.
	r.observe(ses, line(t, task.ObsActivity, "message: second", host.Entry{Kind: "message", Text: "Second line"}))
	second := p.event(relay.StreamStatus)
	if got := nowOf(t, second.Body, tk.ID); got != "Second line" || second.Cursor == first.Cursor {
		t.Fatalf("second now %q cursor %s then %s", got, first.Cursor, second.Cursor)
	}
	if strings.SplitN(first.Cursor, ".", 2)[0] != strings.SplitN(second.Cursor, ".", 2)[0] {
		t.Fatalf("the ledger revision moved: %s then %s", first.Cursor, second.Cursor)
	}
	p.send(relay.Ack{Stream: relay.StreamStatus, Seq: second.Seq})
	// Resubscription compares the same cursor.
	for _, tc := range []struct {
		cursor string
		body   bool
	}{{second.Cursor, false}, {first.Cursor, true}} {
		c2, err := direct(r.url, "", priv, r.mac)
		if err != nil {
			t.Fatal(err)
		}
		p2 := newPeer(t, c2)
		p2.send(relay.Sub{Stream: relay.StreamStatus, Epoch: first.Epoch, Cursor: tc.cursor})
		e := p2.event(relay.StreamStatus)
		if (len(e.Body) > 0) != tc.body || e.Cursor != second.Cursor {
			t.Fatalf("resubscribe at %s: body %d cursor %s", tc.cursor, len(e.Body), e.Cursor)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A device that holds a cursor from before fresh thought-only activity gets
// the snapshot on resubscription, with the newer activity time its clock runs
// from.
func TestThoughtLivenessResubscription(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	priv := genKey(t)
	r.pairKey("phone", priv)
	tk, ses, _ := r.work("k1")
	thought := func(ago time.Duration) task.Observation {
		o := line(t, task.ObsActivity, "thought: thinking", host.Entry{Kind: "thought", Text: "thinking"})
		o.At = time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)
		return o
	}
	r.observe(ses, thought(11*time.Minute))
	subscribe := func(cursor, epoch string) relay.Event {
		t.Helper()
		conn, err := direct(r.url, "", priv, r.mac)
		if err != nil {
			t.Fatal(err)
		}
		p := newPeer(t, conn)
		p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: epoch, Cursor: cursor})
		return p.event(relay.StreamStatus)
	}
	first := subscribe("", "")
	if nowOf(t, first.Body, tk.ID) != "" {
		t.Fatal("a thought became a now line")
	}
	r.observe(ses, thought(0))
	again := subscribe(first.Cursor, first.Epoch)
	if len(again.Body) == 0 || again.Cursor == first.Cursor {
		t.Fatalf("resubscribe at the stale cursor: body %d cursor %s", len(again.Body), again.Cursor)
	}
	if strings.SplitN(first.Cursor, ".", 2)[0] != strings.SplitN(again.Cursor, ".", 2)[0] {
		t.Fatalf("the ledger revision moved: %s then %s", first.Cursor, again.Cursor)
	}
}
