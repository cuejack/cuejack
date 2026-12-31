package rc_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

// bodyRoutes reads the routes field of a stream event's body; has says
// whether the body has the field.
func bodyRoutes(t *testing.T, body []byte) (routes []string, has bool) {
	t.Helper()
	var v map[string]json.RawMessage
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("body: %v", err)
	}
	raw, has := v["routes"]
	if has {
		if err := json.Unmarshal(raw, &routes); err != nil {
			t.Fatalf("routes: %v", err)
		}
	}
	return routes, has
}

func TestRoutesOnEmptyAnswer(t *testing.T) {
	t.Parallel()
	want := []string{"wss://mini.tail1234.ts.net", "wss://mini.example:8443"}
	for _, mk := range routes(t, rigOptions{routes: want}) {
		rt := mk()
		t.Run(rt.name, func(t *testing.T) {
			r := rt.r
			priv := genKey(t)
			r.pairKey("phone", priv)
			_, ses, _ := r.work("k1")
			executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
			r.observe(ses, line(t, task.ObsActivity, "message: hi", host.Entry{Kind: "message", Text: "hello"}))
			connect := func() *peer {
				conn, err := rt.open(priv)
				if err != nil {
					t.Fatal(err)
				}
				return newPeer(t, conn)
			}
			p := connect()
			p.send(relay.Sub{Stream: relay.StreamStatus})
			status := p.event(relay.StreamStatus)
			if got, _ := bodyRoutes(t, status.Body); !status.Answer || !slices.Equal(got, want) {
				t.Fatalf("the first status answer names %v, want %v", got, want)
			}
			// The status event is not acked yet, so no other one comes
			// before the conversation's answer (window 1).
			p.send(relay.Sub{Stream: relay.StreamConversation, Handle: executor})
			conv := p.event(relay.StreamConversation)
			if got, _ := bodyRoutes(t, conv.Body); !conv.Answer || !slices.Equal(got, want) {
				t.Fatalf("the conversation answer names %v, want %v", got, want)
			}
			p.send(relay.Ack{Stream: relay.StreamStatus, Seq: status.Seq})
			// A later event of the stream is no answer and names no routes.
			r.work("k2")
			next := p.event(relay.StreamStatus)
			if _, has := bodyRoutes(t, next.Body); next.Answer || has {
				t.Fatalf("a later status event has routes: answer=%v", next.Answer)
			}
			p.conn.Close(context.Background(), relay.CloseNormal)

			// At this epoch's cursor: no body, the same epoch. The device
			// keeps what the body of this epoch named. The fixture's work
			// can still move the cursor: a body then brings the device to
			// the newer one, as a real device, and it subscribes again.
			p = connect()
			cursor, empty := next.Cursor, false
			for range 8 {
				p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: next.Epoch, Cursor: cursor})
				e := p.event(relay.StreamStatus)
				if !e.Answer || e.Reset || e.Epoch != status.Epoch {
					t.Fatalf("the answer at the cursor: answer %v, reset %v, epoch %q", e.Answer, e.Reset, e.Epoch)
				}
				if len(e.Body) == 0 {
					empty = e.Cursor == cursor
					break
				}
				if got, _ := bodyRoutes(t, e.Body); !slices.Equal(got, want) {
					t.Fatalf("an answer behind the cursor names %v, want %v", got, want)
				}
				cursor = e.Cursor
			}
			if !empty {
				t.Fatal("no answer without a body at the current cursor")
			}
			// A snapshot of an older epoch: a body, with the routes.
			p.send(relay.Sub{Stream: relay.StreamStatus, Epoch: "old", Cursor: cursor})
			e := p.event(relay.StreamStatus)
			if got, _ := bodyRoutes(t, e.Body); !e.Answer || !e.Reset || !slices.Equal(got, want) {
				t.Fatalf("the answer to an older epoch names %v (reset %v)", got, e.Reset)
			}
		})
	}
}

func TestRoutesFixedForTheEpoch(t *testing.T) {
	t.Parallel()
	r := newRigWith(t, rigOptions{routes: []string{"wss://mini.example"}})
	func() {
		defer func() {
			if recover() == nil {
				t.Error("a second SetAdvertisedRoutes did not panic")
			}
		}()
		r.server.SetAdvertisedRoutes([]string{"wss://other.example"})
	}()
	priv := genKey(t)
	r.pairKey("phone", priv)
	answer := func(r *rig) relay.Event {
		conn, err := direct(r.url, "", priv, r.mac)
		if err != nil {
			t.Fatal(err)
		}
		p := newPeer(t, conn)
		p.send(relay.Sub{Stream: relay.StreamStatus})
		return p.event(relay.StreamStatus)
	}
	if got, _ := bodyRoutes(t, answer(r).Body); !slices.Equal(got, []string{"wss://mini.example"}) {
		t.Fatalf("after the refused second set the answer names %v", got)
	}
	// The caller's slice is not the server's: a later write to it changes
	// nothing.
	mine := []string{"wss://a.example"}
	s := rc.New(plugins, nil, 0, nil)
	s.SetAdvertisedRoutes(mine)
	mine[0] = "wss://b.example"
	if got := rc.AdvertisedRoutes(s); !slices.Equal(got, []string{"wss://a.example"}) {
		t.Fatalf("the server's routes follow the caller's slice: %v", got)
	}

	none := newRigWith(t, rigOptions{})
	none.pairKey("phone", priv)
	if _, has := bodyRoutes(t, answer(none).Body); has {
		t.Fatal("a server that advertises nothing sent the routes field")
	}
}
