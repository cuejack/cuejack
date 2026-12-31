package local

import (
	"bytes"
	"cmp"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/wire"
)

// Two real paired daemons, b answering as a build of another wire
// version.
func TestFederationWireVersion(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	b.opts.Config = a.opts.Config
	var peer, sent atomic.Value // b's wire version as its answers name it; the version a's requests name
	peer.Store("")
	sent.Store("")
	var refused atomic.Int32
	base := a.opts.FederationTransport
	a.opts.FederationTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped := base(rt)
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if v := sent.Load().(string); v != "" {
				r.Header.Set(federation.HeaderAPI, v)
			}
			res, err := wrapped.RoundTrip(r)
			if err != nil {
				return res, err
			}
			if res.StatusCode == http.StatusUpgradeRequired && res.Header.Get(federation.HeaderAPI) == federation.API {
				refused.Add(1)
			}
			v := peer.Load().(string)
			if v == "" {
				return res, nil
			}
			res.Header.Set(federation.HeaderAPI, v)
			if r.URL.Path == federation.UsagePath && v == "1" && res.StatusCode == http.StatusOK {
				// The build before wrote neededOwner in every delegated work
				// (the health read already refuses it).
				body, _ := io.ReadAll(res.Body)
				res.Body.Close()
				body = bytes.Replace(body, []byte(`"delegation":{`), []byte(`"delegation":{"neededOwner":0,`), 1)
				res.Body = io.NopCloser(bytes.NewReader(body))
			}
			return res, nil
		})
	}
	a.start()
	b.start()
	pairNamed(t, a, b, "b")
	at := time.Now().UTC().Format(time.RFC3339)
	addTurnAt(t, a, "a0", at)
	addTurnAt(t, b, "b0", at)
	sel := usageview.Selection{Period: usageview.Period7, By: service.UsageByMachine}
	read := func(seq int64) usageview.View {
		t.Helper()
		v, err := a.owner().UsageView(ctx, sel, seq)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := read(1); v.Figure.Exact != "2,000" || len(v.Away) != 0 {
		t.Fatalf("one version: %s %+v", v.Figure.Exact, v.Away)
	}
	for _, c := range []struct{ peer, state, line string }{
		{"1", service.UsageNotSupported, "b needs a newer Cuejack"},
		{"", service.UsageNotSupported, "b needs a newer Cuejack"}, // no number: older
		{strconv.Itoa(wire.Version + 1), service.UsageNewer, "b runs a newer Cuejack: update this computer"},
	} {
		peer.Store(cmp.Or(c.peer, "none"))
		v := read(2)
		if v.Figure.Exact != "1,000" || len(v.Away) != 1 || v.Away[0].Line != c.line || v.Machines[1].State != c.state {
			t.Fatalf("b of wire %q: figure %s away %+v machines %+v", c.peer, v.Figure.Exact, v.Away, v.Machines)
		}
	}
	peer.Store("")
	if v := read(3); v.Figure.Exact != "2,000" || len(v.Away) != 0 {
		t.Fatalf("after b's install: %s %+v", v.Figure.Exact, v.Away)
	}
	// b refuses a's request of another version before it reads it.
	sent.Store("1")
	v := read(4)
	if refused.Load() == 0 || !strings.Contains(v.Away[0].Line, "b ") {
		t.Fatalf("b did not refuse a request of wire 1: %d %+v", refused.Load(), v.Away)
	}
}

// B commits a send and its answer names another wire version: a 200, a
// 426 with no version, a 426 whose body is cut. None is proof that nothing
// ran, so the forward is unknown and settles by its key once B answers
// this version.
func TestFederationOtherVersionWriteIsUnknown(t *testing.T) {
	pairParallel(t)
	for _, mode := range []string{"other-version", "426-no-version", "426-cut"} {
		t.Run(mode, func(t *testing.T) { otherVersionWrite(t, mode) })
	}
}

// otherVersionWrite is one answer of another version to a send that B
// committed: the 200, and two 426 replays.
func otherVersionWrite(t *testing.T, mode string) {
	r := newMsgRun(t)
	onB := func() int { return len(r.b.messageNotices("claude:sb")) }
	r.a.faults.setBlind(mode, federation.SendPath)
	got, err := r.send("k1", "one", "queue")
	if err != nil || got.Status != task.ForwardSending || onB() != 1 || r.a.faults.count() != 1 {
		t.Fatalf("the answer of another version: %+v %v, %d on b, %d sent", got, err, onB(), r.a.faults.count())
	}
	r.a.faults.setOn("", federation.SendPath)
	eventually(t, "the drain to settle k1", func() bool {
		got, err = r.send("k1", "one", "queue")
		return err == nil && got.Deduplicated && got.Status != task.ForwardSending
	})
	if r.a.faults.count() != 0 || onB() != 1 || got.Status == task.ForwardRefused {
		t.Fatalf("after the settle: %+v, %d sent again, %d on b", got, r.a.faults.count(), onB())
	}
	for _, n := range r.a.pending("claude:sa") {
		if n.Kind == task.NoticeUndeliverable {
			t.Fatalf("the sender was told of a failure: %+v", n)
		}
	}
}
