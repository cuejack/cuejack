package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestUsageTool(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b"}, nil))
	taskID := d["taskId"].(string)
	ctx := context.Background()
	c, _ := store.Context(ctx, d["contextId"].(string))
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, _ := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	reported := func(n int64) harness.TokenCount { return harness.TokenCount{State: harness.TokensReported, Value: n} }
	u := &task.ObservedUsage{State: task.UsageReported, Provider: "fake", TurnUsage: harness.TurnUsage{Decoder: "fake.1", Source: harness.SourceModelUsage,
		Models: []harness.ModelUsage{{Model: "model-a", ModelFrom: harness.ModelFromAdapter, Use: harness.UseTurn, Input: reported(7), Output: reported(3),
			CacheRead: reported(0), CacheWrite: reported(0), Reasoning: harness.TokenCount{State: harness.TokensNotGiven}}}}}
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn", Usage: u}}); err != nil {
		t.Fatal(err)
	}

	got := ok(t, use(t, p, "usage", map[string]any{"by": "task"}, nil))
	total := got["total"].(map[string]any)
	if total["input"].(map[string]any)["tokens"] != float64(7) || total["reasoning"].(map[string]any)["tokens"] != nil ||
		total["reasoning"].(map[string]any)["notGiven"] != float64(1) || total["records"] != float64(1) {
		t.Fatalf("usage = %v", got)
	}
	if g := got["groups"].([]any); len(g) != 1 || g[0].(map[string]any)["key"] != taskID {
		t.Fatalf("groups = %v", g)
	}
	if got["machines"] == nil || got["notCounted"] == nil || got["declared"] == nil ||
		total["input"].(map[string]any)["partial"] != false || total["reasoning"].(map[string]any)["partial"] != true {
		t.Fatalf("usage = %v", got)
	}
	// The groups of the one shape, and the tool's text: plain, with the
	// fields to read before a total, and no harness name.
	for by, key := range map[string]string{"harness": "fake", "use": harness.UseTurn, "model": "model-a"} {
		g := ok(t, use(t, p, "usage", map[string]any{"by": by}, nil))["groups"].([]any)
		if len(g) != 1 || g[0].(map[string]any)["key"] != key {
			t.Fatalf("by %s = %v", by, g)
		}
	}
	for _, x := range call(t, p, "tools/list", nil)["tools"].([]any) {
		tool := x.(map[string]any)
		if tool["name"] != "usage" {
			continue
		}
		text := tool["description"].(string)
		schema, _ := json.Marshal(tool["inputSchema"])
		for _, want := range []string{"`partial`", "`unknownRecords`", "`partialRecords`", "`notCounted`"} {
			if !strings.Contains(text, want) {
				t.Fatalf("the tool's text lacks %s: %s", want, text)
			}
		}
		if len(text) > 240 || strings.Contains(strings.ToLower(text+string(schema)), "claude") || strings.Contains(strings.ToLower(text+string(schema)), "codex") ||
			!strings.Contains(string(schema), `"harness"`) || !strings.Contains(string(schema), `"use"`) || strings.Contains(string(schema), `"provider"`) ||
			strings.Contains(string(schema), `"machine"`) || !strings.Contains(text, "on this machine") ||
			// Days are the daemon's local days.
			!strings.Contains(string(schema), "newest days (local zone)") {
			t.Fatalf("the tool's text: %s\n%s", text, schema)
		}
	}
	// The tool is this machine's read. It takes no machine, and its answer
	// has one machine and no merged coverage.
	fails(t, use(t, p, "usage", map[string]any{"by": "machine"}, nil), service.InvalidArgument)
	fails(t, use(t, p, "usage", map[string]any{"machine": "this"}, nil), service.InvalidArgument)
	if one := ok(t, use(t, p, "usage", nil, nil)); len(one["machines"].([]any)) != 1 || one["coverage"] != nil || one["machine"] != nil {
		t.Fatalf("the tool's read = %v", one)
	}
	fails(t, use(t, p, "usage", map[string]any{"by": "week"}, nil), service.InvalidArgument)
	fails(t, use(t, p, "usage", map[string]any{"since": "yesterday"}, nil), service.InvalidArgument)
	other := originatorPeer(t, dir, Explicit("you"))
	if theirs := ok(t, use(t, other, "usage", nil, nil)); theirs["total"].(map[string]any)["records"] != float64(0) {
		t.Fatalf("another originator reads %v", theirs)
	}

	if compact := ok(t, use(t, p, "task", map[string]any{"taskId": taskID}, nil)); compact["usage"] != nil {
		t.Fatalf("the compact view has usage: %v", compact["usage"])
	}
	full := ok(t, use(t, p, "task", map[string]any{"taskId": taskID, "detail": true}, nil))
	view, _ := full["usage"].(map[string]any)
	if view == nil || view["total"].(map[string]any)["input"].(map[string]any)["tokens"] != float64(7) || view["groups"] != nil {
		t.Fatalf("detail usage = %v", full["usage"])
	}
}

// usageService answers usage with a fixed answer, as the daemon would.
type usageService struct {
	Service
	answer service.UsageAnswer
}

func (u usageService) Usage(context.Context, service.UsageQuery) (service.UsageAnswer, error) {
	return u.answer, nil
}
func (usageService) Resolve(_ context.Context, originator string) (string, error) {
	return originator, nil
}

// The 256 KiB bound holds for the MCP result, which carries the answer as
// structured content and as escaped JSON text, as the wires encode it. An
// answer that fits the local API's document is cut further here: top groups
// stay, the others go to rest, the total stays.
func TestUsageResultFitsTheWire(t *testing.T) {
	t.Parallel()
	local := func(a service.UsageAnswer) int {
		var b bytes.Buffer
		json.NewEncoder(&b).Encode(a)
		return b.Len()
	}
	for _, c := range []struct {
		name string
		key  func(i int) string
	}{
		{"ascii keys", func(i int) string { return fmt.Sprintf("/repo/%04d/", i) + strings.Repeat("r", 4080) }},
		{"backslash keys", func(i int) string { return fmt.Sprintf("/repo/%04d/", i) + strings.Repeat(`\`, 4080) }},
	} {
		a := service.UsageAnswer{By: service.UsageByRepository, NotCounted: []service.NotCounted{}, Machines: []service.UsageMachine{}}
		for i := range service.UsageGroupsDefault {
			n := int64(1000 - i)
			g := service.UsageGroup{Key: c.key(i), UsageSum: service.UsageSum{Records: 1}}
			g.Input.Tokens = &n
			total := a.Total.Input.Tokens
			sum := n
			if total != nil {
				sum += *total
			}
			a.Total.Input.Tokens, a.Total.Records = &sum, a.Total.Records+1
			a.Groups = append(a.Groups, g)
		}
		// The daemon's own bound, on its document.
		service.FitUsage(&a, service.UsageAnswerMax, local)
		inner := local(a)
		r := machineCall(t, usageService{answer: a}, "usage", `{"by":"repository"}`)
		if r.IsError {
			t.Fatal(r.Text)
		}
		wire, _ := json.Marshal(r.wire())
		var frame bytes.Buffer
		enc := json.NewEncoder(&frame)
		enc.SetEscapeHTML(false)
		enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": r.wire()})
		if len(wire) > service.UsageAnswerMax || frame.Len() > service.UsageAnswerMax+64 {
			t.Fatalf("%s: result %d, frame %d bytes", c.name, len(wire), frame.Len())
		}
		got := r.Structured.(service.UsageAnswer)
		t.Logf("%s: inner document %d bytes (%d groups); MCP result %d bytes, stdio frame %d bytes (%d groups)",
			c.name, inner, len(a.Groups), len(wire), frame.Len(), len(got.Groups))
		sum := *got.Rest
		for _, g := range got.Groups {
			sum.Records += g.Records
			*sum.Input.Tokens += *g.Input.Tokens
		}
		if got.GroupsCut == nil || got.GroupsCut.Reason != "size" || got.GroupsCut.Of != service.UsageGroupsDefault ||
			got.Total.Records != service.UsageGroupsDefault || sum.Records != got.Total.Records || *sum.Input.Tokens != *got.Total.Input.Tokens ||
			*got.Groups[0].Input.Tokens != 1000 {
			t.Fatalf("%s: cut %+v, total %+v, groups and rest %+v", c.name, got.GroupsCut, got.Total, sum)
		}
	}
}

// boundaryUsage is an answer of 50 repository groups whose keys are as long
// as they can be while the bare (legacy) tool result stays within
// UsageAnswerMax: the modern fields then put a result that was measured
// bare above the bound.
func boundaryUsage(t *testing.T) service.UsageAnswer {
	t.Helper()
	build := func(n int) service.UsageAnswer {
		a := service.UsageAnswer{By: service.UsageByRepository, NotCounted: []service.NotCounted{}, Machines: []service.UsageMachine{}}
		var sum int64
		for i := range service.UsageGroupsDefault {
			v := int64(1000 - i)
			sum += v
			g := service.UsageGroup{Key: fmt.Sprintf("/repo/%04d/", i) + strings.Repeat("r", n), UsageSum: service.UsageSum{Records: 1}}
			g.Input.Tokens = &v
			g.Amount = &price.Amount{}
			g.Amount.Add(v, 2000000)
			if a.Total.Amount == nil {
				a.Total.Amount = &price.Amount{}
			}
			a.Total.Amount.Merge(*g.Amount)
			a.Groups = append(a.Groups, g)
		}
		a.Total.Input.Tokens, a.Total.Records = &sum, service.UsageGroupsDefault
		return a
	}
	bare := func(a service.UsageAnswer) int { b, _ := json.Marshal(structured(a).wire()); return len(b) }
	lo, hi := 1, 8000
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if bare(build(mid)) <= service.UsageAnswerMax {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	a := build(lo)
	if size := bare(a); size > service.UsageAnswerMax || service.UsageAnswerMax-size > 120 {
		t.Fatalf("fixture: bare result %d bytes", size)
	}
	return a
}

// checkUsageResult checks one completed result as received: within the
// bound, and groups plus rest equal the total.
func checkUsageResult(t *testing.T, name string, raw []byte) (groups int) {
	t.Helper()
	var r struct {
		ResultType string              `json:"resultType"`
		Structured service.UsageAnswer `json:"structuredContent"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	a := r.Structured
	sum, turns := int64(0), 0
	var money price.Amount
	for _, g := range a.Groups {
		sum, turns = sum+*g.Input.Tokens, turns+g.Records
		if g.Amount != nil {
			money.Merge(*g.Amount)
		}
	}
	if a.Rest != nil {
		sum, turns = sum+*a.Rest.Input.Tokens, turns+a.Rest.Records
		if a.Rest.Amount != nil {
			money.Merge(*a.Rest.Amount)
		}
	}
	t.Logf("%s: completed result %d bytes, %d groups shown", name, len(raw), len(a.Groups))
	if len(raw) > service.UsageAnswerMax || sum != *a.Total.Input.Tokens || turns != a.Total.Records || a.Total.Records != service.UsageGroupsDefault {
		t.Fatalf("%s: %d bytes; groups and rest %d tokens %d turns, total %+v", name, len(raw), sum, turns, a.Total)
	}
	if a.Total.Amount != nil && (money.PicoUSD == nil || *money.PicoUSD != *a.Total.Amount.PicoUSD) {
		t.Fatal("price units changed in MCP cut", money, a.Total.Amount)
	}
	return len(a.Groups)
}

// The cut measures the completed result that this connection's era sends
// (Call.Complete, the function the answer path uses): at the boundary where
// the bare result just fits, a legacy stdio answer keeps every group, and a
// modern stdio answer, which adds resultType and the server's info, is cut to
// fit.
func TestUsageResultFitsEachEra(t *testing.T) {
	t.Parallel()
	s := Server{Info: acp.Implementation{Name: "cuejack", Version: "v0.0.0-test"}, Tools: OriginatorTools(usageService{answer: boundaryUsage(t)}, Explicit("me"))}
	w, r, _ := serveWith(t, s)
	call := map[string]any{"name": "usage", "arguments": map[string]any{"by": "repository"}}
	writeRequest(t, w, 1, "tools/call", call)
	legacy := rawResult(t, r)
	if n := checkUsageResult(t, "legacy stdio", legacy); n != service.UsageGroupsDefault {
		t.Fatalf("legacy stdio cut a result that fits: %d groups", n)
	}
	modern := map[string]any{"name": "usage", "arguments": map[string]any{"by": "repository"}, "_meta": modernMeta("x")}
	writeRequest(t, w, 2, "tools/call", modern)
	got := rawResult(t, r)
	if n := checkUsageResult(t, "modern stdio", got); n == service.UsageGroupsDefault || !bytes.Contains(got, []byte(`"resultType":"complete"`)) {
		t.Fatalf("modern stdio was not cut: %d groups", n)
	}
}

// rawResult reads the next answer's result as the bytes it was sent in.
func rawResult(t *testing.T, r *bufio.Reader) []byte {
	t.Helper()
	line, err := r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil || m["result"] == nil {
		t.Fatalf("%s: %v", line, err)
	}
	return m["result"]
}

// usageFixture answers usage with a fixed answer and the rest as the
// daemon does.
type usageFixture struct {
	Service
	answer service.UsageAnswer
}

func (u usageFixture) Usage(context.Context, service.UsageQuery) (service.UsageAnswer, error) {
	return u.answer, nil
}

// The remote HTTP endpoint (modern, json.Marshal) sends a result within the
// bound at the same boundary.
func TestUsageResultFitsTheRemoteEndpoint(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	a := boundaryUsage(t)
	startRelayDaemon(t, dir, daemonOptions{remote: true, wrap: func(s Service) Service { return usageFixture{Service: s, answer: a} }})
	_, token := newGrant(t, dir, "x")
	c := newRemote(t, remoteURL(t, dir), token, "x")
	h := c.join("k")
	status, m := c.request("tools/call", map[string]any{"name": "usage", "arguments": map[string]any{"handle": h, "by": "repository"}}, nil)
	if status != http.StatusOK || m["result"] == nil {
		t.Fatalf("status %d %s", status, frame(m))
	}
	if n := checkUsageResult(t, "remote HTTP", m["result"]); n == service.UsageGroupsDefault {
		t.Fatalf("remote HTTP was not cut: %d groups", n)
	}
}

func TestUsageResultFitsWithEveryMember(t *testing.T) {
	t.Parallel()
	a := service.UsageAnswer{By: service.UsageByDay, NotCounted: []service.NotCounted{}}
	names := map[string]int{}
	for i := range harness.MaxDeclaredNames {
		names[fmt.Sprintf("name_%02d_%s", i, strings.Repeat("x", 23))] = 1 << 40
	}
	n, big := 1<<40, int64(1)<<60
	for h := range 4 {
		for name := range names {
			a.NotCounted = append(a.NotCounted, service.NotCounted{Source: name, Harness: fmt.Sprint("harness-", h), Records: &n})
		}
	}
	a.Declared = service.UsageDeclared{Records: n, NotRecorded: n, AsObserved: n, Includes: names, ModelUnknown: names}
	m := service.UsageMachine{ID: "mch_1", State: "answered", AsOf: "T", CapturedSince: "T", ItemsSince: "T", Coverage: service.UsageCoveragePartial}
	for i := range 21 {
		m.Loss = append(m.Loss, service.UsageLoss{Evidence: service.UsageLossRefused, Reason: fmt.Sprintf("%02d", i) + strings.Repeat("r", 62), Count: n, Series: n, Since: "T"})
	}
	a.Machines = []service.UsageMachine{m}
	full := service.UsageSum{Records: n, FallbackModelRecords: n, UnknownRecords: names, PartialRecords: names, Caveats: names}
	for _, k := range []*service.KindSum{&full.Input, &full.Output, &full.CacheRead, &full.CacheWrite, &full.Reasoning} {
		*k = service.KindSum{Tokens: &big, Partial: true, Incomplete: n, NotGiven: n}
	}
	full.Amount = &price.Amount{Partial: true, UnpricedRecords: n, Unpriced: map[string]int{"no_price": n, "model_unknown": n, "no_kind_price": n, "tokens_unknown": n, "pricing_unavailable": n}}
	full.Amount.Add(1<<60, 1)
	info := price.Embedded().Info()
	a.Machines[0].Prices = &info
	a.Total = full
	for day := range service.UsageGroupsMax {
		a.Groups = append(a.Groups, service.UsageGroup{Key: time.Date(2026, 1, 1+day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), UsageSum: full})
	}
	r := machineCall(t, usageService{answer: a}, "usage", `{"by":"day"}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	wire, _ := json.Marshal(r.wire())
	got := r.Structured.(service.UsageAnswer)
	t.Logf("result %d bytes, %d of %d days shown", len(wire), len(got.Groups), service.UsageGroupsMax)
	if len(wire) > service.UsageAnswerMax || got.GroupsCut == nil || got.GroupsCut.Reason != "size" || got.GroupsCut.Kept != "newest" ||
		got.GroupsCut.Of != service.UsageGroupsMax || got.GroupsCut.Shown != len(got.Groups) || len(got.Groups) == 0 {
		t.Fatalf("result %d bytes, cut %+v", len(wire), got.GroupsCut)
	}
	last := time.Date(2026, 1, service.UsageGroupsMax, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	if got.Groups[len(got.Groups)-1].Key != last || got.Groups[0].Key >= last || got.Rest == nil || got.Rest.Records != (service.UsageGroupsMax-len(got.Groups))*n {
		t.Fatalf("the newest days are not kept: %s .. %s, rest %+v", got.Groups[0].Key, got.Groups[len(got.Groups)-1].Key, got.Rest.Records)
	}
	if len(got.NotCounted) != len(a.NotCounted) || len(got.Machines[0].Loss) != 21 || len(got.Declared.Includes) != harness.MaxDeclaredNames ||
		*got.Total.Input.Tokens != big || len(got.Total.UnknownRecords) != harness.MaxDeclaredNames {
		t.Fatalf("a member other than groups was cut: %d names, %d loss", len(got.NotCounted), len(got.Machines[0].Loss))
	}
}
