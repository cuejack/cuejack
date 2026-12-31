package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
)

func usageText(a service.UsageAnswer) string {
	var b bytes.Buffer
	showTokenUsage(&b, a)
	return b.String()
}

func TestTokenUsageText(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	c := func(v int) *int { return &v }
	sum := service.UsageSum{Input: service.KindSum{Tokens: n(120)}, Output: service.KindSum{Tokens: n(30), Partial: true},
		CacheRead: service.KindSum{Incomplete: 2, Partial: true}, CacheWrite: service.KindSum{Tokens: n(0)},
		Reasoning: service.KindSum{NotGiven: 4, Partial: true},
		Records:   5, UnknownRecords: map[string]int{"recovered": 1, "not_captured": 1, "refused": 1}, FallbackModelRecords: 1,
		PartialRecords: map[string]int{"nested_calls": 2, "subagents": 1}, Caveats: map[string]int{"zero_or_missing": 1}}
	a := service.UsageAnswer{By: service.UsageByDay, Zone: "Europe/Berlin", Total: sum,
		Groups:    []service.UsageGroup{{Key: "2026-11-10", UsageSum: sum}},
		Rest:      &service.UsageSum{Records: 2},
		GroupsCut: &service.UsageCut{Shown: 1, Of: 2, Reason: "limit", Kept: "newest", From: "2026-11-10"},
		NotCounted: []service.NotCounted{{Source: "after_turn", Harness: "claude", Records: c(1)}, {Source: "side_calls", Harness: "claude", Records: c(3)},
			{Source: "side_calls", Harness: "codex", Records: c(2)}, {Source: service.NotCountedRemoteDelegations, Count: c(3)}},
		Declared: service.UsageDeclared{Records: 3, NotRecorded: 2, AsObserved: 2},
		Machines: []service.UsageMachine{{ID: "m", State: "answered", CapturedSince: "2026-11-09T10:00:00.000000000Z",
			ItemsSince: "2026-11-12T08:00:00.000000000Z", Coverage: service.UsageCoveragePartial,
			Ranges: []service.UsageRange{{Source: service.UsageSourceTurnRows}, {Source: service.UsageSourceRecovered, Since: "2026-11-09T10:00:00.000000000Z"},
				{Source: service.UsageSourceSessionItems, Since: "2026-11-12T08:00:00.000000000Z"}},
			Loss: []service.UsageLoss{{Evidence: service.UsageLossCut, Scope: service.UsageScopeCounted, Count: 3, Series: 2},
				{Evidence: service.UsageLossLost, Scope: service.UsageScopeCounted, Series: 1, Since: "T"},
				{Evidence: service.UsageLossRefused, Scope: service.UsageScopeCounted, Reason: "invalid", Count: 2},
				{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: "not_registered", Count: 4},
				{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: "not_a_reporter", Count: 1}}}}}
	out := usageText(a)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.HasPrefix(lines[0], "DAY (Europe/Berlin)") || !strings.Contains(lines[0], "RECORDS") || strings.Contains(lines[0], "PARTIAL") ||
		!strings.HasPrefix(lines[1], "2026-11-10") || !strings.HasPrefix(lines[2], "rest") || !strings.HasPrefix(lines[3], "total") {
		t.Fatalf("the table does not lead:\n%s", out)
	}
	for _, want := range []string{
		"120", "-", // input reported; cache read never reported
		"records without usage: 3 (not captured 1, recovered 1, refused 1); their tokens are unknown",
		"unreadable: cache read in 2 rows",
		"not reported: reasoning in 4 rows",
		"caveats: zero or missing 1 records",
		"model taken from the turn end: 1 records",
		"partly counted: 3 records (nested calls 2, subagents 1)",
		"not counted: after turn, side calls, remote delegations 3",
		"declaration not recorded: 2 records; what they do not count is unknown",
		"as observed: 2 records; each observation is counted once",
		"days: known from 2026-11-10; before it a day can have no row or lack a part, and its usage is in the rest row",
		"groups: the newest 1 of 2 shown; the rest row holds the others",
		"coverage: every turn of a task is counted since " + when("2026-11-09T10:00:00.000000000Z") + "; before that, only turns with usage are counted and others are unknown",
		"coverage: sessions report usage since " + when("2026-11-12T08:00:00.000000000Z") + "; before that, their usage is unknown",
		"loss: cut 3 in 2 sessions, lost in 1 sessions, refused invalid 2; these observations are in no record, in any range",
		"reports from sessions that Cuejack does not manage: 4, not counted",
		"reports from sessions that no plugin counts: 1, not counted",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	for _, name := range []string{"claude", "codex", "Claude", "Codex", "hook", "Mod"} {
		if strings.Contains(out, name) {
			t.Fatalf("the text names %q:\n%s", name, out)
		}
	}
	if strings.Contains(out, "rest     0") {
		t.Fatalf("an unreported kind printed as 0:\n%s", out)
	}
	// A sum over the largest number has no number and one line.
	big := service.UsageAnswer{Total: service.UsageSum{Input: service.KindSum{Overflow: true, Partial: true}}}
	if out := usageText(big); !strings.Contains(out, "too large to sum: input") || !strings.Contains(out, "total  -") {
		t.Fatalf("overflow:\n%s", out)
	}
}

func TestTokenUsageZone(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-zone-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := local.SocketPath(dir, service.Owner)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	n := int64(7)
	sum := service.UsageSum{Records: 1, Input: service.KindSum{Tokens: &n}}
	asked := make(chan url.Values, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, wire.Text)
		q := r.URL.Query()
		asked <- q
		a := service.UsageAnswer{By: q.Get("by"), Coverage: service.UsageCoverageComplete, Total: sum, NotCounted: []service.NotCounted{},
			Machines: []service.UsageMachine{{ID: "synthetic", State: service.UsageAnswered, Coverage: service.UsageCoverageComplete}}}
		if a.By == service.UsageByDay {
			a.Groups = []service.UsageGroup{{Key: "2026-11-01", UsageSum: sum}}
			a.Zone = cmp.Or(q.Get("zone"), "Asia/Shanghai")
		}
		json.NewEncoder(w).Encode(a)
	})}
	go srv.Serve(l)
	defer srv.Close()
	out, stderr, err := run(dir, "usage", "--by", "day", "--zone", "Europe/Berlin", "--since", "2026-11-01", "--until", "2026-11-02")
	if q := <-asked; err != nil || q.Get("zone") != "Europe/Berlin" || q.Get("since") != "2026-11-01" || q.Get("until") != "2026-11-02" || !strings.HasPrefix(out, "DAY (Europe/Berlin)") {
		t.Fatalf("%v: %v\n%s\n%s", q, err, out, stderr)
	}
	// Without --zone the daemon's own zone is the one in the header.
	out, stderr, err = run(dir, "usage", "--by", "day")
	if q := <-asked; err != nil || q.Has("zone") || !strings.HasPrefix(out, "DAY (Asia/Shanghai)") {
		t.Fatalf("%v: %v\n%s\n%s", q, err, out, stderr)
	}
	out, stderr, err = run(dir, "usage", "--by", "day", "--json")
	var got service.UsageAnswer
	if <-asked; err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Zone != "Asia/Shanghai" {
		t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
	// A read that cuts no day needs no zone in the answer.
	if out, stderr, err = run(dir, "usage", "--by", "model"); err != nil || !strings.Contains(out, "total") {
		t.Fatalf("%v\n%s\n%s", err, out, stderr)
	}
}

func TestTokenUsageCoverageText(t *testing.T) {
	m := service.UsageMachine{ID: "m", State: service.UsageAnswered, CapturedSince: "2026-11-09T10:00:00.000000000Z", ItemsSince: "2026-11-12T08:00:00.000000000Z", Coverage: service.UsageCoverageComplete,
		Ranges: []service.UsageRange{{Source: service.UsageSourceTurnRows, Since: "S"}, {Source: service.UsageSourceRecovered, Since: "S"},
			{Source: service.UsageSourceSessionItems, Since: "S"}}}
	a := service.UsageAnswer{Since: "S", Machines: []service.UsageMachine{m}}
	if out := usageText(a); strings.Contains(out, "coverage") || strings.Contains(out, "loss") || strings.Contains(out, "refused") {
		t.Fatalf("a complete answer:\n%s", out)
	}
	// Refusals of sessions that are not counted leave the coverage
	// complete: their one line, and no coverage or loss line.
	m.Loss = []service.UsageLoss{{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: "not_registered", Count: 7}}
	a.Machines = []service.UsageMachine{m}
	if out := usageText(a); strings.Contains(out, "coverage") || strings.Contains(out, "loss:") ||
		!strings.Contains(out, "reports from sessions that Cuejack does not manage: 7, not counted\n") {
		t.Fatalf("refusals outside the scope:\n%s", out)
	}
	m.Loss = nil
	m.Coverage, m.ItemsSince, m.Ranges = service.UsageCoveragePartial, "", m.Ranges[:2]
	a.Machines = []service.UsageMachine{m}
	out := usageText(a)
	if !strings.Contains(out, "coverage: no session reported usage; the usage of sessions is unknown") || strings.Count(out, "coverage") != 1 {
		t.Fatalf("no item:\n%s", out)
	}
}

func TestTokenUsageOutsideText(t *testing.T) {
	m := service.UsageMachine{ID: "m", State: service.UsageAnswered, Coverage: service.UsageCoverageComplete,
		Loss: []service.UsageLoss{
			{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: service.UsageRefusedNotRegistered, Harness: "codex", Count: 47},
			{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: service.UsageRefusedNotRegistered, Count: 3},
			{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: service.UsageRefusedNotReporter, Count: 1},
			{Evidence: service.UsageLossRefused, Scope: service.UsageScopeOutside, Reason: "some_new_reason", Count: 2}}}
	out := usageText(service.UsageAnswer{Machines: []service.UsageMachine{m}})
	for _, want := range []string{
		"reports from Codex sessions that Cuejack does not manage: 47, not counted\n",
		"reports from sessions that Cuejack does not manage: 3, not counted\n",
		"reports from sessions that no plugin counts: 1, not counted\n",
		"reports from sessions refused as some new reason: 2, not counted\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "coverage") || strings.Contains(out, "loss:") {
		t.Fatalf("refusals outside the scope changed the coverage:\n%s", out)
	}
}

func TestTokenUsageMachinesText(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	c := func(v int) *int { return &v }
	mini := service.UsageMachine{ID: "mch_a", Name: "mini", State: service.UsageAnswered, AsOf: "T", CapturedSince: "2026-11-09T10:00:00.000000000Z",
		ItemsSince: "2026-11-12T08:00:00.000000000Z", Coverage: service.UsageCoverageComplete}
	mbp := service.UsageMachine{ID: "mch_b", Name: "mbp", State: service.UsageUnreachable, Reason: "Machine mbp is not reachable."}
	sum := service.UsageSum{Input: service.KindSum{Tokens: n(120)}, Output: service.KindSum{Tokens: n(30)}, Records: 5}
	a := service.UsageAnswer{By: service.UsageByRepository, Coverage: service.UsageCoveragePartial, Total: sum,
		Groups:     []service.UsageGroup{{Key: "/Users/me/app/.git", Machine: "mch_a", UsageSum: sum}, {Machine: "mch_a"}},
		NotCounted: []service.NotCounted{{Source: service.NotCountedRemoteDelegations, Machine: "mch_b", Count: c(3)}},
		Machines:   []service.UsageMachine{mini, mbp}}
	out := usageText(a)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.HasPrefix(lines[0], "REPOSITORY") || !strings.HasPrefix(lines[1], "mini:/Users/me/app/.git ") || !strings.HasPrefix(lines[2], "mini:- ") ||
		!strings.HasPrefix(lines[3], "total") {
		t.Fatalf("the table:\n%s", out)
	}
	for _, want := range []string{
		"not counted: remote delegations to mbp 3",
		"machine mbp: no answer (unreachable); its usage is not in the total. Machine mbp is not reachable.",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if len(lines) != 6 || strings.Contains(out, "machine mini") {
		t.Fatalf("a machine with complete coverage has a line:\n%s", out)
	}
	// One machine: the key as it is, and the lines without a lead.
	a.Machines = []service.UsageMachine{mini}
	if out := usageText(a); !strings.Contains(out, "\n/Users/me/app/.git ") || strings.Contains(out, "mini") {
		t.Fatalf("one machine:\n%s", out)
	}
	// Both answered, one with partial coverage: its lines name it.
	other := mini
	other.ID, other.Name, other.Coverage = "mch_b", "mbp", service.UsageCoveragePartial
	other.Ranges = []service.UsageRange{{Source: service.UsageSourceRecovered, Since: other.CapturedSince}, {Source: service.UsageSourceSessionItems, Since: other.ItemsSince}}
	b := service.UsageAnswer{By: service.UsageByMachine, Total: sum, Coverage: service.UsageCoveragePartial, Machines: []service.UsageMachine{mini, other},
		Groups: []service.UsageGroup{{Key: "mch_b", UsageSum: sum}, {Key: "mch_a"}, {Key: "mch_gone"}},
		Rest:   &service.UsageSum{Records: 2}, GroupsCut: &service.UsageCut{Shown: 3, Of: 9, Reason: "machine", Kept: "largest"}}
	b.Machines[1].GroupsCut = true
	out = usageText(b)
	lines = strings.Split(strings.TrimSpace(out), "\n")
	if !strings.HasPrefix(lines[0], "MACHINE") || !strings.HasPrefix(lines[1], "mbp ") || !strings.HasPrefix(lines[2], "mini ") || !strings.HasPrefix(lines[3], "mch_gone ") {
		t.Fatalf("the machine table:\n%s", out)
	}
	for _, want := range []string{
		"machine mbp: coverage: every turn of a task is counted since",
		"machine mbp: coverage: sessions report usage since",
		"machine mbp: cut its own groups; the rest row holds what it cut, and a row marked (part) lacks it",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "machine mini:") {
		t.Fatalf("a machine with complete coverage has a line:\n%s", out)
	}
	for _, text := range []string{usageText(a), out} {
		if low := strings.ToLower(text); strings.Contains(low, "claude") || strings.Contains(low, "codex") || strings.Contains(low, "federation") {
			t.Fatalf("the text names a mechanism:\n%s", text)
		}
	}
}

// The answers of v0.1.0-rc1-2816 and of the step 89 build, as captured,
// name no wire version.
func TestTokenUsageOldDaemon(t *testing.T) {
	for _, build := range []string{"rc1-2816", "rc1-2790"} {
		raw, err := os.ReadFile(filepath.Join("..", "service", "testdata", "usage-wire", build+"-owner-usage-by-day.json"))
		if err != nil {
			t.Fatal(err)
		}
		dir, err := os.MkdirTemp("/tmp", "cj-cli-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		sock := local.SocketPath(dir, service.Owner)
		if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		asked := make(chan string, 4)
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked <- r.URL.RequestURI()
			w.Header().Set("Content-Type", "application/json")
			w.Write(raw)
		})}
		go srv.Serve(l)
		defer srv.Close()
		for _, args := range [][]string{{"usage", "--by", "day"}, {"usage", "--machine", "this"}, {"usage", "--json"}} {
			out, stderr, err := run(dir, args...)
			if err == nil || !strings.Contains(err.Error()+stderr, "the Cuejack daemon is older than this cuejack") || !strings.Contains(err.Error()+stderr, "cuejack service restart") ||
				strings.Contains(out, "total") || strings.Contains(out, "records") {
				t.Fatalf("%s %v: %v\n%s\n%s", build, args, err, out, stderr)
			}
			if uri := <-asked; !strings.HasPrefix(uri, "/v1/usage?") || !strings.Contains(uri, "machines=true") {
				t.Fatalf("the request = %s", uri)
			}
		}
	}
}

func TestTokenUsageMarksText(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	c := func(v int) *int { return &v }
	mini := service.UsageMachine{ID: "mch_a", Name: "mini", State: service.UsageAnswered, Coverage: service.UsageCoverageComplete, History: "hep_1"}
	mbp := service.UsageMachine{ID: "mch_b", Name: "mbp", State: service.UsageAnswered, Coverage: service.UsageCoverageComplete, History: "hep_3", HistoryChanged: true}
	sum := service.UsageSum{Input: service.KindSum{Tokens: n(10), Partial: true}, Records: 1}
	a := service.UsageAnswer{By: service.UsageByModel, Coverage: service.UsageCoverageComplete, Total: sum, Machines: []service.UsageMachine{mini, mbp},
		Groups:     []service.UsageGroup{{Key: "m1", UsageSum: sum}, {Key: "m0", Lacking: true, UsageSum: sum}},
		NotCounted: []service.NotCounted{{Source: service.NotCountedRemoteDelegations, Machine: "mch_b", History: "hep_2", Count: c(2)}}}
	out := usageText(a)
	for _, want := range []string{"\nm1 ", "\nm0 (part) ", "not counted: remote delegations to mbp (its earlier history) 2",
		"machine mbp: its history changed; work given to its earlier history is not in its answer and stays not counted"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	a.By = service.UsageBySession
	a.Groups = []service.UsageGroup{{Key: "ses_1", Machine: "mch_a", UsageSum: sum}, {Machine: "mch_b", AllOfMachine: true, UsageSum: sum}}
	if out := usageText(a); !strings.Contains(out, "\nmini:ses_1 ") || !strings.Contains(out, "\nmbp:(all its sessions) ") {
		t.Fatalf("sessions:\n%s", out)
	}
}

func TestTokenUsagePriceCompatibility(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-price-cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := local.SocketPath(dir, service.Owner)
	if err := os.MkdirAll(filepath.Dir(sock), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	n := int64(1250)
	info := price.Embedded().Info()
	a := service.UsageAnswer{Coverage: service.UsageCoverageComplete, NotCounted: []service.NotCounted{},
		Total:    service.UsageSum{Records: 1, Input: service.KindSum{Tokens: &n}, Amount: &price.Amount{Partial: true, UnpricedRecords: 1, Unpriced: map[string]int{"no_price": 1}}},
		Machines: []service.UsageMachine{{ID: "synthetic", State: service.UsageAnswered, Coverage: service.UsageCoverageComplete, Prices: &info}}}
	asked := make(chan string, 2)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, wire.Text)
		asked <- r.URL.Query().Get("prices")
		json.NewEncoder(w).Encode(a)
	})}
	go srv.Serve(listener)
	defer srv.Close()
	out, stderr, err := run(dir, "usage")
	if err != nil || !strings.Contains(out, "REFERENCE USD") || !strings.Contains(out, "1250") || !strings.Contains(out, "1 unpriced records (no price 1)") || <-asked != "true" {
		t.Fatal(out, stderr, err)
	}
	out, stderr, err = run(dir, "usage", "--json")
	var got service.UsageAnswer
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || got.Total.Amount == nil || got.Total.Amount.PicoUSD != nil || *got.Total.Input.Tokens != 1250 || got.Total.Amount.UnpricedRecords != 1 || <-asked != "true" {
		t.Fatal(out, stderr, err)
	}
	amount := price.Amount{}
	amount.Add(1250, 2000000)
	amount.Merge(amount)
	a.Total.Amount = &amount
	info.State = "failed"
	a.Machines[0].Prices = &info
	// Text is synthetic; the exact half-cent merge displays one cent.
	out = usageText(a)
	if !strings.Contains(out, "0.01") || !strings.Contains(out, "reference prices: failed") || strings.Contains(out, "arbitrarily stale") {
		t.Fatal(out)
	}
}

// A task's view shows its tokens and its reference cost beside them: at
// list price, a floor when spend is not counted, "-" when no amount is
// known, and what is not counted.
func TestTaskUsageText(t *testing.T) {
	n := func(v int64) *int64 { return &v }
	c := func(v int) *int { return &v }
	usd := "3.19"
	a := service.UsageAnswer{Total: service.UsageSum{Records: 2, Input: service.KindSum{Tokens: n(233266)}, Output: service.KindSum{Tokens: n(45976)},
		Amount: &price.Amount{USD: &usd}},
		NotCounted: []service.NotCounted{{Source: "child_threads", Harness: "codex", Records: c(2)},
			{Source: service.NotCountedRunningTurns, Harness: "codex", Records: c(1)}}}
	var b bytes.Buffer
	showTask(&b, service.TaskDetail{Task: service.Task{ID: "task_u"}, Usage: &a})
	text := b.String()
	for _, want := range []string{"usage       input 233266, output 45976, cache read -, cache write -, reasoning -; 2 records",
		"reference cost USD 3.19 at list price, at least: some spend is not counted", "not counted: child threads, running turns"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	a.NotCounted, a.Total.Amount = nil, &price.Amount{Partial: true}
	if got := taskUsageLines(a); len(got) < 2 || got[1] != "reference cost -" {
		t.Fatalf("lines = %q", got)
	}
	usd = "0.10"
	a.Total.Amount = &price.Amount{USD: &usd, Partial: true}
	if got := taskUsageLines(a); got[1] != "reference cost USD 0.10 at list price, partial" {
		t.Fatalf("lines = %q", got)
	}
	// A task's read has no session items by design: its partial coverage
	// states the turns and the prices, never that no session reported.
	a.Total.Amount = &price.Amount{USD: &usd}
	a.Machines = []service.UsageMachine{{ID: "mch_a", State: service.UsageAnswered, CapturedSince: "2026-11-01T00:00:00Z",
		Coverage: service.UsageCoveragePartial, Prices: &price.Info{State: "embedded"},
		Ranges: []service.UsageRange{{Source: service.UsageSourceTurnRows}, {Source: service.UsageSourceRecovered, Since: "2026-11-01T00:00:00Z"}}}}
	task := strings.Join(taskUsageLines(a), "\n")
	if strings.Contains(task, "no session reported usage") || !strings.Contains(task, "coverage: every turn of a task is counted since") ||
		!strings.Contains(task, "reference prices: embedded") {
		t.Fatalf("task lines:\n%s", task)
	}
	// The owner's read includes the sessions' items: there the line stays.
	if owner := usageText(a); !strings.Contains(owner, "coverage: no session reported usage") {
		t.Fatalf("owner text:\n%s", owner)
	}
}

// A partial amount names the models without a price, bounded; only an answer
// by model knows them. A partial check says where its models are named.
func TestUsagePartialNamesModels(t *testing.T) {
	gap := func(n int) *price.Amount {
		return &price.Amount{Partial: true, UnpricedRecords: n, Unpriced: map[string]int{"no_price": n}}
	}
	info := price.Embedded().Info()
	info.State = "partial"
	a := service.UsageAnswer{By: service.UsageByModel, Total: service.UsageSum{Records: 13, Amount: gap(12)},
		Machines: []service.UsageMachine{{ID: "synthetic", State: service.UsageAnswered, Coverage: service.UsageCoverageComplete, Prices: &info}}}
	for i := range 12 {
		a.Groups = append(a.Groups, service.UsageGroup{Key: fmt.Sprintf("new-%02d", i), UsageSum: service.UsageSum{Records: 1, Amount: gap(1)}})
	}
	priced := price.Amount{}
	priced.Add(1, 1)
	a.Groups = append(a.Groups, service.UsageGroup{Key: "known", UsageSum: service.UsageSum{Records: 1, Amount: &priced}})
	out := usageText(a)
	if !strings.Contains(out, `(no price 12); no price for "new-00", `) || !strings.Contains(out, `"new-09" and 2 more`) || strings.Contains(out, `"known"`) ||
		!strings.Contains(out, "reference prices: partial; never fully checked; `cuejack price refresh` on the machine names the models") {
		t.Fatal(out)
	}
	a.By, a.Groups = "", nil
	if out := usageText(a); !strings.Contains(out, "(no price 12); `cuejack usage --by model` names the models without a price") {
		t.Fatal(out)
	}
}
