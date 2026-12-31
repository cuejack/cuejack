package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

var viewGrant = MachineGrant{Scopes: federation.Scopes{View: true}}

func machineID(t *testing.T, s *task.Store) string {
	t.Helper()
	id, err := s.Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return id.MachineID
}

// otherMachine is a fresh ledger with its own machine id: the plain
// copies of the template that one test opens share one.
func otherMachine(t *testing.T) *task.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	fresh.CopyLedger(t, path)
	s, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// peerPart is a machine's part of a read as the asking machine gets it:
// the machine's own answer, sent by its usage route and read back by the
// strict reader.
func peerPart(t *testing.T, svc *Service, s *task.Store, q federation.UsageQuery) peerUsage {
	t.Helper()
	sessions := q.By == UsageBySession
	if sessions {
		// As ownerUsage asks it.
		q.By = UsageByMachine
	}
	raw, err := svc.LinkUsage(context.Background(), viewGrant, fmt.Sprint(federation.UsageShape), UsageQuery{Since: q.Since, Until: q.Until, By: q.By, Limit: q.Limit})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > federation.MaxUsage {
		t.Fatalf("the answer is %d bytes", len(raw))
	}
	a, err := readPeerUsage(raw, machineID(t, s), q)
	if err != nil {
		t.Fatal(err)
	}
	if sessions {
		allOfMachine(&a)
	}
	return peerUsage{machine: a.Machines[0], answer: &a}
}

// selfPart is this machine's own part of its owner's read.
func selfPart(t *testing.T, svc *Service, by string) peerUsage {
	t.Helper()
	a, err := svc.localUsage(context.Background(), ledgerRead{by: by, now: time.Now(), machines: true, zone: utcZone})
	if err != nil {
		t.Fatal(err)
	}
	return peerUsage{machine: a.Machines[0], answer: &a}
}

func mergedOf(by string, limit int, parts ...peerUsage) UsageAnswer {
	out := UsageAnswer{By: by}
	mergeBounded(&out, parts, limit)
	return out
}

func noAnswer(id, state string) peerUsage {
	return peerUsage{machine: UsageMachine{ID: id, Name: "away", State: state, Reason: "fixture"}}
}

func tokensOf(k KindSum) int64 {
	if k.Tokens == nil {
		return -1
	}
	return *k.Tokens
}

// groupsPlusRest sums an answer's groups and rest.
func groupsPlusRest(a UsageAnswer) UsageSum {
	var sum UsageSum
	for _, g := range a.Groups {
		sum.merge(g.UsageSum)
	}
	if a.Rest != nil {
		sum.merge(*a.Rest)
	}
	return sum
}

// Two ledgers, A and B, and a joined session on one of them.
func TestUsageMergeTwoLedgers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, sa := openTokenUsage(t)
	b, sb, pb := bothOn(t, otherMachine(t))
	usageTurn(t, sa, delegate(t, a, "me", "k1"), reported(row("model-a", 100, 10)), false)
	usageTurn(t, sa, delegate(t, a, "me", "k2"), nil, true) // recovered: no numbers
	usageTurn(t, sb, delegate(t, b, "me", "k1"), pb.turnOf(row("model-a", 1000, 1)), false)
	reportItems(t, b, "fake:s1", joinedItem("i1", "2026-11-12T10:00:00Z", "model-b", "turn", "", 7, 3))
	ida, idb := machineID(t, sa), machineID(t, sb)

	for _, by := range []string{"", UsageByMachine, UsageBySession} {
		q := federation.UsageQuery{By: by}
		if by != "" {
			q.Limit = UsageGroupsMax
		}
		pa, pbb := selfPart(t, a, by), peerPart(t, b, sb, q)
		m := mergedOf(by, 0, pa, pbb)
		if m.Total.Records != pa.answer.Total.Records+pbb.answer.Total.Records || m.Total.Records != 4 ||
			tokensOf(m.Total.Input) != 1107 || tokensOf(m.Total.Output) != 14 || !m.Total.Input.Partial ||
			m.Total.UnknownRecords[task.UsageRecovered] != 1 || len(m.Machines) != 2 || m.Machines[0].ID != ida || m.Machines[1].ID != idb {
			t.Fatalf("by %q: total %+v, machines %+v", by, m.Total, m.Machines)
		}
		switch by {
		case UsageByMachine:
			if len(m.Groups) != 2 || m.GroupsCut != nil {
				t.Fatalf("machine groups = %+v", m.Groups)
			}
			for _, g := range m.Groups {
				want := map[string]int64{ida: 100, idb: 1007}[g.Key]
				if tokensOf(g.Input) != want || g.Machine != "" {
					t.Fatalf("group %+v", g)
				}
			}
			if sum := groupsPlusRest(m); sum.Records != m.Total.Records || tokensOf(sum.Input) != tokensOf(m.Total.Input) {
				t.Fatalf("the machine groups do not add up: %+v", sum)
			}
		case UsageBySession:
			// B gives its session keys to no other machine: its part is
			// one group with all of its records, once; A's sessions keep
			// their keys.
			raw, _ := json.Marshal(m)
			n := 0
			for _, g := range m.Groups {
				switch {
				case g.AllOfMachine:
					n++
					if g.Machine != idb || g.Key != "" || g.Records != 2 || tokensOf(g.Input) != 1007 {
						t.Fatalf("b's sessions = %+v", g)
					}
				case g.Machine != ida:
					t.Fatalf("a session group of another machine: %+v", g)
				}
			}
			if n != 1 || strings.Contains(string(raw), "fake:s1") {
				t.Fatalf("b's sessions are in %d groups: %s", n, raw)
			}
			if sum := groupsPlusRest(m); sum.Records != m.Total.Records {
				t.Fatalf("the session groups do not add up: %+v", sum)
			}
		}
	}
	// A's own ledger holds no item of B's session, whatever B recorded.
	if own, err := a.Usage(ctx, Owner, UsageQuery{Machines: true, Machine: "this", By: UsageBySession}); err != nil || own.Total.Records != 2 || own.Machine != ida {
		t.Fatalf("a's own read = %+v %v", own, err)
	}
	// Overflow is sticky through a merge: the kind has no number, and
	// says so.
	big := peerPart(t, b, sb, federation.UsageQuery{})
	max := int64(math.MaxInt64)
	big.answer.Total.Input.Tokens = &max
	m := mergedOf("", 0, selfPart(t, a, ""), big)
	if m.Total.Input.Tokens != nil || !m.Total.Input.Overflow || !m.Total.Input.Partial || tokensOf(m.Total.Output) != 14 {
		t.Fatalf("overflow = %+v", m.Total.Input)
	}
	again := mergedOf("", 0, peerUsage{machine: m.Machines[0], answer: &m}, selfPart(t, a, ""))
	if again.Total.Input.Tokens != nil || !again.Total.Input.Overflow {
		t.Fatalf("overflow did not stay: %+v", again.Total.Input)
	}
	// Stored declarations merge by name and harness, by value: one
	// record of each machine names after_turn.
	names := map[string]int{}
	for _, n := range mergedOf("", 0, selfPart(t, a, ""), peerPart(t, b, sb, federation.UsageQuery{})).NotCounted {
		names[n.Harness+"/"+n.Source] = *n.Records
	}
	if names["fake/"+harness.NotCountedAfterTurn] != 2 || names["fake/"+harness.NotCountedSideCalls] != 1 {
		t.Fatalf("not counted = %+v", names)
	}
}

// Two machines' groups with one local key stay two groups.
func TestUsageMergedKeys(t *testing.T) {
	t.Parallel()
	a, sa := openTokenUsage(t)
	b, sb := tokenUsageOn(t, otherMachine(t))
	for _, m := range []struct {
		svc *Service
		s   *task.Store
	}{{a, sa}, {b, sb}} {
		usageTurn(t, m.s, delegate(t, m.svc, "me", "k1"), reported(row("model-a", 5, 1)), false)
	}
	ida, idb := machineID(t, sa), machineID(t, sb)
	parts := func(by string) []peerUsage {
		return []peerUsage{selfPart(t, a, by), peerPart(t, b, sb, federation.UsageQuery{By: by, Limit: UsageGroupsMax})}
	}
	for _, by := range []string{UsageByDay, UsageByHarness, UsageByModel, UsageByUse} {
		m := mergedOf(by, 0, parts(by)...)
		if len(m.Groups) != 1 || m.Groups[0].Machine != "" || m.Groups[0].Records != 2 || tokensOf(m.Groups[0].Input) != 10 {
			t.Fatalf("by %s = %+v", by, m.Groups)
		}
	}
	if day := mergedOf(UsageByDay, 0, parts(UsageByDay)...).Groups[0].Key; day != time.Now().UTC().Format(time.DateOnly) {
		t.Fatalf("the day is %q, not today's UTC date", day)
	}
	for _, by := range []string{UsageByRepository, UsageByTask} {
		m := mergedOf(by, 0, parts(by)...)
		if len(m.Groups) != 2 || m.Groups[0].Machine == m.Groups[1].Machine || tokensOf(m.Groups[0].Input) != 5 {
			t.Fatalf("by %s = %+v", by, m.Groups)
		}
		for _, g := range m.Groups {
			if g.Machine != ida && g.Machine != idb {
				t.Fatalf("by %s: a group names no machine: %+v", by, g)
			}
		}
		// The same key on two machines stays two groups.
		same := parts(by)
		same[1].answer.Groups[0].Key = same[0].answer.Groups[0].Key
		if m := mergedOf(by, 0, same...); len(m.Groups) != 2 || m.Groups[0].Key != m.Groups[1].Key {
			t.Fatalf("by %s: one key of two machines merged: %+v", by, m.Groups)
		}
	}
}

func TestUsageMergedCut(t *testing.T) {
	t.Parallel()
	a, sa := openTokenUsage(t)
	b, sb := tokenUsageOn(t, otherMachine(t))
	for i := range 4 {
		usageTurn(t, sa, delegate(t, a, "me", fmt.Sprint("a", i)), reported(row(fmt.Sprint("model-", i), int64(10+i), 1)), false)
		usageTurn(t, sb, delegate(t, b, "me", fmt.Sprint("b", i)), reported(row(fmt.Sprint("model-", i), int64(100*(i+1)), 1)), false)
	}
	idb := machineID(t, sb)
	// B was asked with a limit of 2: it keeps its two largest models.
	cut := peerPart(t, b, sb, federation.UsageQuery{By: UsageByModel, Limit: 2})
	if c := cut.answer.GroupsCut; c == nil || c.Shown != 2 || c.Of != 4 || cut.answer.Rest == nil {
		t.Fatalf("b's own cut = %+v", cut.answer.GroupsCut)
	}
	m := mergedOf(UsageByModel, 0, selfPart(t, a, UsageByModel), cut)
	c := m.GroupsCut
	if c == nil || !m.Machines[1].GroupsCut || m.Machines[1].ID != idb || m.Machines[0].GroupsCut || c.Reason != "machine" || c.Kept != "largest" || c.Shown != 4 || c.Of != 6 {
		t.Fatalf("merged cut = %+v", c)
	}
	sum := groupsPlusRest(m)
	if sum.Records != m.Total.Records || tokensOf(sum.Input) != tokensOf(m.Total.Input) || m.Total.Records != 8 {
		t.Fatalf("groups plus rest = %+v, total %+v", sum, m.Total)
	}
	// model-0 is shown from A only: B's part of it is in the rest.
	for _, g := range m.Groups {
		if g.Key == "model-0" && (tokensOf(g.Input) != 10 || g.Records != 1) {
			t.Fatalf("model-0 = %+v", g)
		}
	}
	// The merged answer's own limit keeps the statement.
	m = mergedOf(UsageByModel, 1, selfPart(t, a, UsageByModel), cut)
	if c := m.GroupsCut; c.Reason != "limit" || c.Shown != 1 || c.Of != 6 || !m.Machines[1].GroupsCut || len(m.Groups) != 1 {
		t.Fatalf("limited cut = %+v", c)
	}
	if sum := groupsPlusRest(m); sum.Records != 8 || tokensOf(sum.Input) != tokensOf(m.Total.Input) {
		t.Fatalf("limited groups plus rest = %+v", sum)
	}
	// The byte bound: many groups of two machines, cut by size with the
	// local API's encoder; the total is never cut.
	var parts []peerUsage
	for n, id := range []string{"mch_a", "mch_b"} {
		ans := UsageAnswer{By: UsageByTask, Machines: []UsageMachine{{ID: id, State: UsageAnswered, Coverage: UsageCoverageComplete}}}
		for i := range 200 {
			tokens := int64(1000*n + i + 1)
			g := UsageGroup{Key: fmt.Sprintf("task_%s_%04d_%s", id, i, strings.Repeat("k", 2000)), Machine: id,
				UsageSum: UsageSum{Records: 1, Input: KindSum{Tokens: &tokens}}}
			ans.Groups = append(ans.Groups, g)
			ans.Total.merge(g.UsageSum)
		}
		parts = append(parts, peerUsage{machine: ans.Machines[0], answer: &ans})
	}
	big := mergedOf(UsageByTask, 200, parts...)
	var wire bytes.Buffer
	if err := json.NewEncoder(&wire).Encode(big); err != nil {
		t.Fatal(err)
	}
	if wire.Len() > UsageAnswerMax || big.GroupsCut == nil || big.GroupsCut.Reason != "size" || big.GroupsCut.Of != 400 || big.Total.Records != 400 {
		t.Fatalf("%d bytes, cut %+v, total %d", wire.Len(), big.GroupsCut, big.Total.Records)
	}
	if sum := groupsPlusRest(big); sum.Records != 400 || tokensOf(sum.Input) != tokensOf(big.Total.Input) {
		t.Fatalf("groups plus rest = %+v", sum)
	}
}

func TestUsageMergedNotAnswered(t *testing.T) {
	t.Parallel()
	n := func(v int) *int { return &v }
	tokens := int64(40)
	answer := func(id string, remote ...NotCounted) peerUsage {
		a := UsageAnswer{Total: UsageSum{Records: 1, Input: KindSum{Tokens: &tokens}}, NotCounted: remote,
			Machines: []UsageMachine{{ID: id, State: UsageAnswered, Coverage: UsageCoverageComplete, AsOf: "T", CapturedSince: "T", History: "hep_" + id}}}
		return peerUsage{machine: a.Machines[0], answer: &a}
	}
	to := func(machine string, count int) NotCounted {
		return NotCounted{Source: NotCountedRemoteDelegations, Machine: machine, History: "hep_" + machine, Count: n(count)}
	}
	// A gave 3 to B and 1 to C; B gave 2 back to A and 5 to C.
	a, b := answer("mch_a", to("mch_b", 3), to("mch_c", 1)), answer("mch_b", to("mch_a", 2), to("mch_c", 5))

	all := mergedOf("", 0, a, b, answer("mch_c"))
	if len(all.NotCounted) != 0 || all.Coverage != UsageCoverageComplete || all.Total.Records != 3 || tokensOf(all.Total.Input) != 120 {
		t.Fatalf("every machine answered: %+v coverage %s", all.NotCounted, all.Coverage)
	}
	for _, state := range []string{UsageUnreachable, UsageSlow, UsageRefused, UsageNotSupported, UsageUnreadable, UsageTooLarge, UsageNotAsked} {
		m := mergedOf("", 0, a, b, noAnswer("mch_c", state))
		if m.Coverage != UsageCoveragePartial || m.Total.Records != 2 || tokensOf(m.Total.Input) != 80 || m.Total.Input.Partial {
			t.Fatalf("%s: coverage %s total %+v", state, m.Coverage, m.Total)
		}
		if len(m.NotCounted) != 1 || m.NotCounted[0].Machine != "mch_c" || *m.NotCounted[0].Count != 6 {
			t.Fatalf("%s: not counted = %+v", state, m.NotCounted)
		}
		raw, _ := json.Marshal(m.Machines[2])
		if string(raw) != `{"id":"mch_c","name":"away","state":"`+state+`","reason":"fixture"}` {
			t.Fatalf("the entry holds more than its state: %s", raw)
		}
	}
	// One machine alone: what it gave away is in no total of this read.
	if m := mergedOf("", 0, a); len(m.NotCounted) != 2 || *m.NotCounted[0].Count != 3 || m.Coverage != UsageCoverageComplete {
		t.Fatalf("a alone = %+v", m.NotCounted)
	}
	// An answered machine with partial coverage makes the merge partial.
	p := answer("mch_c")
	p.machine.Coverage = UsageCoveragePartial
	if m := mergedOf("", 0, a, p); m.Coverage != UsageCoveragePartial {
		t.Fatal("a partial machine left the merge complete")
	}
}

func TestUsageOwnerNamesMachines(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openTokenUsage(t)
	usageTurn(t, s, delegate(t, svc, "me", "k1"), reported(row("model-a", 5, 1)), false)
	id := machineID(t, s)
	for _, q := range []UsageQuery{{Originator: "me", By: UsageByMachine}, {Originator: "me", Machine: "this"}, {Originator: "me", Machine: id},
		{Originator: "me", Machines: true}, {Originator: "me", Machines: true, By: UsageByMachine}} {
		if _, err := svc.Usage(ctx, Agent, q); !isCode(err, InvalidArgument) {
			t.Fatalf("agent %+v = %v", q, err)
		}
	}
	for _, q := range []UsageQuery{{By: UsageByMachine}, {Machine: "this"}} {
		if _, err := svc.Usage(ctx, Owner, q); !isCode(err, InvalidArgument) {
			t.Fatalf("owner without machines %+v = %v", q, err)
		}
	}
	for role, q := range map[Role]UsageQuery{Agent: {Originator: "me", By: UsageByTask}, Owner: {By: UsageByTask}} {
		one, err := svc.Usage(ctx, role, q)
		if err != nil || one.Coverage != "" || one.Machine != "" || len(one.Machines) != 1 || one.Machines[0].Name != "" || one.Machines[0].History != "" || one.Groups[0].Machine != "" {
			t.Fatalf("%s without machines = %+v %v", role, one, err)
		}
	}
	owner, err := svc.Usage(ctx, Owner, UsageQuery{Machines: true, By: UsageByTask})
	if err != nil || owner.Coverage == "" || owner.Machine != "" || len(owner.Machines) != 1 || owner.Machines[0].Name == "" || owner.Machines[0].History == "" || owner.Groups[0].Machine != id {
		t.Fatalf("owner = %+v %v", owner, err)
	}
	for _, ref := range []string{"this", id} {
		one, err := svc.Usage(ctx, Owner, UsageQuery{Machines: true, Machine: ref, By: UsageByMachine})
		if err != nil || one.Machine != id || len(one.Groups) != 1 || one.Groups[0].Key != id || one.Groups[0].Records != 1 {
			t.Fatalf("machine %s = %+v %v", ref, one, err)
		}
	}
	if _, err := svc.Usage(ctx, Owner, UsageQuery{Machines: true, Machine: "nobody"}); !isCode(err, NotFound) {
		t.Fatalf("unknown machine = %v", err)
	}
	if _, err := svc.Usage(ctx, Owner, UsageQuery{Machines: true, By: "planet"}); !isCode(err, InvalidArgument) || !strings.Contains(err.Error(), "or machine") {
		t.Fatalf("unknown by = %v", err)
	}
}

func TestLinkUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openTokenUsage(t)
	shape := fmt.Sprint(federation.UsageShape)
	if _, err := svc.LinkUsage(ctx, MachineGrant{}, shape, UsageQuery{}); !isCode(err, PermissionDenied) {
		t.Fatalf("without view = %v", err)
	}
	for _, other := range []string{"", "0", "3", "x"} {
		if _, err := svc.LinkUsage(ctx, viewGrant, other, UsageQuery{}); !errors.Is(err, ErrUsageShape) {
			t.Fatalf("shape %q = %v", other, err)
		}
	}
	for _, q := range []UsageQuery{{Since: "7d"}, {Until: "yesterday"}, {By: "planet"}, {Limit: 5}, {By: UsageByDay, Limit: 201},
		{Machine: "this"}, {Originator: "me"}, {Machines: true}, {By: UsageBySession}, {Since: "2026-11-13T00:00:00Z", Until: "2026-11-12T00:00:00Z"}} {
		if _, err := svc.LinkUsage(ctx, viewGrant, shape, q); !isCode(err, InvalidArgument) {
			t.Fatalf("%+v = %v", q, err)
		}
	}
	// The size bound, on groups with long keys: the document as it is
	// sent is measured, and the cut says what stayed.
	id := machineID(t, s)
	big := UsageAnswer{By: UsageByRepository, Groups: []UsageGroup{}, NotCounted: []NotCounted{},
		Machines: []UsageMachine{{ID: id, State: UsageAnswered, Coverage: UsageCoveragePartial, History: "hep_1", AsOf: "T", CapturedSince: "T",
			Ranges: usageRanges("", "", "T", "", true)}}}
	for i := range UsageGroupsMax {
		n := int64(i + 1)
		g := UsageGroup{Key: fmt.Sprintf("/%04d/", i) + strings.Repeat("r", 4000), Machine: id, UsageSum: UsageSum{Records: 1}}
		g.Input.Tokens = &n
		big.Total.merge(g.UsageSum)
		big.Groups = append(big.Groups, g)
	}
	raw, err := fitLinkUsage(&big, UsageGroupsMax)
	if err != nil || len(raw) > federation.MaxUsage || len(raw) < federation.MaxUsage/4 {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	a, err := readPeerUsage(raw, id, federation.UsageQuery{By: UsageByRepository, Limit: UsageGroupsMax})
	if err != nil {
		t.Fatal(err)
	}
	if c := a.GroupsCut; c == nil || c.Reason != "size" || c.Kept != "largest" || c.Of != UsageGroupsMax || c.Shown != len(a.Groups) || a.Total.Records != UsageGroupsMax {
		t.Fatalf("cut = %+v, %d groups", a.GroupsCut, len(a.Groups))
	}
	if sum := groupsPlusRest(a); sum.Records != UsageGroupsMax || tokensOf(sum.Input) != tokensOf(a.Total.Input) {
		t.Fatalf("groups plus rest = %+v", sum)
	}
	// An answer over the bound with no group to cut is refused, never
	// sent in part.
	huge := UsageAnswer{Machines: []UsageMachine{{ID: id, State: UsageAnswered, Reason: strings.Repeat("x", federation.MaxUsage)}}}
	if _, err := fitLinkUsage(&huge, 0); !errors.Is(err, ErrUsageTooLarge) {
		t.Fatalf("an answer over the bound = %v", err)
	}
}

// fixture reads a wire fixture of an earlier build.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "usage-wire", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type roundTrip func(*http.Request) (*http.Response, error)

// RoundTrip answers as a machine of this build when the answer names no wire
// version; a test of another build sets one.
func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := r(req)
	if res != nil {
		if res.Header == nil {
			res.Header = http.Header{}
		}
		if _, ok := res.Header[federation.HeaderAPI]; !ok {
			res.Header.Set(federation.HeaderAPI, federation.API)
		}
	}
	return res, err
}

// Wire fixtures of rc1-2816 and of the step 89 build (rc1-2790), whose
// answers name no wire version.
func TestUsageMixedVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, build := range []string{"rc1-2816", "rc1-2790"} {
		status := strings.Split(string(fixture(t, build+"-federation-usage.status")), "\n")
		code := 0
		fmt.Sscanf(status[0], "%d", &code)
		body := fixture(t, build+"-federation-usage.body")
		client := federation.NewClient(roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != federation.UsagePath || r.URL.Query().Get("shape") != fmt.Sprint(federation.UsageShape) {
				t.Errorf("request = %s", r.URL)
			}
			// Present and empty: the answer names no version (roundTrip).
			return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {status[1]}, federation.HeaderAPI: {""}}, Body: io.NopCloser(bytes.NewReader(body))}, nil
		}), "mch_b", "mch_a")
		_, err := client.Usage(ctx, "run_1", federation.UsageQuery{By: UsageByDay, Limit: UsageGroupsMax})
		if state, reason := usagePeerState(err); state != UsageNotSupported || reason == "" {
			t.Fatalf("%s as callee: %s (%s), %v", build, state, reason, err)
		}
		// The build's own read shape, if it ever came as an answer.
		old := fixture(t, build+"-owner-usage-by-day.json")
		var doc struct {
			Machines []struct{ ID string }
		}
		if err := json.Unmarshal(old, &doc); err != nil || len(doc.Machines) != 1 {
			t.Fatal(err)
		}
		q := federation.UsageQuery{By: UsageByDay}
		if _, err := readPeerUsage(old, doc.Machines[0].ID, q); !errors.Is(err, errUsageUnreadable) {
			t.Fatalf("%s: its bare read shape was read: %v", build, err)
		}
	}
	// The step 89 shape inside this build's document: members this build
	// does not know.
	wrap := func(answer []byte) []byte {
		raw, _ := json.Marshal(federation.Usage{Shape: federation.UsageShape, Answer: answer})
		return raw
	}
	var id struct {
		Machines []struct{ ID string }
	}
	old := fixture(t, "rc1-2790-owner-usage-by-day.json")
	json.Unmarshal(old, &id)
	if _, err := readPeerUsage(wrap(old), id.Machines[0].ID, federation.UsageQuery{By: UsageByDay}); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("the step 89 shape was read: %v", err)
	}
	// The rc1-2816 shape with what it says in another way: a count of
	// remote delegations with no machine.
	mid := fixture(t, "rc1-2816-owner-usage-by-day.json")
	json.Unmarshal(mid, &id)
	with := bytes.Replace(mid, []byte(`"notCounted":[]`), []byte(`"notCounted":[{"source":"remote_delegations","count":2}]`), 1)
	if bytes.Equal(with, mid) {
		t.Fatal("the fixture has no empty notCounted")
	}
	if _, err := readPeerUsage(wrap(with), id.Machines[0].ID, federation.UsageQuery{By: UsageByDay}); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("a count with no machine was read: %v", err)
	}
	// This build's own answer, and what makes it unreadable.
	svc, s := openTokenUsage(t)
	usageTurn(t, s, delegate(t, svc, "me", "k1"), reported(row("model-a", 5, 1)), false)
	mine := machineID(t, s)
	q := federation.UsageQuery{By: UsageByTask, Limit: UsageGroupsMax}
	good, err := svc.LinkUsage(ctx, viewGrant, fmt.Sprint(federation.UsageShape), UsageQuery{By: q.By, Limit: q.Limit})
	if err != nil {
		t.Fatal(err)
	}
	if a, err := readPeerUsage(good, mine, q); err != nil || a.Total.Records != 1 {
		t.Fatalf("this build's answer: %+v %v", a, err)
	}
	edit := func(from, to string) []byte {
		out := bytes.Replace(good, []byte(from), []byte(to), 1)
		if bytes.Equal(out, good) {
			t.Fatalf("the answer has no %s", from)
		}
		return out
	}
	for what, raw := range map[string][]byte{
		"a newer shape":           edit(`"shape":1`, `"shape":2`),
		"no shape":                edit(`"shape":1,`, ``),
		"an unknown member":       edit(`"shape":1`, `"shape":1,"extra":true`),
		"an unknown inner member": edit(`"records":1`, `"records":1,"turns":1`),
		"a cut document":          good[:len(good)-9],
		"two documents":           append(append([]byte{}, good...), good...),
		"another machine's group": edit(`"machine":"`+mine, `"machine":"mch_other`),
		"another state":           edit(`"state":"answered"`, `"state":"unreachable"`),
		"a merged answer":         edit(`"total":`, `"coverage":"complete","total":`),
		"no document":             nil,
	} {
		if _, err := readPeerUsage(raw, mine, q); !errors.Is(err, errUsageUnreadable) {
			t.Fatalf("%s was read: %v", what, err)
		}
		if state, _ := usagePeerState(fmt.Errorf("machine b: %w", errUsageUnreadable)); state != UsageUnreadable {
			t.Fatal(state)
		}
	}
	for what, check := range map[string][2]any{
		"another machine":   {"mch_other", q},
		"another selection": {mine, federation.UsageQuery{By: UsageByTask, Since: "2026-11-01T00:00:00.000000000Z", Limit: q.Limit}},
		"another grouping":  {mine, federation.UsageQuery{By: UsageByDay, Limit: q.Limit}},
	} {
		if _, err := readPeerUsage(good, check[0].(string), check[1].(federation.UsageQuery)); !errors.Is(err, errUsageUnreadable) {
			t.Fatalf("%s was read: %v", what, err)
		}
	}
	// The other states of a failed read.
	for want, err := range map[string]error{
		UsageSlow:         fmt.Errorf("health: %w", context.DeadlineExceeded),
		UsageTooLarge:     federation.ErrUsageTooLarge,
		UsageRefused:      &federation.StatusError{Status: 403, Refusal: federation.Refusal{Code: "permission_denied", Message: "This machine did not grant view."}},
		UsageNotSupported: &federation.VersionError{Peer: "1"},
		UsageNewer:        &federation.VersionError{Peer: "999"},
		UsageUnreachable:  errors.New("connection refused"),
	} {
		if state, reason := usagePeerState(err); state != want || reason == "" {
			t.Fatalf("%v = %s (%s)", err, state, reason)
		}
	}
	if state, _ := usagePeerState(&federation.StatusError{Status: 503, Reason: federation.UsageReasonTooLarge}); state != UsageTooLarge {
		t.Fatal(state)
	}
	if state, _ := usagePeerState(&federation.StatusError{Status: 503}); state != UsageUnreachable {
		t.Fatal(state)
	}
	// A route B's build lacks: its mux's plain-text 404, no refusal document.
	if state, _ := usagePeerState(&federation.AnswerError{Status: 404, Err: errors.New("not JSON")}); state != UsageNotSupported {
		t.Fatal(state)
	}
	// The reason is fixed words, never the error's text, which can be the
	// other machine's: a refusal's message and code, a decode error.
	const canary = "private_sentinel"
	for err, want := range map[error]string{
		&federation.StatusError{Status: 403, Refusal: federation.Refusal{Code: canary, Message: canary + "\n\x1b[2J"}}: "status code=403 class=other",
		&federation.StatusError{Status: 500, Refusal: federation.Refusal{Code: "unavailable", Message: canary}}:        "status code=500 class=unavailable",
		fmt.Errorf("%w: json: unknown field %q", errUsageUnreadable, canary):                                           "the answer cannot be read",
		errors.New(canary): "other class=*errors.errorString",
	} {
		if _, reason := usagePeerState(err); reason != want {
			t.Fatalf("%v: reason %q, want %q", err, reason, want)
		}
	}
}

// usage3d is the usage answer as an older build reads it, frozen:
// every member that build knows.
type usage3d struct {
	Since      string        `json:"since"`
	Until      string        `json:"until"`
	By         string        `json:"by"`
	Total      usage3dSum    `json:"total"`
	Groups     []usage3dItem `json:"groups"`
	Rest       *usage3dSum   `json:"rest"`
	GroupsCut  *usage3dCut   `json:"groupsCut"`
	NotCounted []struct {
		Source  string `json:"source"`
		Harness string `json:"harness"`
		Records *int   `json:"records"`
		Count   *int   `json:"count"`
	} `json:"notCounted"`
	Declared UsageDeclared `json:"declared"`
	Machines []struct {
		ID            string       `json:"id"`
		State         string       `json:"state"`
		AsOf          string       `json:"asOf"`
		CapturedSince string       `json:"capturedSince"`
		ItemsSince    string       `json:"itemsSince"`
		Coverage      string       `json:"coverage"`
		Ranges        []UsageRange `json:"ranges"`
		Loss          []UsageLoss  `json:"loss"`
	} `json:"machines"`
}

type usage3dSum = UsageSum

type usage3dItem struct {
	Key string `json:"key"`
	usage3dSum
}

type usage3dCut struct {
	Shown  int    `json:"shown"`
	Of     int    `json:"of"`
	Reason string `json:"reason"`
	Kept   string `json:"kept"`
}

// An originator MCP process of rc1-2816 stays up over a daemon update, so an
// agent's answer has no member that build does not know.
func TestAgentUsageKeepsItsShape(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openTokenUsage(t)
	for i := range 3 {
		usageTurn(t, s, delegate(t, svc, "me", fmt.Sprint("k", i)), reported(row("model-a", 5, 1)), false)
	}
	for _, by := range []string{"", UsageByDay, UsageByTask, UsageByRepository, UsageBySession, UsageByModel} {
		a, err := svc.Usage(ctx, Agent, UsageQuery{Originator: "me", By: by, Limit: min(1, len(by))})
		if err != nil {
			t.Fatal(err)
		}
		// The one member since then: the zone of a read by day, which that
		// build's decoder passes over.
		if (a.Zone != "") != (by == UsageByDay) {
			t.Fatalf("by %q: zone %q", by, a.Zone)
		}
		a.Zone = ""
		raw, _ := json.Marshal(a)
		var old usage3d
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&old); err != nil {
			t.Fatalf("by %q: rc1-2816 does not know a member: %v\n%s", by, err, raw)
		}
		if old.Total.Records != 3 || len(old.Machines) != 1 || old.Machines[0].Coverage == "" {
			t.Fatalf("by %q = %+v", by, old)
		}
	}
}
