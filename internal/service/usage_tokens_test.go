package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/usagespool"
)

// openTokens is a service with two synthetic reporters: "pulled", whose
// sessions have waiters and post reports, and "spooled", whose sessions
// have none and write spool files. Sessions pulled:s1 (waiter w1) and
// spooled:s1 are registered.
func openTokens(t *testing.T) (*Service, *task.Store) {
	t.Helper()
	s := openFresh(t)
	reg, err := newRegistry(usagetest.Synthetic{PluginName: "pulled", PluginKind: harness.Pull},
		usagetest.Synthetic{PluginName: "spooled", PluginKind: harness.Push})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, r := range []struct{ harness, waiter string }{{"pulled", "w1"}, {"spooled", "load-x"}} {
		if _, _, err := s.RegisterSessionWaiter(ctx, r.harness+":s1", r.waiter, &task.AgentRegistration{Harness: r.harness, Surface: "cli", NativeKey: "s1"}); err != nil {
			t.Fatal(err)
		}
	}
	return New(s, host.ProfilesConfig(plugins, nil), reg), s
}

func tokenItem(key string, input int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"key":%q,"turn":%q,"at":"2026-11-12T10:00:00Z","model":"model-a","kind":"turn","usage":{"input":%d,"output":1,"cacheRead":0,"cacheWrite":0}}`, key, key, input))
}

func tokens(session string, items ...json.RawMessage) *TokensReport {
	return &TokensReport{Session: session, Integration: "test 1", HarnessVersion: "1.0", Projection: usagetest.SyntheticProjection, Items: items}
}

func resultsOf(list []task.ItemResult) string {
	var out []string
	for _, r := range list {
		out = append(out, r.Result+"/"+r.State+"/"+r.Reason)
	}
	return strings.Join(out, " ")
}

// spoolName is a spool report's file name for a test.
func spoolName(i int) string { return fmt.Sprintf("%032x.json", i) }

func TestTokensReportRecorded(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	big := json.RawMessage(`{"key":"big","pad":"` + strings.Repeat("x", harness.MaxReportItemBytes) + `"}`)
	in := tokens("pulled:s1", tokenItem("t1", 10), big, json.RawMessage(`{"usage":{"input":1}}`))
	out, refused, held, err := svc.recordTokens(ctx, "w1", spoolName(1), *in, false)
	if err != nil || held || refused != "" || resultsOf(out) != "recorded/recorded/ refused//cut refused//no_key" {
		t.Fatalf("answer %s (%q, held %v), %v", resultsOf(out), refused, held, err)
	}
	again, _, _, err := svc.recordTokens(ctx, "w1", spoolName(1), *in, false)
	if err != nil || again[0].Result != task.ResultRepeat {
		t.Fatalf("again %s, %v", resultsOf(again), err)
	}
	series, items, err := s.UsageSeriesOf(ctx, "pulled:s1")
	if err != nil || len(items) != 1 || series.Role != "pulled:s1" || series.Cut != 1 || series.Unkeyed != 1 || series.Integration != "test 1" {
		// The settled file counted its cut and unkeyed items once.
		t.Fatalf("series %+v, items %+v, %v", series, items, err)
	}
	// A load that never registered is stale; with hold (a young file) the
	// report is held and nothing is written.
	stale := tokens("pulled:s1", tokenItem("t2", 1))
	if _, _, held, err := svc.recordTokens(ctx, "w9", spoolName(2), *stale, true); err != nil || !held {
		t.Fatalf("a young stale load: held %v, %v", held, err)
	}
	if _, items, _ := s.UsageSeriesOf(ctx, "pulled:s1"); len(items) != 1 {
		t.Fatalf("a held report wrote: %+v", items)
	}
	if out, refused, held, err := svc.recordTokens(ctx, "w9", spoolName(2), *stale, false); err != nil || held || refused != task.RefusedStaleLoad || out[0].Result != task.ResultRefused {
		t.Fatalf("a stale load: %s %q %v", resultsOf(out), refused, err)
	}
}

func TestTokensReportChecks(t *testing.T) {
	t.Parallel()
	svc, _ := openTokens(t)
	ctx := context.Background()
	many := make([]json.RawMessage, harness.MaxReportItems+1)
	for i := range many {
		many[i] = tokenItem(fmt.Sprint(i), 1)
	}
	large := make([]json.RawMessage, harness.MaxReportItems)
	for i := range large {
		large[i] = json.RawMessage(`{"key":"` + fmt.Sprint(i) + `","pad":"` + strings.Repeat("x", 1000) + `"}`)
	}
	i := 0
	for name, c := range map[string]struct {
		waiter string
		in     *TokensReport
	}{
		"no reporter":       {"w1", tokens("other:s1", tokenItem("a", 1))},
		"no waiter":         {"", tokens("pulled:s1", tokenItem("a", 1))},
		"a waiter for none": {"w1", tokens("spooled:s1", tokenItem("a", 1))},
		"too many items":    {"w1", tokens("pulled:s1", many...)},
		"over 16 KiB":       {"w1", tokens("pulled:s1", large...)},
		"a negative cut":    {"w1", &TokensReport{Session: "pulled:s1", Cut: -1}},
		"an over-long key":  {"w1", tokens(strings.Repeat("s", 300), tokenItem("a", 1))},
		"no session id":     {"w1", &TokensReport{Session: "pulled:", Items: []json.RawMessage{tokenItem("a", 1)}}},
	} {
		i++
		if _, _, _, err := svc.recordTokens(ctx, c.waiter, spoolName(i), *c.in, false); !isCode(err, InvalidArgument) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func spoolDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "agent", usagespool.Name)
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := usagespool.Prepare(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func publish(t *testing.T, dir string, r SpoolReport) {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := usagespool.Publish(dir, r.Tokens.Session, b); err != nil {
		t.Fatal(err)
	}
}

func spooled(key string, input int) SpoolReport {
	return SpoolReport{Tokens: *tokens("spooled:s1", tokenItem(key, input))}
}

func TestSpoolDrainRecords(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	dir := spoolDir(t)
	publish(t, dir, spooled("r1", 10))
	publish(t, dir, spooled("r1", 10))
	publish(t, dir, spooled("r2", 10))
	if p := usagespool.NewDrainer(dir, svc).Pass(ctx); p.Err != nil || p.Applied != 3 {
		t.Fatalf("pass %+v", p)
	}
	_, items, err := s.UsageSeriesOf(ctx, "spooled:s1")
	if err != nil || len(items) != 2 || items[0].Origin != task.OriginSpool || items[0].Load != "" {
		t.Fatalf("items %+v %v", items, err)
	}
	if list, _ := os.ReadDir(dir); len(list) != 0 {
		t.Fatalf("left %d", len(list))
	}
}

// A crash after the commit and before the removal leaves the file.
func TestSpoolCrashCommitted(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	dir := spoolDir(t)
	r := spooled("c1", 5)
	r.Tokens.Cut = 1
	publish(t, dir, r)
	list, _ := os.ReadDir(dir)
	name := list[0].Name()
	body, _ := os.ReadFile(filepath.Join(dir, name))
	if _, err := svc.ApplySpoolReport(ctx, name, body, false); err != nil {
		t.Fatal(err)
	}
	if p := usagespool.NewDrainer(dir, svc).Pass(ctx); p.Applied != 1 {
		t.Fatalf("pass %+v", p)
	}
	series, items, _ := s.UsageSeriesOf(ctx, "spooled:s1")
	if len(items) != 1 || series.Cut != 1 {
		t.Fatalf("series %+v, items %d", series, len(items))
	}
}

// Two drains at once, each until the spool is empty.
func TestSpoolTwoDrains(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	dir := spoolDir(t)
	for i := range 40 {
		r := spooled(fmt.Sprint("k", i), 1)
		r.Tokens.Cut = 1
		publish(t, dir, r)
	}
	// Two drainers pass until each observes the spool empty: a pass is
	// bounded and may leave entries for the next one.
	deadline := time.Now().Add(2 * time.Minute)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				list, err := os.ReadDir(dir)
				if err != nil {
					errs <- err
					return
				}
				if len(list) == 0 {
					return
				}
				if time.Now().After(deadline) {
					errs <- fmt.Errorf("the spool still holds %d entries", len(list))
					return
				}
				if p := usagespool.NewDrainer(dir, svc).Pass(ctx); p.Err != nil {
					errs <- p.Err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	series, items, _ := s.UsageSeriesOf(ctx, "spooled:s1")
	if len(items) != 40 || series.Cut != 40 {
		t.Fatalf("series %+v, items %d", series, len(items))
	}
}

func TestSpoolFlagOutcomes(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	dir := spoolDir(t)
	flag := func(session string) {
		name := usagespool.FlagName(session)
		if session == "" {
			name = usagespool.LostAny
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(session), 0600); err != nil {
			t.Fatal(err)
		}
	}
	flag("spooled:s1")
	if p := usagespool.NewDrainer(dir, svc).Pass(ctx); p.Applied != 1 || p.Err != nil {
		t.Fatalf("a flag-only pass %+v", p)
	}
	series, items, err := s.UsageSeriesOf(ctx, "spooled:s1")
	if err != nil || series.LostAt == "" || series.FirstAt != "" || len(items) != 0 {
		t.Fatalf("series %+v %v", series, err)
	}
	for range 2 {
		flag("spooled:never")
		flag("other:x")
		flag("")
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%032x.json", 7)), []byte(`{"tokens":{},"extra":1}`), 0600); err != nil {
			t.Fatal(err)
		}
		usagespool.NewDrainer(dir, svc).Pass(ctx)
	}
	state, err := s.UsageSpoolState(ctx)
	if err != nil || state.LostAny == "" || state.Counts[task.RefusedNotRegistered] != 1 || state.Counts[spoolNotReporter] != 1 || state.Counts[spoolInvalid] != 1 {
		t.Fatalf("state %+v %v", state, err)
	}
	if _, _, err := s.UsageSeriesOf(ctx, "spooled:never"); err != task.ErrNotFound {
		t.Fatalf("an unregistered flag made a series: %v", err)
	}
}

func TestSpoolLossSticky(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	dir := spoolDir(t)
	write := func() {
		if err := os.WriteFile(filepath.Join(dir, usagespool.FlagName("spooled:s1")), []byte("spooled:s1"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	usagespool.NewDrainer(dir, svc).Pass(ctx)
	first, _, _ := s.UsageSeriesOf(ctx, "spooled:s1")
	publish(t, dir, spooled("a1", 3))
	write()
	usagespool.NewDrainer(dir, svc).Pass(ctx)
	after, items, _ := s.UsageSeriesOf(ctx, "spooled:s1")
	if first.LostAt == "" || after.LostAt != first.LostAt || len(items) != 1 || after.FirstAt == "" {
		t.Fatalf("first %+v, after %+v", first, after)
	}
}

// Text that json.Marshal would escape as HTML (the Mod's JSON.stringify does
// not), 16 items just under and just over the bound.
func TestTokensBoundIsTheWire(t *testing.T) {
	t.Parallel()
	svc, _ := openTokens(t)
	ctx := context.Background()
	padded := func(key string, pad int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"key":%q,"kind":"turn","usage":{"input":1,"output":1,"cacheRead":0,"cacheWrite":0},"pad":%q}`, key, strings.Repeat("<", pad)))
	}
	items := make([]json.RawMessage, harness.MaxReportItems)
	for i := range items {
		items[i] = padded(fmt.Sprint("w", i), 800)
	}
	in := tokens("pulled:s1", items...)
	if n, _ := wireSize(in); n > harness.MaxReportBytes {
		t.Fatalf("the fixture is %d bytes on the wire", n)
	}
	if b, _ := json.Marshal(in); len(b) <= harness.MaxReportBytes {
		t.Fatal("the fixture does not tell the encoders apart")
	}
	out, _, _, err := svc.recordTokens(ctx, "w1", spoolName(1), *in, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range out {
		if r.Result != task.ResultRecorded {
			t.Fatalf("item %d: %+v", i, r)
		}
	}
	// One byte over 1 KiB on the wire is cut; at 1 KiB it is taken.
	base, _ := wireSize(padded("e0", 0))
	at := padded("e1", harness.MaxReportItemBytes-base)
	over := padded("e2", harness.MaxReportItemBytes-base+1)
	out, _, _, err = svc.recordTokens(ctx, "w1", spoolName(2), *tokens("pulled:s1", at, over), false)
	if err != nil || out[0].Result != task.ResultRecorded || out[1].Reason != refusedCut {
		t.Fatalf("the item bound: %s %v", resultsOf(out), err)
	}
	// Over 16 KiB on the wire, the report is refused.
	for i := range items {
		items[i] = padded(fmt.Sprint("x", i), 1000)
	}
	if _, _, _, err := svc.recordTokens(ctx, "w1", spoolName(3), *tokens("pulled:s1", items...), false); !isCode(err, InvalidArgument) {
		t.Fatalf("over the bound: %v", err)
	}
}

func TestSpoolFlagHasNoLoadCheck(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	if err := svc.ApplySpoolLoss(ctx, usagespool.FlagName("pulled:s1"), "pulled:s1"); err != nil {
		t.Fatal(err)
	}
	if series, _, err := s.UsageSeriesOf(ctx, "pulled:s1"); err != nil || series.LostAt == "" {
		t.Fatalf("series %+v %v", series, err)
	}
	if _, _, _, err := svc.recordTokens(ctx, "", spoolName(1), *tokens("pulled:s1", tokenItem("a", 1)), false); !isCode(err, InvalidArgument) {
		t.Fatalf("items without a load: %v", err)
	}
}

func TestSpoolWaitsForRegistration(t *testing.T) {
	t.Parallel()
	svc, s := openTokens(t)
	ctx := context.Background()
	dir := spoolDir(t)
	newLoad := SpoolReport{Waiter: "w-new", Tokens: *tokens("pulled:s1", tokenItem("first", 5))} // a load that has not registered
	unknown := SpoolReport{Tokens: *tokens("spooled:never", tokenItem("u", 1))}                  // a session the ledger does not know
	publish(t, dir, newLoad)
	publish(t, dir, unknown)
	d := usagespool.NewDrainer(dir, svc)
	for range 2 {
		if p := d.Pass(ctx); p.Err != nil || p.Kept != 2 || p.Applied != 0 || p.Refused != 0 {
			t.Fatalf("young: %+v", p)
		}
	}
	if st, _ := s.UsageSpoolState(ctx); len(st.Counts) != 0 {
		t.Fatalf("a kept report was counted: %+v", st.Counts)
	}
	if _, items, _ := s.UsageSeriesOf(ctx, "pulled:s1"); len(items) != 0 {
		t.Fatalf("a kept report wrote: %+v", items)
	}
	if list, _ := os.ReadDir(dir); len(list) != 2 {
		t.Fatalf("kept files: %d", len(list))
	}
	// The load registers: its report is recorded at the next pass.
	if _, _, err := s.RegisterSessionWaiter(ctx, "pulled:s1", "w-new", &task.AgentRegistration{Harness: "pulled", Surface: "cli", NativeKey: "s1"}); err != nil {
		t.Fatal(err)
	}
	if p := d.Pass(ctx); p.Applied != 1 || p.Kept != 1 {
		t.Fatalf("after the registration: %+v", p)
	}
	if _, items, _ := s.UsageSeriesOf(ctx, "pulled:s1"); len(items) != 1 || items[0].State != task.ItemRecorded || items[0].Load != "w-new" {
		t.Fatalf("items %+v", items)
	}
	// The other file grows old: refused and counted, once, then gone.
	list, _ := os.ReadDir(dir)
	old := time.Now().Add(-usagespool.ReportWait - time.Second)
	if err := os.Chtimes(filepath.Join(dir, list[0].Name()), old, old); err != nil {
		t.Fatal(err)
	}
	if p := d.Pass(ctx); p.Applied != 1 || p.Kept != 0 {
		t.Fatalf("an old file: %+v", p)
	}
	if st, _ := s.UsageSpoolState(ctx); st.Counts[task.RefusedNotRegistered] != 1 {
		t.Fatalf("counts %+v", st.Counts)
	}
	if list, _ := os.ReadDir(dir); len(list) != 0 {
		t.Fatalf("left %d", len(list))
	}
	// A file the ledger settled is a repeat, also as a young file.
	body, _ := json.Marshal(unknown)
	if wait, err := svc.ApplySpoolReport(ctx, list[0].Name(), body, true); err != nil || wait {
		t.Fatalf("a settled file: wait %v, %v", wait, err)
	}
	if st, _ := s.UsageSpoolState(ctx); st.Counts[task.RefusedNotRegistered] != 1 {
		t.Fatalf("a repeat counted again: %+v", st.Counts)
	}
}
