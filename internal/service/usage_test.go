package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// usageFake is a pull plugin named codex that reads usage from a script:
// per account, the reading or error to answer, and how long to take.
type usageFake struct {
	harness.Hosted
	mu      sync.Mutex
	reads   map[string]int
	answer  map[string]harness.Usage
	fail    map[string]error
	delay   time.Duration
	release chan struct{} // when set, a read waits for it
	merge   func(string, harness.Usage)
	minAge  time.Duration // the reader's declared least age
}

func (f *usageFake) UsageMinAge() time.Duration { return f.minAge }

func newUsageFake() *usageFake {
	return &usageFake{Hosted: codex.Plugin{}, reads: map[string]int{}, answer: map[string]harness.Usage{}, fail: map[string]error{}}
}

func (*usageFake) Name() string                       { return "codex" }
func (*usageFake) Kind() harness.Kind                 { return harness.Pull }
func (*usageFake) CheckAddress(json.RawMessage) error { return nil }
func (*usageFake) UsageAccount(raw json.RawMessage) (string, bool) {
	var a struct {
		Home string `json:"codexHome"`
	}
	if json.Unmarshal(raw, &a) != nil || a.Home == "" {
		return "", false
	}
	return a.Home, true
}

func (f *usageFake) WatchUsage(merge func(string, harness.Usage)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.merge = merge
}

func (f *usageFake) ReadUsage(ctx context.Context, account string) (harness.Usage, error) {
	f.mu.Lock()
	f.reads[account]++
	release, delay := f.release, f.delay
	f.mu.Unlock()
	at := harness.RequestSent(ctx) // as a real reader does
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return harness.Usage{}, ctx.Err()
		}
	}
	time.Sleep(delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail[account]; err != nil {
		return harness.Usage{}, err
	}
	u := f.answer[account]
	u.ObservedAt = at
	return u, nil
}

func (f *usageFake) count(account string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[account]
}

func openUsage(t *testing.T, f *usageFake, profiles ...host.Profile) (*Service, *task.Store) {
	t.Helper()
	s := openFresh(t)
	reg, err := newRegistry(f, hostedOnly{claude.Plugin{}})
	if err != nil {
		t.Fatal(err)
	}
	return New(s, host.ProfilesConfig(reg, profiles), reg), s
}

func usageOf(t *testing.T, svc *Service, in StatusRequest) []UsageView {
	t.Helper()
	in.Usage = true
	out, err := svc.Status(context.Background(), Owner, in)
	if err != nil {
		t.Fatal(err)
	}
	return out.Usage
}

// usageSettled is usageOf once the reads it started have ended: an account
// with a reading answers at once while its read runs.
func usageSettled(t *testing.T, svc *Service, in StatusRequest) []UsageView {
	t.Helper()
	usageOf(t, svc, in)
	deadline := time.Now().Add(10 * time.Second)
	for {
		svc.usage.mu.Lock()
		running := false
		for _, e := range svc.usage.entries {
			running = running || e.done != nil
		}
		svc.usage.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a usage read did not end")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return usageOf(t, svc, StatusRequest{})
}

func find(list []UsageView, provider, account string) UsageView {
	for _, u := range list {
		if u.Provider == provider && u.Account == account {
			return u
		}
	}
	return UsageView{Provider: "missing"}
}

var reading = harness.Usage{Source: "app-server", Plan: "pro", Credits: &harness.UsageCredits{HasCredits: true, Balance: "12.50"},
	Windows: []harness.UsageWindow{{ID: "codex.primary", Label: "5h", WindowMinutes: 300, UsedPercent: 42, ResetsAt: "2099-01-01T00:00:00Z"},
		{ID: "codex.secondary", Label: "week", WindowMinutes: 10080, UsedPercent: 71, ResetsAt: "2099-01-05T00:00:00Z"}}}

// Accounts: the default, a profile's home, a registered originator's.
func TestStatusUsageReadsKnownAccounts(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	f.fail["/homes/b"] = errors.New("Codex did not read the rate limits: chatgpt authentication required to read rate limits")
	p := fixtureProfile
	p.Name, p.Provider = "cx", "codex"
	p.Adapter.Env = map[string]string{"CODEX_HOME": "/homes/a"}
	svc, s := openUsage(t, f, p)
	ctx := context.Background()
	if _, err := s.RegisterOriginator(ctx, "codex:thr-1", json.RawMessage(`{"codexHome":"/homes/b"}`)); err != nil {
		t.Fatal(err)
	}
	plain, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || plain.Usage != nil || f.count("") != 0 {
		t.Fatalf("a status without usage: %+v %v, reads %d", plain.Usage, err, f.count(""))
	}
	list := usageOf(t, svc, StatusRequest{})
	if len(list) != 4 {
		t.Fatalf("usage = %+v", list)
	}
	d := find(list, "codex", "")
	if !d.Supported || d.Source != "app-server" || d.Plan != "pro" || d.Credits == nil || d.Credits.Balance != "12.50" || d.Stale || d.Error != "" ||
		len(d.Windows) != 2 || d.Windows[1].UsedPercent != 71 || d.Windows[1].Label != "week" || d.ObservedAt == "" {
		t.Fatalf("default = %+v", d)
	}
	if a := find(list, "codex", "/homes/a"); !a.Supported || a.ObservedAt == "" || len(a.Windows) != 0 || a.Error != "" {
		t.Fatalf("profile home = %+v", a)
	}
	if b := find(list, "codex", "/homes/b"); b.ObservedAt != "" || !strings.Contains(b.Error, "chatgpt authentication required") {
		t.Fatalf("originator home = %+v", b)
	}
	if c := find(list, "claude", ""); c.Supported || len(c.Windows) != 0 || c.Error != "" {
		t.Fatalf("claude = %+v", c)
	}
	raw, _ := json.Marshal(d)
	for _, key := range []string{`"provider":"codex"`, `"account":""`, `"supported":true`, `"observedAt":`, `"windows":[{"id":"codex.primary","label":"5h","windowMinutes":300,"usedPercent":42,"resetsAt":"2099-01-01T00:00:00Z"}`,
		`"credits":{"hasCredits":true,"unlimited":false,"balance":"12.50"}`, `"stale":false`, `"error":""`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("%s lacks %s", raw, key)
		}
	}
}

func TestUsageReadsAreGatedAndSingle(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	svc, _ := openUsage(t, f)
	var mu sync.Mutex
	clock := time.Now()
	svc.usage.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	pastFloor := func() { mu.Lock(); clock = clock.Add(UsageRefreshFloor); mu.Unlock() }
	usageSettled(t, svc, StatusRequest{})
	usageSettled(t, svc, StatusRequest{})
	if n := f.count(""); n != 1 {
		t.Fatalf("reads within a minute = %d", n)
	}
	pastFloor()
	usageSettled(t, svc, StatusRequest{RefreshUsage: true})
	if n := f.count(""); n != 2 {
		t.Fatalf("reads after a refresh = %d", n)
	}
	// A failed read keeps the last reading and says why.
	f.mu.Lock()
	f.fail[""] = errors.New("the shared Codex app-server does not answer")
	f.mu.Unlock()
	pastFloor()
	d := find(usageSettled(t, svc, StatusRequest{RefreshUsage: true}), "codex", "")
	if d.ObservedAt == "" || len(d.Windows) != 2 || !strings.Contains(d.Error, "does not answer") {
		t.Fatalf("after a failure = %+v", d)
	}
	usageSettled(t, svc, StatusRequest{})
	if n := f.count(""); n != 3 {
		t.Fatalf("a failure was read again within a minute: %d reads", n)
	}
	// While a read runs, a refresh joins it instead of starting another.
	f.mu.Lock()
	f.release = make(chan struct{})
	f.mu.Unlock()
	pastFloor()
	k := usageKey{"codex", ""}
	read := func(ctx context.Context) (harness.Usage, error) { return f.ReadUsage(ctx, "") }
	first, _ := svc.usage.start(k, true, 0, read)
	for range 3 {
		if again, _ := svc.usage.start(k, true, 0, read); again != first {
			t.Fatal("a refresh started a second read of one account")
		}
	}
	if d := find(usageOf(t, svc, StatusRequest{RefreshUsage: true}), "codex", ""); !d.Reading {
		t.Fatalf("a status during the read = %+v", d)
	}
	close(f.release)
	<-first
	if n := f.count(""); n != 4 {
		t.Fatalf("overlapping refreshes made %d reads, want one more", n)
	}
}

func TestRefreshFloor(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	svc, _ := openUsage(t, f)
	var mu sync.Mutex
	clock := time.Now()
	svc.usage.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	steps := []struct {
		name    string
		advance time.Duration
		refresh bool
		reads   int
	}{
		{"first", 0, false, 1},
		{"refresh within the floor", 10 * time.Second, true, 1},
		{"refresh after the floor", UsageRefreshFloor, true, 2},
		{"passive within a minute", 40 * time.Second, false, 2},
		{"passive after a minute", 30 * time.Second, false, 3},
		{"refresh at once after", 0, true, 3},
		{"refresh past the floor", UsageRefreshFloor, true, 4},
	}
	for _, st := range steps {
		advance(st.advance)
		d := find(usageSettled(t, svc, StatusRequest{RefreshUsage: st.refresh}), "codex", "")
		if f.count("") != st.reads || d.ObservedAt == "" || d.Reading {
			t.Fatalf("%s: %d reads, want %d; %+v", st.name, f.count(""), st.reads, d)
		}
	}
}

func TestReaderMinimumAge(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	f.minAge = 5 * time.Minute
	svc, _ := openUsage(t, f)
	var mu sync.Mutex
	clock := time.Now()
	svc.usage.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	steps := []struct {
		name    string
		advance time.Duration
		refresh bool
		reads   int
	}{
		{"first", 0, false, 1},
		{"passive after a minute", UsageFresh, false, 1},
		{"refresh after the floor", UsageRefreshFloor, true, 1},
		{"passive before the age", 3*time.Minute - UsageRefreshFloor - time.Second, false, 1},
		{"passive at the age", time.Minute + UsageRefreshFloor + time.Second, false, 2},
		{"refresh at once after", 0, true, 2},
		{"refresh at the age", 5 * time.Minute, true, 3},
	}
	for _, st := range steps {
		advance(st.advance)
		d := find(usageSettled(t, svc, StatusRequest{RefreshUsage: st.refresh}), "codex", "")
		if f.count("") != st.reads || d.ObservedAt == "" || d.Reading {
			t.Fatalf("%s: %d reads, want %d; %+v", st.name, f.count(""), st.reads, d)
		}
	}
}

func TestStaleAfterReadersLeastAge(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	f.minAge = 15 * time.Minute
	svc, _ := openUsage(t, f)
	if got := svc.UsageStaleAfter("codex"); got != 30*time.Minute {
		t.Fatalf("codex stale after %v, want 30m", got)
	}
	if got := svc.UsageStaleAfter("no-such-plugin"); got != UsageStale {
		t.Fatalf("no reader: stale after %v, want %v", got, UsageStale)
	}
	d := find(usageSettled(t, svc, StatusRequest{}), "codex", "")
	obs, err := time.Parse(time.RFC3339, d.ObservedAt)
	if err != nil || d.Stale {
		t.Fatalf("first read = %+v", d)
	}
	k := usageKey{"codex", ""}
	if v := svc.usage.view(k, obs.Add(20*time.Minute), svc.UsageStaleAfter("codex")); v.Stale {
		t.Fatalf("20 min old with a least age of 15 min: stale")
	}
	if v := svc.usage.view(k, obs.Add(31*time.Minute), svc.UsageStaleAfter("codex")); !v.Stale {
		t.Fatalf("31 min old: not stale")
	}
	f.minAge = 0
	if got := svc.UsageStaleAfter("codex"); got != UsageStale {
		t.Fatalf("no least age: stale after %v, want %v", got, UsageStale)
	}
}

func TestReaderBackoff(t *testing.T) {
	t.Parallel()
	if got := []time.Duration{readerGate(15*time.Minute, 0), readerGate(15*time.Minute, 1), readerGate(15*time.Minute, 3),
		readerGate(15*time.Minute, 5), readerGate(15*time.Minute, 40), readerGate(0, 3)}; got[0] != 15*time.Minute ||
		got[1] != time.Minute || got[2] != 4*time.Minute || got[3] != 15*time.Minute || got[4] != 15*time.Minute || got[5] != 0 {
		t.Fatalf("gates = %v", got)
	}
	f := newUsageFake()
	f.minAge = 15 * time.Minute
	f.fail[""] = errors.New("agy did not answer in time")
	svc, _ := openUsage(t, f)
	var mu sync.Mutex
	clock := time.Now()
	svc.usage.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	advance := func(d time.Duration) { mu.Lock(); clock = clock.Add(d); mu.Unlock() }
	setFail := func(err error) { f.mu.Lock(); defer f.mu.Unlock(); f.fail[""] = err }
	steps := []struct {
		name    string
		advance time.Duration
		refresh bool
		reads   int
		before  func()
	}{
		{"first, fails", 0, false, 1, nil},
		{"a refresh at 30 s waits for the 60 s floor", UsageRefreshFloor, true, 1, nil},
		{"second at 60 s", UsageRefreshFloor, false, 2, nil},
		{"third waits 2 minutes", UsageFresh, false, 2, nil},
		{"third at 2 minutes", UsageFresh, false, 3, nil},
		{"fourth waits 4 minutes", 3 * time.Minute, false, 3, nil},
		{"a good read at 4 minutes", time.Minute, false, 4, func() { setFail(nil); f.mu.Lock(); f.answer[""] = reading; f.mu.Unlock() }},
		{"the least age again", 14 * time.Minute, false, 4, nil},
		{"automatic reads after the least age", time.Minute, false, 5, nil},
	}
	for _, st := range steps {
		if st.before != nil {
			st.before()
		}
		advance(st.advance)
		usageSettled(t, svc, StatusRequest{RefreshUsage: st.refresh})
		if f.count("") != st.reads {
			t.Fatalf("%s: %d reads, want %d", st.name, f.count(""), st.reads)
		}
	}
	if d := find(usageOf(t, svc, StatusRequest{}), "codex", ""); d.Error != "" || d.ObservedAt == "" {
		t.Fatalf("after a good read = %+v", d)
	}
}

func TestSlowUsageReadDoesNotHoldTheStatus(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	f := newUsageFake()
	f.answer[""] = reading
	f.release = make(chan struct{})
	svc, _ := openUsage(t, f)
	svc.SetWaits(Waits{StatusBuild: 300 * time.Millisecond}) // the claim holds for any bound
	start := time.Now()
	d := find(usageOf(t, svc, StatusRequest{}), "codex", "")
	if took := time.Since(start); took > svc.statusBuild+time.Second {
		t.Fatalf("the status read took %v", took)
	}
	if !d.Reading || d.ObservedAt != "" || d.Error != NoUsageReading {
		t.Fatalf("while reading = %+v", d)
	}
	close(f.release)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if d = find(usageOf(t, svc, StatusRequest{}), "codex", ""); !d.Reading {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if d.Reading || d.ObservedAt == "" || len(d.Windows) != 2 {
		t.Fatalf("after the read = %+v", d)
	}
}

func TestSparseUsageMerges(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	svc, _ := openUsage(t, f)
	usageOf(t, svc, StatusRequest{})
	// An update without the window's length or reset time keeps them.
	f.merge("", harness.Usage{Source: "app-server", ObservedAt: time.Now().Add(time.Second),
		Windows: []harness.UsageWindow{{ID: "codex.primary", Label: "primary", UsedPercent: 55}}})
	d := find(usageOf(t, svc, StatusRequest{}), "codex", "")
	if len(d.Windows) != 2 || d.Windows[0].UsedPercent != 55 || d.Windows[0].Label != "5h" || d.Windows[0].WindowMinutes != 300 ||
		d.Windows[0].ResetsAt != "2099-01-01T00:00:00Z" || d.Windows[1].UsedPercent != 71 || d.Plan != "pro" || d.Credits == nil {
		t.Fatalf("merged = %+v", d)
	}
}

func TestProvidersShowTheFullestWindow(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	f.answer[""] = harness.Usage{Source: "app-server", Plan: "pro", Windows: []harness.UsageWindow{
		{ID: "codex.primary", Label: "5h", UsedPercent: 99, ResetsAt: past},
		{ID: "codex.secondary", Label: "week", UsedPercent: 71, ResetsAt: "2099-01-05T00:00:00Z"},
		{ID: "spark.primary", Label: "spark (5h)", UsedPercent: 30}}}
	svc, _ := openUsage(t, f)
	ctx := context.Background()
	providerUsageOf := func() *ProviderUsage {
		t.Helper()
		list, err := svc.Providers(ctx, Agent)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list.Providers {
			if p.Name == "codex" {
				return p.Usage
			}
			if p.Name == "claude" && p.Usage != nil {
				t.Fatalf("claude has no usage source: %+v", p.Usage)
			}
		}
		t.Fatal("no codex provider")
		return nil
	}
	if u := providerUsageOf(); u == nil || u.Note != NoUsageReading || u.UsedPercent != nil || f.count("") != 0 {
		t.Fatalf("before a reading = %+v, reads %d", u, f.count(""))
	}
	usageOf(t, svc, StatusRequest{})
	u := providerUsageOf()
	if u == nil || u.Window != "week" || u.UsedPercent == nil || *u.UsedPercent != 71 || u.ResetsAt != "2099-01-05T00:00:00Z" || u.ObservedAt == "" || u.Age == "" {
		t.Fatalf("fullest = %+v", u)
	}
	raw, _ := json.Marshal(u)
	if strings.Contains(string(raw), "pro") || strings.Contains(string(raw), "account") {
		t.Fatalf("agents see %s", raw)
	}
}

func TestAge(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{40 * time.Second: "40s", 12 * time.Minute: "12m", 3 * time.Hour: "3h", 72 * time.Hour: "3d"} {
		if got := age(now, now.Add(-d).Format(time.RFC3339)); got != want {
			t.Fatalf("age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestCachedReadingAnswersAtOnce(t *testing.T) {
	// Serial: it asserts an upper elapsed-time bound.
	f := newUsageFake()
	f.answer[""] = reading
	svc, _ := openUsage(t, f)
	usageOf(t, svc, StatusRequest{})
	f.mu.Lock()
	f.release = make(chan struct{})
	f.mu.Unlock()
	defer close(f.release)
	svc.usage.mu.Lock()
	svc.usage.entries[usageKey{"codex", ""}].tried = time.Now().Add(-2 * UsageFresh)
	svc.usage.mu.Unlock()
	start := time.Now()
	d := find(usageOf(t, svc, StatusRequest{}), "codex", "")
	if took := time.Since(start); took > time.Second || !d.Reading || d.ObservedAt == "" || len(d.Windows) != 2 {
		t.Fatalf("a cached reading took %v: %+v", took, d)
	}
}

// sentRead starts a read of k whose reader reports its send at once
// (harness.RequestSent), as real readers do, then waits for release and
// answers with answer(at). It returns once the send is reported, with
// its time, which the table makes the answer's time.
func sentRead(table *usageTable, k usageKey, refresh bool, answer func(at time.Time) harness.Usage) (<-chan struct{}, time.Time, chan struct{}) {
	sent, release := make(chan time.Time, 1), make(chan struct{})
	done, _ := table.start(k, refresh, 0, func(ctx context.Context) (harness.Usage, error) {
		at := harness.RequestSent(ctx)
		sent <- at
		<-release
		return answer(at), nil
	})
	if done == nil {
		return nil, time.Time{}, release
	}
	return done, <-sent, release
}

func TestPushesDuringAReadApplyOverIt(t *testing.T) {
	t.Parallel()
	clock := time.Now()
	table := &usageTable{now: func() time.Time { return clock }}
	k := usageKey{"codex", ""}
	done, at, release := sentRead(table, k, false, func(at time.Time) harness.Usage {
		return harness.Usage{Source: "app-server", ObservedAt: at, Plan: "plus", Windows: []harness.UsageWindow{
			{ID: "codex.primary", Label: "5h", UsedPercent: 10}, {ID: "codex.secondary", Label: "week", UsedPercent: 20}}}
	})
	pushed := time.Now()
	table.merge(k, harness.Usage{Source: "app-server", ObservedAt: pushed, Plan: "pro",
		Windows: []harness.UsageWindow{{ID: "codex.primary", Label: "5h", UsedPercent: 80}, {ID: "spark.primary", Label: "spark (5h)", UsedPercent: 5}}})
	close(release)
	<-done
	v := table.view(k, time.Now(), UsageStale)
	got := map[string]int{}
	for _, w := range v.Windows {
		got[w.ID] = w.UsedPercent
	}
	if len(got) != 3 || got["codex.primary"] != 80 || got["codex.secondary"] != 20 || got["spark.primary"] != 5 || v.Plan != "pro" ||
		v.ObservedAt != pushed.UTC().Format(time.RFC3339) || pushed.Before(at) {
		t.Fatalf("after the read and the push = %+v", v)
	}
	// A newer full read replaces it all and drops what it lacks.
	clock = clock.Add(UsageRefreshFloor)
	done, _, release = sentRead(table, k, true, func(at time.Time) harness.Usage {
		return harness.Usage{Source: "app-server", ObservedAt: at, Plan: "plus", Windows: []harness.UsageWindow{{ID: "codex.primary", Label: "5h", UsedPercent: 90}}}
	})
	close(release)
	<-done
	if v := table.view(k, time.Now(), UsageStale); len(v.Windows) != 1 || v.Windows[0].UsedPercent != 90 || v.Plan != "plus" {
		t.Fatalf("after the newer full read = %+v", v)
	}
	// A push from a clock ahead makes the account's time later than the
	// next send: that read's answer is older than it and is dropped.
	table.merge(k, harness.Usage{Source: "app-server", ObservedAt: time.Now().Add(time.Hour), Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 91}}})
	clock = clock.Add(UsageRefreshFloor)
	done, _, release = sentRead(table, k, true, func(at time.Time) harness.Usage {
		return harness.Usage{Source: "app-server", ObservedAt: at, Plan: "old", Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 1}}}
	})
	close(release)
	<-done
	if v := table.view(k, time.Now(), UsageStale); v.Plan != "plus" || v.Windows[0].UsedPercent != 91 {
		t.Fatalf("an answer older than the account's time = %+v", v)
	}
}

// Every full read is overtaken by a push.
func TestStalenessBoundWithRepeatedOvertakes(t *testing.T) {
	t.Parallel()
	gate := time.Now()
	table := &usageTable{now: func() time.Time { return gate }}
	k := usageKey{"codex", ""}
	table.merge(k, harness.Usage{ObservedAt: time.Now().Add(-time.Second), Plan: "old", Reached: "held",
		Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 1}, {ID: "removed", UsedPercent: 99}}})
	for i := range 4 {
		done, at, release := sentRead(table, k, false, func(at time.Time) harness.Usage {
			return harness.Usage{ObservedAt: at, Plan: "current", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 20}}}
		})
		if done == nil {
			t.Fatalf("read %d did not start", i)
		}
		table.merge(k, harness.Usage{ObservedAt: time.Now(), Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 30 + i}}})
		close(release)
		<-done
		v := table.view(k, at, UsageStale)
		if v.Plan != "current" || v.Reached != "" || len(v.Windows) != 1 || v.Windows[0].UsedPercent != 30+i {
			t.Fatalf("read %d: %+v", i, v)
		}
		gate = gate.Add(UsageFresh)
	}
	svc, _ := openUsage(t, newUsageFake())
	svc.usage = table
	if p := svc.providerUsage("codex"); p.UsedPercent == nil || *p.UsedPercent != 33 {
		t.Fatalf("providers = %+v", p)
	}
}

// The first push carries plan, credits, held reason and a new window; the
// rest only the main window.
func TestManyPushesSurviveTheLanding(t *testing.T) {
	t.Parallel()
	table := &usageTable{now: time.Now}
	k := usageKey{"codex", ""}
	done, at, release := sentRead(table, k, false, func(at time.Time) harness.Usage {
		return harness.Usage{ObservedAt: at, Plan: "plus", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 1}}}
	})
	table.merge(k, harness.Usage{ObservedAt: at.Add(time.Millisecond), Plan: "pro", Reached: "held", Credits: &harness.UsageCredits{Balance: "7"},
		Windows: []harness.UsageWindow{{ID: "spark", UsedPercent: 40}}})
	for i := range 200 {
		table.merge(k, harness.Usage{ObservedAt: at.Add(time.Duration(i+2) * time.Millisecond), Windows: []harness.UsageWindow{{ID: "main", UsedPercent: i}}})
	}
	close(release)
	<-done
	v := table.view(k, at, UsageStale)
	got := map[string]int{}
	for _, w := range v.Windows {
		got[w.ID] = w.UsedPercent
	}
	if v.Plan != "pro" || v.Reached != "held" || v.Credits == nil || v.Credits.Balance != "7" || got["main"] != 199 || got["spark"] != 40 ||
		v.ObservedAt != at.Add(201*time.Millisecond).UTC().Format(time.RFC3339) {
		t.Fatalf("after the landing = %+v", v)
	}
}

func TestRejectedPushesStayRejected(t *testing.T) {
	t.Parallel()
	table := &usageTable{now: time.Now}
	k := usageKey{"codex", ""}
	table.merge(k, harness.Usage{ObservedAt: time.Now().Add(-time.Second), Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 5}}})
	done, at, release := sentRead(table, k, false, func(at time.Time) harness.Usage {
		return harness.Usage{ObservedAt: at, Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 20}}}
	})
	table.merge(k, harness.Usage{ObservedAt: at.Add(2 * time.Second), Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 30}}})
	for range 100 {
		table.merge(k, harness.Usage{ObservedAt: at.Add(-time.Second), Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 1}, {ID: "old", UsedPercent: 99}}})
	}
	close(release)
	<-done
	v := table.view(k, at, UsageStale)
	svc, _ := openUsage(t, newUsageFake())
	svc.usage = table
	p := svc.providerUsage("codex")
	if len(v.Windows) != 1 || v.Windows[0].UsedPercent != 30 || v.ObservedAt != at.Add(2*time.Second).UTC().Format(time.RFC3339) ||
		p.UsedPercent == nil || *p.UsedPercent != 30 {
		t.Fatalf("after the landing = %+v, providers %+v", v, p)
	}
}

func TestRemovedWindowStaysRemoved(t *testing.T) {
	t.Parallel()
	for _, full := range []bool{false, true} {
		f := newUsageFake()
		svc, _ := openUsage(t, f)
		k := usageKey{"codex", ""}
		base := time.Now()
		main := harness.UsageWindow{ID: "codex.primary", Label: "5h", UsedPercent: 10}
		removed := harness.UsageWindow{ID: "spark.primary", Label: "spark (5h)", UsedPercent: 99}
		apply := func(at time.Time, windows []harness.UsageWindow, full bool) {
			svc.usage.mu.Lock()
			defer svc.usage.mu.Unlock()
			svc.usage.entry(k).apply(harness.Usage{Source: "app-server", ObservedAt: at, Windows: windows}, full)
		}
		apply(base, []harness.UsageWindow{main, removed}, true)
		apply(base.Add(3*time.Second), []harness.UsageWindow{main}, true)
		apply(base.Add(2*time.Second), []harness.UsageWindow{main, removed}, full)
		v := svc.usage.view(k, time.Now(), UsageStale)
		if p := svc.providerUsage("codex"); len(v.Windows) != 1 || p.UsedPercent == nil || *p.UsedPercent != 10 {
			t.Fatalf("full %v: the removed window came back: %+v, providers %+v", full, v.Windows, p)
		}
		// Only an observation newer than the read that removed it brings
		// it back.
		apply(base.Add(4*time.Second), []harness.UsageWindow{removed}, false)
		if v := svc.usage.view(k, time.Now(), UsageStale); len(v.Windows) != 2 {
			t.Fatalf("full %v: a newer push did not bring it back: %+v", full, v.Windows)
		}
	}
}

// A newer sparse update (windows only, or credits only) before an older full
// read.
func TestOlderReadIsNeverHalfApplied(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"windows only", "credits only"} {
		e := &usageEntry{}
		base := time.Now()
		e.apply(harness.Usage{Source: "chatgpt", ObservedAt: base, Plan: "plus", Credits: &harness.UsageCredits{Balance: "1"}, Reached: "held",
			Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 10}}}, true)
		sparse := harness.Usage{Source: "app-server", ObservedAt: base.Add(3 * time.Second), Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 80}}}
		want := map[string]int{"codex.primary": 80}
		credits := "1"
		if kind == "credits only" {
			sparse.Windows, sparse.Credits = nil, &harness.UsageCredits{Balance: "3"}
			want["codex.primary"], credits = 10, "3"
		}
		e.apply(sparse, false)
		e.apply(harness.Usage{Source: "chatgpt", ObservedAt: base.Add(2 * time.Second), Plan: "pro", Credits: &harness.UsageCredits{Balance: "2"},
			Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 50}, {ID: "spark.primary", UsedPercent: 7}}}, true)
		got := map[string]int{}
		for _, w := range e.reading.Windows {
			got[w.ID] = w.UsedPercent
		}
		if len(got) != 1 || got["codex.primary"] != want["codex.primary"] || e.reading.Plan != "plus" || e.reading.Reached != "held" ||
			e.reading.Credits.Balance != credits || !e.reading.ObservedAt.Equal(base.Add(3*time.Second)) {
			t.Fatalf("%s: the older full read was half applied: %+v %+v", kind, e.reading, *e.reading.Credits)
		}
		e.apply(harness.Usage{Source: "chatgpt", ObservedAt: base.Add(4 * time.Second), Plan: "pro",
			Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 60}}}, true)
		if e.reading.Plan != "pro" || e.reading.Reached != "" || e.reading.Credits != nil || len(e.reading.Windows) != 1 || e.reading.Windows[0].UsedPercent != 60 {
			t.Fatalf("%s: the newer full read did not replace: %+v", kind, e.reading)
		}
	}
}

func TestReadingKeepsTheLedgerLimit(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	f.answer[""] = reading
	svc, store := openUsage(t, f)
	svc.profiles = host.StaticProfiles(host.Config{Providers: map[string]host.Provider{"codex": {Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Path: "/bin/sh"}}})
	ctx := context.Background()
	tk, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Provider: "codex", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)})
	if err != nil {
		t.Fatal(err)
	}
	endTurn(t, store, tk, task.ObservedLimit{Provider: "codex", Kind: task.LimitUsage, Scope: task.ScopeAccount, Source: "codexErrorInfo"})
	before, err := store.Limits(ctx, "codex")
	if err != nil || len(before) != 1 {
		t.Fatalf("limit: %v %v", before, err)
	}
	usageOf(t, svc, StatusRequest{})
	f.merge("", harness.Usage{Source: "app-server", ObservedAt: time.Now(), Windows: []harness.UsageWindow{{ID: "codex.primary", UsedPercent: 0}}})
	if after, err := store.Limits(ctx, "codex"); err != nil || len(after) != 1 || after[0] != before[0] {
		t.Fatalf("a reading changed the limit: %v %v", after, err)
	}
}

// A push applied while the reader prepares the request (its connect and
// initialize) and one after the send.
func TestOverlayOpensAtTheRequestSend(t *testing.T) {
	t.Parallel()
	table := &usageTable{now: time.Now}
	k := usageKey{"codex", ""}
	table.merge(k, harness.Usage{ObservedAt: time.Now().Add(-time.Second), Plan: "before", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 1}}})
	preparing, beginRequest, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	sent := make(chan time.Time, 1)
	fullReset := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
	done, _ := table.start(k, false, 0, func(ctx context.Context) (harness.Usage, error) {
		close(preparing)
		<-beginRequest
		at := harness.RequestSent(ctx)
		sent <- at
		<-release
		return harness.Usage{ObservedAt: at, Plan: "fresh", Credits: &harness.UsageCredits{Balance: "fresh"},
			Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 20, WindowMinutes: 600, ResetsAt: fullReset}}}, nil
	})
	<-preparing
	table.merge(k, harness.Usage{ObservedAt: time.Now(), Plan: "pre-request", Reached: "pre-request-held", Credits: &harness.UsageCredits{Balance: "pre-request"},
		Windows: []harness.UsageWindow{{ID: "removed", UsedPercent: 99}, {ID: "main", UsedPercent: 80, WindowMinutes: 300, ResetsAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}})
	close(beginRequest)
	at := <-sent
	table.merge(k, harness.Usage{ObservedAt: at, Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 90}}})
	close(release)
	<-done
	v := table.view(k, time.Now(), UsageStale)
	svc, _ := openUsage(t, newUsageFake())
	svc.usage = table
	p := svc.providerUsage("codex")
	if v.Plan != "fresh" || v.Reached != "" || v.Credits == nil || v.Credits.Balance != "fresh" || len(v.Windows) != 1 || v.Windows[0].UsedPercent != 90 ||
		v.Windows[0].WindowMinutes != 600 || v.Windows[0].ResetsAt != fullReset || p.UsedPercent == nil || *p.UsedPercent != 90 {
		t.Fatalf("after the answer = %+v, providers %+v", v, p)
	}
}

func TestAnswerWithoutASendIsRefused(t *testing.T) {
	t.Parallel()
	table := &usageTable{now: time.Now}
	k := usageKey{"codex", ""}
	table.merge(k, harness.Usage{ObservedAt: time.Now().Add(-time.Second), Plan: "seed", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 1}}})
	entered, release := make(chan struct{}), make(chan struct{})
	done, _ := table.start(k, false, 0, func(context.Context) (harness.Usage, error) {
		at := time.Now()
		close(entered)
		<-release
		return harness.Usage{ObservedAt: at, Plan: "answer", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 20}}}, nil
	})
	<-entered
	table.merge(k, harness.Usage{ObservedAt: time.Now(), Plan: "push", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 80}}})
	close(release)
	<-done
	if v := table.view(k, time.Now(), UsageStale); v.Error != noSend || v.Plan != "push" || len(v.Windows) != 1 || v.Windows[0].UsedPercent != 80 {
		t.Fatalf("after an answer without a send = %+v", v)
	}
}

func TestAnswerTimeIsTheSend(t *testing.T) {
	t.Parallel()
	table := &usageTable{now: time.Now}
	k := usageKey{"codex", ""}
	done, _, release := sentRead(table, k, false, func(at time.Time) harness.Usage {
		return harness.Usage{ObservedAt: at.Add(time.Hour), Plan: "answer", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 20}}}
	})
	pushed := time.Now()
	table.merge(k, harness.Usage{ObservedAt: pushed, Plan: "push", Windows: []harness.UsageWindow{{ID: "main", UsedPercent: 90}}})
	close(release)
	<-done
	if v := table.view(k, time.Now(), UsageStale); len(v.Windows) != 1 || v.Windows[0].UsedPercent != 90 || v.Plan != "push" ||
		v.ObservedAt != pushed.UTC().Format(time.RFC3339) {
		t.Fatalf("after an answer stamped later than its send = %+v", v)
	}
}

func TestAccountListFailureIsNotSilent(t *testing.T) {
	t.Parallel()
	f := newUsageFake()
	svc, s := openUsage(t, f)
	s.Close()
	if _, err := svc.usageAccounts(context.Background(), "codex", f); err == nil {
		t.Fatal("a failed originator read listed the accounts without it")
	}
	if _, err := svc.readUsage(context.Background(), false); err == nil {
		t.Fatal("a failed originator read gave usage views")
	}
}
