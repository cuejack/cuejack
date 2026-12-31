package local

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// addTurnAt writes one synthetic executor turn of 1,000 input tokens that
// ended at the time at into d's ledger.
func addTurnAt(t *testing.T, d *fedDaemon, key, at string) {
	t.Helper()
	ctx := context.Background()
	st, err := task.Open(filepath.Join(d.dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tk, err := d.agent().Delegate(ctx, service.DelegateRequest{Originator: "zone-fixture", Key: key, Profile: "fake", Cwd: d.dir, Brief: "synthetic only", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	st.SetIncarnation(ctx, c.SessionID, "inc_"+key)
	a, err := st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	count := func(n int64) harness.TokenCount { return harness.TokenCount{State: harness.TokensReported, Value: n} }
	u := &task.ObservedUsage{State: task.UsageReported, Provider: "fake", TurnUsage: harness.TurnUsage{Decoder: "fake.1", Source: harness.SourceModelUsage,
		Models: []harness.ModelUsage{{Model: "model-a", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn, Input: count(1000), Output: count(0), CacheRead: count(0), CacheWrite: count(0), Reasoning: count(0)}}}}
	if err := st.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Seq: 1, Turn: 1, At: at}, {Kind: task.ObsTurnEnd, Seq: 2, Turn: 1, At: at, StopReason: "end_turn", Usage: u}}); err != nil {
		t.Fatal(err)
	}
}

func dayRecords(a service.UsageAnswer) map[string]int {
	out := map[string]int{}
	for _, g := range a.Groups {
		out[g.Key] = g.Records
	}
	return out
}

// Two real paired daemons whose local zones are a day apart.
func TestFederationUsageZone(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	a.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	b.opts.Config = a.opts.Config
	var mode atomic.Int32
	var mu sync.Mutex
	var asked []string
	base := a.opts.FederationTransport
	a.opts.FederationTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped := base(rt)
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != federation.UsagePath {
				return wrapped.RoundTrip(r)
			}
			mu.Lock()
			asked = append(asked, r.URL.RawQuery)
			mu.Unlock()
			q := r.URL.Query()
			switch {
			case mode.Load() == 1 && q.Has("zone"):
				// A build before zones: a parameter it does not know asks for a
				// shape it does not answer.
				body := `{"error":{"code":"invalid_argument","message":"This machine answers usage in token shape 1 or price shape 2."},"reason":"shape"}`
				return &http.Response{StatusCode: 400, Header: http.Header{"Content-Type": {"application/json"}, federation.HeaderAPI: {"1"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			case mode.Load() == 2:
				// A machine that does not read the zone.
				q.Del("zone")
				r = r.Clone(r.Context())
				r.URL.RawQuery = q.Encode()
			}
			return wrapped.RoundTrip(r)
		})
	}
	a.start()
	b.start()
	// Kiritimati is UTC+14, Etc/GMT+12 is UTC-12: never the same date.
	if err := errors.Join(a.svc.Load().SetLocalZone("Pacific/Kiritimati"), b.svc.Load().SetLocalZone("Etc/GMT+12")); err != nil {
		t.Fatal(err)
	}
	paired := pairNamed(t, a, b, "b")
	idb := b.machineID()
	// 09:59:59 UTC is 23:59:59 on 12 Nov in Kiritimati; one second later
	// is 13 Nov there. Both are 11 Nov in Etc/GMT+12.
	for i, at := range []string{"2026-11-12T09:59:59Z", "2026-11-12T10:00:00Z"} {
		addTurnAt(t, a, "a"+string(rune('0'+i)), at)
		addTurnAt(t, b, "b"+string(rune('0'+i)), at)
	}
	queries := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := asked
		asked = nil
		return out
	}
	same := func(got, want map[string]int) bool {
		if len(got) != len(want) {
			return false
		}
		for k, n := range want {
			if got[k] != n {
				return false
			}
		}
		return true
	}
	all := a.usage(service.UsageQuery{By: service.UsageByDay})
	if q := queries(); all.Zone != "Pacific/Kiritimati" || machineStates(all)[idb] != service.UsageAnswered || !same(dayRecords(all), map[string]int{"2026-11-12": 2, "2026-11-13": 2}) ||
		len(q) != 1 || !strings.Contains(q[0], "zone=Pacific%2FKiritimati") {
		t.Fatalf("A's zone: %q %v %v %v", all.Zone, dayRecords(all), all.Machines, q)
	}
	// B's own owner reads its own local days.
	if own, err := b.owner().Usage(ctx, service.UsageQuery{By: service.UsageByDay, Machines: true, Machine: "this"}); err != nil || own.Zone != "Etc/GMT+12" || !same(dayRecords(own), map[string]int{"2026-11-11": 2}) {
		t.Fatalf("B's local days: %q %v %v", own.Zone, dayRecords(own), err)
	}
	// A zone of the query, and date bounds of that zone.
	named := a.usage(service.UsageQuery{By: service.UsageByDay, Zone: "+10:00", Since: "2026-11-12", Until: "2026-11-13"})
	if q := queries(); named.Zone != "+10:00" || !same(dayRecords(named), map[string]int{"2026-11-12": 4}) || named.Since != "2026-11-11T14:00:00.000000000Z" ||
		len(q) != 1 || !strings.Contains(q[0], "zone=%2B10%3A00") || !strings.Contains(q[0], "since=2026-11-11T14%3A00%3A00.000000000Z") {
		t.Fatalf("a named zone: %q %v %s %v", named.Zone, dayRecords(named), named.Since, q)
	}
	// No day to cut: no zone on the wire, and none in the answer.
	if plain := a.usage(service.UsageQuery{By: service.UsageByModel}); plain.Zone != "" || plain.Total.Records != 4 || strings.Contains(strings.Join(queries(), " "), "zone") {
		t.Fatalf("a read without days: %q %d", plain.Zone, plain.Total.Records)
	}
	// B is a build before zones.
	mode.Store(1)
	for _, prices := range []bool{false, true} {
		old := a.usage(service.UsageQuery{By: service.UsageByDay, Prices: prices})
		if q := queries(); machineStates(old)[idb] != service.UsageNotSupported || old.Coverage != service.UsageCoveragePartial || old.Total.Records != 2 ||
			!same(dayRecords(old), map[string]int{"2026-11-12": 1, "2026-11-13": 1}) || len(q) != 1 {
			t.Fatalf("a build before zones (prices %v): %v %v %v", prices, old.Machines, dayRecords(old), q)
		}
	}
	// Its other reads are as before.
	if plain := a.usage(service.UsageQuery{By: service.UsageByModel, Prices: true}); machineStates(plain)[idb] != service.UsageAnswered || plain.Total.Records != 4 {
		t.Fatalf("a build before zones, no days: %v", plain.Machines)
	}
	queries()
	// B answers UTC days for a request with a zone.
	mode.Store(2)
	if lost := a.usage(service.UsageQuery{By: service.UsageByDay}); machineStates(lost)[idb] != service.UsageUnreadable || lost.Total.Records != 2 || !same(dayRecords(lost), map[string]int{"2026-11-12": 1, "2026-11-13": 1}) {
		t.Fatalf("an answer in another cut: %v %v", lost.Machines, dayRecords(lost))
	}
	mode.Store(0)
	// The route itself: a zone that B cannot use.
	client := linkClient(t, a, b, paired)
	h, err := client.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"?shape=1&by=day&zone=Mars%2FOlympus", "?shape=2&zone=Local", "?shape=1&by=day&zone=%2B15%3A00"} {
		var out json.RawMessage
		err := client.Call(ctx, http.MethodGet, federation.UsagePath+query, h.RuntimeID, "", nil, &out)
		var se *federation.StatusError
		if !errors.As(err, &se) || se.Status != http.StatusBadRequest || se.Reason != federation.UsageReasonZone {
			t.Fatalf("usage%s = %s %v", query, out, err)
		}
	}
}
