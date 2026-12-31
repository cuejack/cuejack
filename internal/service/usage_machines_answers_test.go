package service

// Each failed before the fix; where the fix changed a
// contract (the request for the read across machines, an answer's
// history and ranges), the probe asks and answers in the new contract.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/task"
)

func TestUsagePeersAreActivePairings(t *testing.T) {
	t.Parallel()
	ms := []task.Machine{
		{MachineID: "self", State: "active", Scopes: task.Scopes{View: true}},
		{MachineID: "b", PairingID: "old", Name: "old", State: "revoked"},
		{MachineID: "b", PairingID: "new", Name: "new", State: "active"},
		{MachineID: "c", State: "active", Scopes: task.Scopes{View: true}},
	}
	ps := usagePeers("self", ms)
	if len(ps) != 2 || ps[0].PairingID != "new" || ps[1].MachineID != "c" {
		t.Fatalf("%+v", ps)
	}
}

// requiredMembers lists the members that the encoder always writes for
// t: the JSON paths of the fields without omitempty, through structs,
// embedded structs, pointers to structs and the first element of a
// slice. It is taken from the Go type, as the reader's rule is. nullable
// holds those whose value can be null (a pointer: a sum that no record
// reported).
func requiredMembers(t reflect.Type, at []string, out *[][]string, nullable map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		if t.Kind() == reflect.Slice {
			at = append(append([]string{}, at...), "0")
		}
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			requiredMembers(f.Type, at, out, nullable)
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		path := append(append([]string{}, at...), name)
		if !strings.Contains(opts, "omitempty") {
			*out = append(*out, path)
			nullable[strings.Join(path, ".")] = f.Type.Kind() == reflect.Pointer
		}
		requiredMembers(f.Type, path, out, nullable)
	}
}

// mutate applies change to the member at path of a decoded document and
// reports whether the document has that member.
func mutate(doc any, path []string, change func(parent map[string]any, name string)) bool {
	for i, name := range path {
		switch v := doc.(type) {
		case map[string]any:
			if _, ok := v[name]; !ok {
				return false
			}
			if i == len(path)-1 {
				change(v, name)
				return true
			}
			doc = v[name]
		case []any:
			if len(v) == 0 {
				return false
			}
			doc = v[0]
		default:
			return false
		}
	}
	return false
}

// The table is every required member of the Go type, in a real answer of this
// build, removed, nulled and given another type; then the ranges and what
// follows from them.
func TestUsageMalformedWhole(t *testing.T) {
	t.Parallel()
	svc, s, _ := openBoth(t)
	usageTurn(t, s, delegate(t, svc, "me", "k"), reported(row("m", 30, 2)), false)
	usageTurn(t, s, delegate(t, svc, "me", "k2"), reported(row("m2", 3, 2)), false)
	reportItems(t, svc, "fake:s1", joinedItem("one", "2026-01-12T10:00:00Z", "m", "turn", "", 8, 2))
	since := "2026-01-01T00:00:00.000000000Z"
	q := federation.UsageQuery{Since: since, By: UsageByModel, Limit: 1}
	raw, err := svc.LinkUsage(context.Background(), viewGrant, "1", UsageQuery{Since: since, By: UsageByModel, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	id := machineID(t, s)
	good, err := readPeerUsage(raw, id, q)
	if err != nil || good.Rest == nil || good.GroupsCut == nil || len(good.Groups) != 1 || len(good.NotCounted) == 0 || len(good.Machines[0].Ranges) != 4 {
		t.Fatalf("the real answer: %+v %v", good, err)
	}
	var required [][]string
	nullable := map[string]bool{}
	requiredMembers(reflect.TypeOf(UsageAnswer{}), []string{"answer"}, &required, nullable)
	// The delegated work is not asked here; its members have their own
	// table (TestDelegationMalformedWhole).
	required = slices.DeleteFunc(required, func(p []string) bool { return len(p) > 1 && p[1] == "delegation" })
	required = append(required, []string{"shape"}, []string{"answer"})
	tried := 0
	for _, path := range required {
		for what, change := range map[string]func(map[string]any, string){
			"removed": func(p map[string]any, name string) { delete(p, name) },
			"null":    func(p map[string]any, name string) { p[name] = nil },
			"another type": func(p map[string]any, name string) {
				if _, ok := p[name].(string); ok {
					p[name] = 7
				} else {
					p[name] = "seven"
				}
			},
		} {
			var doc any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if what == "null" && nullable[strings.Join(path, ".")] {
				continue // null is a value of this member: no record reported the kind
			}
			if !mutate(doc, path, change) {
				continue // not in this answer (a member of an absent optional part)
			}
			tried++
			b, _ := json.Marshal(doc)
			if got, err := readPeerUsage(b, id, q); !errors.Is(err, errUsageUnreadable) {
				t.Errorf("%s %s was read: total %+v, %v", strings.Join(path, "."), what, got.Total, err)
			}
		}
	}
	if len(required) < 40 || tried < 3*len(required)/2 {
		t.Fatalf("%d required members, %d mutations tried", len(required), tried)
	}
	// The ranges are those of the selection, and the coverage follows.
	edit := func(change func(m map[string]any)) []byte {
		var doc map[string]any
		json.Unmarshal(raw, &doc)
		change(doc["answer"].(map[string]any)["machines"].([]any)[0].(map[string]any))
		b, _ := json.Marshal(doc)
		return b
	}
	ranges := func(m map[string]any) []any { return m["ranges"].([]any) }
	for what, b := range map[string][]byte{
		"another turn range": edit(func(m map[string]any) {
			m["ranges"] = []any{map[string]any{"source": "turn_rows", "since": "2099-01-01T00:00:00.000000000Z", "until": ""}}
		}),
		"a later since":               edit(func(m map[string]any) { ranges(m)[0].(map[string]any)["since"] = "2026-06-01T00:00:00.000000000Z" }),
		"an until":                    edit(func(m map[string]any) { ranges(m)[3].(map[string]any)["until"] = "2026-06-01T00:00:00.000000000Z" }),
		"a source left out":           edit(func(m map[string]any) { m["ranges"] = ranges(m)[:3] }),
		"no session source":           edit(func(m map[string]any) { m["ranges"] = append(ranges(m)[:2:2], ranges(m)[3]) }),
		"complete before the capture": edit(func(m map[string]any) { m["coverage"] = UsageCoverageComplete }),
		"no history":                  edit(func(m map[string]any) { delete(m, "history") }),
		"no capture start":            edit(func(m map[string]any) { delete(m, "capturedSince") }),
	} {
		if _, err := readPeerUsage(b, id, q); !errors.Is(err, errUsageUnreadable) {
			t.Errorf("%s was read: %v", what, err)
		}
	}
	// The reviewer's smallest wrong shape.
	if _, err := readPeerUsage([]byte(`{"shape":1,"answer":{"machines":[{"id":"`+id+`","state":"answered","coverage":"complete"}]}}`), id, federation.UsageQuery{}); !errors.Is(err, errUsageUnreadable) {
		t.Errorf("the smallest wrong shape was read: %v", err)
	}
}

// B answers from another history (a ledger put back: the same machine id, a
// new history epoch).
func TestUsageOldEpochNotSilentlyCovered(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, store, m, h := viewWorkerFixture(t, true)
	// A committed delegation with the creation time that B gave its
	// task, as every receipt carries it: long before B's answer.
	f, _, err := store.CreateForward(ctx, m.PairingID, "o", "ref", task.ReceiptDelegate, strings.Repeat("a", 64), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitControl(ctx, f.ID, task.Confirmed{TaskID: remoteTask, ContextID: "ctx_remote", Epoch: m.AcceptedEpoch, Version: 1,
		Detail: json.RawMessage(`{"state":"working","createdAt":"2022-01-01T00:00:00.000000000Z"}`)}, nil); err != nil {
		t.Fatal(err)
	}
	n := func(a UsageAnswer) int {
		for _, x := range a.NotCounted {
			if x.Source == NotCountedRemoteDelegations && x.Machine == m.MachineID {
				return *x.Count
			}
		}
		return 0
	}
	// A restored older history can retain its capture start and session baseline,
	// but not the work committed in a later epoch. The same machine id remains.
	early := "2020-01-01T00:00:00.000000000Z"
	since := "2021-01-01T00:00:00.000000000Z"
	query := UsageQuery{Machines: true, Since: since}
	a := UsageAnswer{Since: since, NotCounted: []NotCounted{}, Machines: []UsageMachine{{ID: m.MachineID, State: UsageAnswered, Coverage: UsageCoverageComplete,
		History: h.Epoch, AsOf: task.Stamp(time.Now()), CapturedSince: early, ItemsSince: early, Ranges: usageRanges(since, "", early, early, true)}}}
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case federation.HealthPath:
			return answer(200, h), nil
		case federation.UsagePath:
			return answer(200, json.RawMessage(linkUsageBody(a))), nil
		}
		return nil, fmt.Errorf("unexpected route %s", r.URL)
	})
	// Negative control: when B has no answer the known remote delegation stays.
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == federation.HealthPath {
			return answer(200, h), nil
		}
		return nil, fmt.Errorf("away")
	})
	before, e := svc.Usage(ctx, Owner, query)
	if e != nil || n(before) != 1 {
		t.Fatalf("control: %d %v", n(before), e)
	}
	// Control: the history that took the delegation answers.
	svc.links = nil
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == federation.HealthPath {
			return answer(200, h), nil
		}
		return answer(200, json.RawMessage(linkUsageBody(a))), nil
	})
	same, e := svc.Usage(ctx, Owner, query)
	if e != nil || len(same.Machines) != 2 || same.Machines[1].State != UsageAnswered || n(same) != 0 || same.Machines[1].HistoryChanged {
		t.Fatalf("the same history: %+v %+v %v", same.Machines, same.NotCounted, e)
	}
	h.Epoch = "hep_" + strings.Repeat("f", 32)
	a.Machines[0].History = h.Epoch
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == federation.HealthPath {
			return answer(200, h), nil
		}
		return answer(200, json.RawMessage(linkUsageBody(a))), nil
	})
	svc.links = nil
	got, e := svc.Usage(ctx, Owner, query)
	if e != nil {
		t.Fatal(e)
	}
	now, _ := store.MachineByRef(ctx, m.PairingID)
	t.Logf("old epoch=%s accepted epoch=%s total records=%d peer=%+v notCounted=%+v", m.AcceptedEpoch, now.AcceptedEpoch, got.Total.Records, got.Machines[1], got.NotCounted)
	if len(got.Machines) != 2 || got.Machines[1].State != UsageAnswered {
		t.Fatalf("peer did not answer: %+v", got.Machines)
	}
	if n(got) != 1 {
		t.Fatal("the answered restored history hid a delegation absent from that history")
	}
	if !got.Machines[1].HistoryChanged || got.Machines[1].History != h.Epoch || got.Machines[0].HistoryChanged {
		t.Fatalf("the entry does not say that its history changed: %+v", got.Machines)
	}
	for _, x := range got.NotCounted {
		if x.Source == NotCountedRemoteDelegations && x.History != m.AcceptedEpoch {
			t.Fatalf("the delegation names history %s, it went to %s", x.History, m.AcceptedEpoch)
		}
	}
}

func TestUsageNativeSessionPrivacy(t *testing.T) {
	t.Parallel()
	svc, s, _ := openBoth(t)
	ctx := context.Background()
	reportItems(t, svc, "fake:s1", joinedItem("one", "2026-01-12T10:00:00Z", "m", "turn", "", 8, 2))
	g := viewGrant
	g.ID = "grant_read"
	st, err := svc.LinkView(ctx, g, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(st.Status), "fake:s1") {
		t.Fatal("control: native session was already in status")
	}
	agents, _, err := s.Agents(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if a.Originator == "fake:s1" {
			detail, e := svc.LinkAgent(ctx, g, a.Handle)
			if e != nil {
				t.Fatal(e)
			}
			b, _ := json.Marshal(detail)
			if strings.Contains(string(b), "fake:s1") || detail.NativeKey != "" {
				t.Fatalf("control: native session already in agent: %s", b)
			}
		}
	}
	if raw, err := svc.LinkUsage(ctx, g, "1", UsageQuery{By: UsageBySession}); !isCode(err, InvalidArgument) || raw != nil {
		t.Fatalf("by session over the route = %s %v", raw, err)
	}
	for _, by := range []string{"", UsageByMachine, UsageByDay, UsageByRepository, UsageByHarness, UsageByModel, UsageByUse, UsageByTask} {
		raw, err := svc.LinkUsage(ctx, g, "1", UsageQuery{By: by})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "fake:s1") || strings.Contains(string(raw), `"s1"`) {
			t.Fatalf("view usage by %q newly exports native session key: %s", by, raw)
		}
	}
}

func TestUsageCutGroupWhole(t *testing.T) {
	t.Parallel()
	a, sa := openTokenUsage(t)
	b, sb := tokenUsageOn(t, otherMachine(t))
	for _, p := range []struct {
		svc        *Service
		s          *task.Store
		key, model string
		n          int64
	}{{a, sa, "a0", "m0", 10}, {b, sb, "b0", "m0", 100}, {b, sb, "b1", "m1", 200}} {
		usageTurn(t, p.s, delegate(t, p.svc, "me", p.key), reported(row(p.model, p.n, 1)), false)
	}
	full := mergedOf(UsageByModel, 0, selfPart(t, a, UsageByModel), peerPart(t, b, sb, federation.UsageQuery{By: UsageByModel, Limit: 200}))
	for _, g := range full.Groups {
		if g.Key == "m0" && (tokensOf(g.Input) != 110 || g.Input.Partial) {
			t.Fatal("uncut control", g)
		}
	}
	cut := mergedOf(UsageByModel, 0, selfPart(t, a, UsageByModel), peerPart(t, b, sb, federation.UsageQuery{By: UsageByModel, Limit: 1}))
	idb := machineID(t, sb)
	for _, g := range cut.Groups {
		if g.Key == "m0" && !g.Input.Partial {
			t.Fatalf("m0 input=%d partial=%v; full input=110, unsplit=%+v", tokensOf(g.Input), g.Input.Partial, cut.GroupsCut)
		}
		switch g.Key {
		case "m0":
			if !g.Lacking || !g.Output.Partial || !g.CacheWrite.Partial || tokensOf(g.Input) != 10 {
				t.Fatalf("m0 = %+v", g)
			}
		case "m1":
			if g.Lacking || g.Input.Partial || tokensOf(g.Input) != 200 {
				t.Fatalf("m1, which b showed, = %+v", g)
			}
		}
	}
	if len(cut.Machines) != 2 || cut.Machines[0].GroupsCut || !cut.Machines[1].GroupsCut || cut.Machines[1].ID != idb {
		t.Fatalf("the machine that cut is not named: %+v", cut.Machines)
	}
	if len(cut.Groups) != 2 || cut.Rest == nil || cut.Rest.Input.Partial || tokensOf(cut.Rest.Input) != 100 || tokensOf(cut.Total.Input) != 310 || cut.Total.Input.Partial {
		t.Fatalf("groups %+v rest %+v total %+v", cut.Groups, cut.Rest, cut.Total.Input)
	}
	// The merged answer's own cut moves a lacking group into the rest:
	// the rest then holds both parts of it and is not marked.
	one := mergedOf(UsageByModel, 1, selfPart(t, a, UsageByModel), peerPart(t, b, sb, federation.UsageQuery{By: UsageByModel, Limit: 1}))
	if len(one.Groups) != 1 || one.Groups[0].Key != "m1" || one.Groups[0].Lacking || one.Rest.Input.Partial || tokensOf(one.Rest.Input) != 110 {
		t.Fatalf("limit 1: groups %+v rest %+v", one.Groups, one.Rest)
	}
}

// Of 17 paired machines, 16 are asked at once and one is not asked. Each call
// waits until 16 calls are in flight together, so calls made one after another
// never get there. That a hung call is slow at the bound is
// TestFederationUsageBoundedWait's (internal/local).
func TestUsageAsksAtMost16MachinesAtOnce(t *testing.T) {
	t.Parallel()
	svc, store, m, h := viewWorkerFixture(t, true)
	for i := 1; i < 17; i++ {
		pair := fmt.Sprintf("pai_cap%d", i)
		os.MkdirAll(svc.machineDir(pair), 0700)
		key, e := relay.LoadOrCreateKey(svc.fed.StateDir, filepath.Join("machines", pair), pairingKey)
		if e != nil {
			t.Fatal(e)
		}
		next := m
		next.PairingID = pair
		next.Name = fmt.Sprintf("b%d", i)
		next.MachineID = fmt.Sprintf("mch_%032x", i)
		next.Fingerprint = federation.Fingerprint(key.Public())
		if _, _, e := store.AddMachine(context.Background(), next, fmt.Sprintf("%064x", i)); e != nil {
			t.Fatal(e)
		}
		if _, e := store.MachinePaired(context.Background(), pair, "grant_test", h.Epoch, task.Scopes{View: true}); e != nil {
			t.Fatal(e)
		}
	}
	var called, active atomic.Int32
	all := make(chan struct{})
	var once sync.Once
	serveB(svc, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == federation.HealthPath {
			hh := h
			hh.MachineID = r.Header.Get(federation.HeaderTargetMachine)
			return answer(200, hh), nil
		}
		if r.URL.Path != federation.UsagePath {
			t.Errorf("unexpected path: %s", r.URL)
		}
		called.Add(1)
		if active.Add(1) == 16 {
			once.Do(func() { close(all) })
		}
		select {
		case <-all:
		case <-time.After(5 * time.Second):
			t.Error("16 calls were not in flight at once")
		}
		res := answer(404, map[string]string{})
		res.Header.Set(federation.HeaderAPI, "1") // a machine of an older build
		return res, nil
	})
	a, e := svc.Usage(context.Background(), Owner, UsageQuery{Machines: true})
	if e != nil {
		t.Fatal(e)
	}
	counts := map[string]int{}
	for _, m := range a.Machines {
		counts[m.State]++
	}
	if called.Load() != 16 || counts[UsageNotSupported] != 16 || counts[UsageNotAsked] != 1 {
		t.Fatal("fanout bound", counts, called.Load())
	}
}
