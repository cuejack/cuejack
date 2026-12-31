package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/safehttp"
	"github.com/cuejack/cuejack/internal/task"
)

func priceCount(n int64) task.TokenCount {
	return task.TokenCount{State: harness.TokensReported, Tokens: &n}
}
func priceRow(id string, in, out, read, write, reason int64) task.ModelUsage {
	return task.ModelUsage{Model: id, Use: harness.UseTurn, Input: priceCount(in), Output: priceCount(out), CacheRead: priceCount(read), CacheWrite: priceCount(write), Reasoning: priceCount(reason)}
}
func priceRecord(rows ...task.ModelUsage) task.UsageRecord {
	return task.UsageRecord{At: "2026-11-14T00:00:00Z", State: task.UsageReported, Models: rows}
}
func pico(a *price.Amount) int64 {
	if a == nil || a.PicoUSD == nil {
		return -1
	}
	return int64(*a.PicoUSD)
}
func pricedTable(t *testing.T, from, rate string) *price.Manager {
	t.Helper()
	dir := t.TempDir()
	body := `{"state":"checked","models":{"gpt-6.1-sol":[{"from":"` + from + `","input":"` + rate + `","output":"10","cacheRead":"0.1","cacheWrite":"2.5","provider":"openai","source":"https://models.dev/api.json","read":"2026-11-14","basis":"observed"}]}}`
	if err := os.WriteFile(filepath.Join(dir, "prices-fetched.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	p := price.New(dir, true, price.Options{})
	if !p.Snapshot().Available() {
		t.Fatal("invalid fixture")
	}
	return p
}
func pricedTurn(t *testing.T, s *task.Store, tk Task, at string, rows ...harness.ModelUsage) {
	t.Helper()
	ctx := context.Background()
	c, err := s.Context(ctx, tk.ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_"+tk.ID); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := s.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1, Seq: 1, At: at}, {Kind: task.ObsTurnEnd, Turn: 1, Seq: 2, At: at, StopReason: "end_turn", Usage: reported(rows...)}}); err != nil {
		t.Fatal(err)
	}
}
func harnessPriceRow(id string, in, out, read, write, reason int64) harness.ModelUsage {
	r := row(id, in, out)
	r.CacheRead = tokenCount(harness.TokensReported, read)
	r.CacheWrite = tokenCount(harness.TokensReported, write)
	r.Reasoning = tokenCount(harness.TokensReported, reason)
	return r
}

// The real ledger callback prices each dated record, before grouping. A
// same-day boundary cannot be applied to an aggregate.
func TestUsagePriceDatedFold(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	svc.SetPrices(pricedTable(t, "2026-11-14T00:00:00Z", "3"))
	dates := []string{"2026-09-28T23:59:59.999999999Z", "2026-11-13T05:13:14.999999999Z", "2026-11-13T05:13:15Z", "2026-11-13T05:13:15.000000001Z", "2026-11-13T23:59:59.999999999Z", "2026-11-14T00:00:00Z", "2026-11-14T00:00:00.000000001Z"}
	for i, at := range dates {
		pricedTurn(t, s, delegate(t, svc, "me", string(rune('a'+i))), at, harnessPriceRow("gpt-6.1-sol", 1000000, 0, 0, 0, 0))
	}
	a, err := svc.Usage(context.Background(), Owner, UsageQuery{Prices: true, By: UsageByDay})
	if err != nil || *a.Total.Input.Tokens != 7000000 || pico(a.Total.Amount) != 14000000000000 || a.Total.Amount.UnpricedRecords != 1 || a.Total.Amount.Unpriced["no_price"] != 1 {
		t.Fatalf("dated fold %+v %v", a, err)
	}
	if len(a.Groups) != 3 || pico(a.Groups[0].Amount) != -1 || pico(a.Groups[1].Amount) != 8000000000000 || pico(a.Groups[2].Amount) != 6000000000000 {
		t.Fatal(a.Groups)
	}
	token, err := svc.Usage(context.Background(), Owner, UsageQuery{})
	raw, _ := json.Marshal(token)
	if err != nil || strings.Contains(string(raw), `"amount"`) || strings.Contains(string(raw), `"prices"`) {
		t.Fatal("old projection changed", string(raw), err)
	}
	held, err := svc.Usage(context.Background(), Agent, UsageQuery{Prices: true, Originator: "other"})
	if err != nil || held.Total.Records != 0 || pico(held.Total.Amount) != -1 {
		t.Fatal("price changed holder scope", held, err)
	}
	// Corrupt saved history preserves every token but withholds reference money.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "prices-fetched.json"), []byte(`broken`), 0600)
	svc.SetPrices(price.New(dir, true, price.Options{}))
	unavailable, err := svc.Usage(context.Background(), Owner, UsageQuery{Prices: true})
	if err != nil || *unavailable.Total.Input.Tokens != 7000000 || pico(unavailable.Total.Amount) != -1 || unavailable.Total.Amount.Unpriced["pricing_unavailable"] != 7 {
		t.Fatal(unavailable, err)
	}
}

func TestUsagePriceKindsAndGrain(t *testing.T) {
	t.Parallel()
	p := price.Embedded()
	r := priceRecord(priceRow("claude-opus-5-5", 1000000, 1000000, 1000000, 1000000, 999999))
	u := UsageSum{}
	u.addPrice(r, nil, p)
	if pico(u.Amount) != 32200000000000 || *u.Amount.USD != "32.20" || u.Amount.Partial {
		t.Fatal(u.Amount)
	}
	// Missing reasoning alone has no effect on billable completeness.
	r.Models[0].Reasoning = task.TokenCount{State: harness.TokensNotGiven}
	u = UsageSum{}
	u.addPrice(r, nil, p)
	if u.Amount.Partial {
		t.Fatal(u.Amount)
	}
	r = priceRecord(priceRow("gpt-5.5", 1, 0, 0, 1, 0), priceRow("unreviewed", 1, 0, 0, 0, 0), priceRow("", 1, 0, 0, 0, 0))
	u = UsageSum{}
	u.add(r, nil)
	u.addPrice(r, nil, p)
	if pico(u.Amount) != 5000000 || u.Amount.UnpricedRecords != 1 || u.Amount.Unpriced["no_kind_price"] != 1 || u.Amount.Unpriced["no_price"] != 1 || u.Amount.Unpriced["model_unknown"] != 1 {
		t.Fatal(u.Amount)
	}
	memberships, unpriced := 0, 0
	for key, rows := range usageKeys(UsageByModel, r, utcZone) {
		g := UsageSum{}
		g.add(r, rows)
		g.addPrice(r, rows, p)
		memberships += g.Records
		unpriced += g.Amount.UnpricedRecords
		if key == "gpt-5.5" && pico(g.Amount) != 5000000 || key != "gpt-5.5" && pico(g.Amount) != -1 {
			t.Fatal(key, g.Amount)
		}
	}
	if u.Records != 1 || memberships != 3 || u.Amount.UnpricedRecords != 1 || unpriced != 3 {
		t.Fatal("record grain differs from group memberships", u.Records, memberships, u.Amount, unpriced)
	}
	// A zero count needs no missing cache rate; it is a valid known zero.
	r = priceRecord(priceRow("gpt-5.5", 0, 0, 0, 0, 0))
	u = UsageSum{}
	u.addPrice(r, nil, p)
	if pico(u.Amount) != 0 || u.Amount.Partial {
		t.Fatal(u.Amount)
	}
	r.Caveat = harness.CaveatZeroOrMissing
	u = UsageSum{}
	u.addPrice(r, nil, p)
	if !u.Amount.Partial || u.Amount.UnpricedRecords != 1 {
		t.Fatal(u.Amount)
	}
	r.Caveat = ""
	r.Partial = harness.PartialSubagents
	u = UsageSum{}
	u.addPrice(r, nil, p)
	if !u.Amount.Partial || u.Amount.Unpriced["tokens_unknown"] != 1 {
		t.Fatal(u.Amount)
	}
	r = priceRecord(priceRow("gpt-6.1-sol", 1, 0, 0, 0, 0))
	r.Models[0].CacheRead = task.TokenCount{State: harness.TokensNotGiven}
	u = UsageSum{}
	u.addPrice(r, nil, p)
	if pico(u.Amount) != 2000000 || !u.Amount.Partial {
		t.Fatal(u.Amount)
	}
	r.State = task.UsageRecovered
	u = UsageSum{}
	u.addPrice(r, nil, p)
	if pico(u.Amount) != -1 || u.Amount.UnpricedRecords != 1 {
		t.Fatal(u.Amount)
	}
}

func TestUsagePriceExactMerge(t *testing.T) {
	t.Parallel()
	p := price.Embedded()
	makeSum := func(in int64) UsageSum {
		r := priceRecord(priceRow("gpt-6.1-sol", in, 0, 0, 0, 0))
		u := UsageSum{}
		u.add(r, nil)
		u.addPrice(r, nil, p)
		return u
	}
	a, b := makeSum(1250), makeSum(1250)
	if *a.Amount.USD != "0.00" || *b.Amount.USD != "0.00" {
		t.Fatal(a, b)
	}
	merged := mergedOf(UsageByModel, 1, peerUsage{machine: UsageMachine{ID: "a", State: UsageAnswered}, answer: &UsageAnswer{Total: a, Groups: []UsageGroup{{Key: "a", UsageSum: a}}}}, peerUsage{machine: UsageMachine{ID: "b", State: UsageAnswered}, answer: &UsageAnswer{Total: b, Groups: []UsageGroup{{Key: "b", UsageSum: b}}}})
	if pico(merged.Total.Amount) != 5000000000 || *merged.Total.Amount.USD != "0.01" || pico(merged.Rest.Amount) != 2500000000 {
		t.Fatal(merged)
	}
	over := makeSum(math.MaxInt64)
	if !over.Amount.Overflow || over.Amount.PicoUSD != nil || over.Input.Overflow {
		t.Fatal(over)
	}
	left := makeSum(math.MaxInt64 / 2000000)
	left.merge(left)
	left.merge(a)
	if !left.Amount.Overflow || left.Amount.PicoUSD != nil || !left.Amount.Partial {
		t.Fatal(left.Amount)
	}
	rest := UsageAnswer{By: UsageByModel, Groups: []UsageGroup{{Key: "a", UsageSum: over}, {Key: "b", UsageSum: a}}}
	rest.groupings()[0].cutTo(0, "limit")
	if !rest.Rest.Amount.Overflow || rest.Rest.Amount.PicoUSD != nil {
		t.Fatal(rest.Rest)
	}
	// Different tables on the two machines. The peer's exact amount survives wire
	// validation and merge; the holder has no record with which to reprice it.
	svc, s := openTokenUsage(t)
	svc.SetPrices(pricedTable(t, "2026-11-14T00:00:00Z", "3"))
	pricedTurn(t, s, delegate(t, svc, "me", "peer"), "2026-11-14T00:00:01Z", harnessPriceRow("gpt-6.1-sol", 1000000, 0, 0, 0, 0))
	wire, err := svc.LinkUsage(context.Background(), viewGrant, "2", UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := readPeerUsage(wire, machineID(t, s), federation.UsageQuery{Prices: true})
	if err != nil {
		t.Fatal(err)
	}
	out := mergedOf("", 0, peerUsage{machine: peer.Machines[0], answer: &peer})
	if pico(out.Total.Amount) != 3000000000000 {
		t.Fatal("peer repriced", out.Total.Amount)
	}
}

func TestUsagePriceWireValidation(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	pricedTurn(t, s, delegate(t, svc, "me", "wire"), "2026-11-14T00:00:00Z", harnessPriceRow("gpt-6.1-sol", 1, 0, 0, 0, 0))
	raw, err := svc.LinkUsage(context.Background(), viewGrant, "2", UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"negative exact":    []byte(strings.Replace(string(raw), `"2000000"`, `"-1"`, 1)),
		"rounded mismatch":  []byte(strings.Replace(string(raw), `"usd":"0.00"`, `"usd":"9.00"`, 1)),
		"negative evidence": []byte(strings.Replace(string(raw), `"unpricedRecords":0`, `"unpricedRecords":-1`, 1)),
		"missing amount":    []byte(strings.Replace(string(raw), `"amount":`, `"notAmount":`, 1)),
		"unknown state":     []byte(strings.Replace(string(raw), `"state":"embedded"`, `"state":"new"`, 1)),
		"negative tokens":   []byte(strings.Replace(string(raw), `"tokens":1`, `"tokens":-1`, 1)),
	} {
		if _, err := readPeerUsage(body, machineID(t, s), federation.UsageQuery{Prices: true}); err == nil {
			t.Fatal(name)
		}
	}
	if _, err := readPeerUsage(raw, machineID(t, s), federation.UsageQuery{}); err == nil {
		t.Fatal("priced answer admitted as tokens")
	}
	token, err := svc.LinkUsage(context.Background(), viewGrant, "1", UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readPeerUsage(token, machineID(t, s), federation.UsageQuery{Prices: true}); err == nil {
		t.Fatal("token answer admitted as priced")
	}
}

// Measure the complete price projection on each wire, including 16 peers
// which cut their own groups. Prices added after fitting fail this fixture.
func TestUsagePriceBounds(t *testing.T) {
	t.Parallel()
	svc, _ := openTokenUsage(t)
	base := selfPart(t, svc, UsageByModel)
	info := price.Embedded().Info()
	base.machine.Prices = &info
	build := func(width int, priced bool) []peerUsage {
		parts := []peerUsage{}
		for peer := 0; peer < 17; peer++ {
			a := *base.answer
			a.Machines = []UsageMachine{base.machine}
			a.Machines[0].ID = fmt.Sprintf("mch_%032x", peer+1)
			a.Groups = nil
			a.Machines[0].Loss = nil
			for j := 0; j < 16; j++ {
				a.Machines[0].Loss = append(a.Machines[0].Loss, UsageLoss{Evidence: UsageLossRefused, Scope: UsageScopeCounted, Reason: fmt.Sprintf("%02d", j) + strings.Repeat("x", 62), Count: 1})
			}
			a.Total = UsageSum{}
			for i := 0; i < 200; i++ {
				sum := UsageSum{Records: 1, Input: KindSum{Tokens: new(int64(1000000))}}
				if priced {
					sum.Amount = &price.Amount{}
					sum.Amount.Add(1000000, 2000000)
				}
				key := fmt.Sprintf("%02d-%03d-", peer, i) + strings.Repeat("<", width)
				a.Groups = append(a.Groups, UsageGroup{Key: key, UsageSum: sum})
				a.Total.merge(sum)
			}
			if !priced {
				a.Machines[0].Prices = nil
			}
			if peer > 0 {
				// Force a real remote cut and strict decode through the link encoder.
				a.Rest = &UsageSum{}
				a.Rest.merge(a.Groups[len(a.Groups)-1].UsageSum)
				a.Groups = a.Groups[:len(a.Groups)-1]
				a.GroupsCut = &UsageCut{Shown: len(a.Groups), Of: 200, Reason: "limit", Kept: "largest"}
			}
			parts = append(parts, peerUsage{machine: a.Machines[0], answer: &a})
		}
		return parts
	}
	// Find a token projection near the bound with exactly 200 groups. Price
	// metadata and amounts must participate in the decision that cuts it.
	width := 1
	for ; width < 200; width++ {
		out := mergedOf(UsageByModel, 200, build(width, false)...)
		if len(out.Groups) < 200 {
			width--
			break
		}
	}
	parts := build(width, true)
	// First use the actual federation encoder/strict decoder for each part.
	maxPeerBytes := 0
	for i := 1; i < len(parts); i++ {
		a := parts[i].answer
		body, err := fitLinkUsage(a, 200)
		maxPeerBytes = max(maxPeerBytes, len(body))
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := readPeerUsage(body, a.Machines[0].ID, federation.UsageQuery{Prices: true, By: UsageByModel, Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		parts[i] = peerUsage{machine: decoded.Machines[0], answer: &decoded}
	}
	sameGroups := UsageAnswer{By: UsageByModel}
	mergeUsage(&sameGroups, parts)
	boundGroups(&sameGroups, 200, math.MaxInt, usageSize)
	tokenControl := mergedOf(UsageByModel, 200, build(width, false)...)
	t.Logf("same 200 groups: token %d bytes, priced %d bytes, delta %d; largest link price document %d bytes", usageSize(tokenControl), usageSize(sameGroups), usageSize(sameGroups)-usageSize(tokenControl), maxPeerBytes)
	out := mergedOf(UsageByModel, 200, parts...)
	raw, _ := json.Marshal(out)
	t.Logf("local price projection %d bytes; groups %d; key width %d", usageSize(out), len(out.Groups), width)
	if usageSize(out) > UsageAnswerMax || len(raw) > UsageAnswerMax || out.Rest == nil || out.Total.Amount.Partial || out.Rest.Amount.Partial {
		t.Fatal("late fields or contaminated rest", len(raw), out.Total.Amount, out.Rest)
	}
	sum := price.Amount{}
	for _, g := range out.Groups {
		sum.Merge(*g.Amount)
		if !g.Lacking {
			t.Fatal("missing lacking mark")
		}
	}
	sum.Merge(*out.Rest.Amount)
	if pico(&sum) != pico(out.Total.Amount) {
		t.Fatal("cut changed exact amount")
	}
	// Serialize a group and inspect the mark as a caller sees it.
	var decoded UsageAnswer
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, g := range decoded.Groups {
		if !g.Amount.Partial {
			t.Fatal("lacking money shown as whole")
		}
	}
	// Old shape remains token-only, even when the caller sets an opt-in field
	// alongside a request explicitly for the old federation shape.
	token, err := svc.LinkUsage(context.Background(), viewGrant, "1", UsageQuery{Prices: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(token), `"amount"`) || strings.Contains(string(token), `"prices"`) {
		t.Fatal("old-to-new was not exact token shape")
	}
}

// An encoded nonempty priced peer cannot claim whole money while supplying
// neither a number nor missing evidence. Otherwise a local known subtotal
// could look complete after silently dropping its money.
func TestUsagePriceMissingAmountRefused(t *testing.T) {
	t.Parallel()
	svc, st := openTokenUsage(t)
	pricedTurn(t, st, delegate(t, svc, "me", "missing-amount"), "2026-11-14T00:00:00Z", harnessPriceRow("gpt-6.1-sol", 1250, 0, 0, 0, 0))
	body, err := svc.LinkUsage(context.Background(), viewGrant, "2", UsageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := readPeerUsage(body, machineID(t, st), federation.UsageQuery{Prices: true})
	if err != nil {
		t.Fatal(err)
	}
	peer.Total.Amount = &price.Amount{}
	// This uses the real envelope encoder. All required fields remain present.
	bad := linkUsageBody(peer)
	answer, err := readPeerUsage(bad, machineID(t, st), federation.UsageQuery{Prices: true})
	if err == nil {
		t.Fatal("nonempty whole peer without an amount was admitted", answer.Total.Amount)
	}
	local := UsageSum{Records: 1, Amount: &price.Amount{}}
	local.Amount.Add(1250, 2000000)
	state, reason := usagePeerState(err)
	out := mergedOf("", 0, peerUsage{machine: UsageMachine{ID: "local", State: UsageAnswered, Coverage: UsageCoverageComplete}, answer: &UsageAnswer{Total: local}}, peerUsage{machine: UsageMachine{ID: machineID(t, st), State: state, Reason: reason}})
	if out.Coverage != UsageCoveragePartial || out.Machines[1].State != UsageUnreadable || out.Total.Records != 1 || pico(out.Total.Amount) != 2500000000 {
		t.Fatal(out)
	}
	// An explicitly unpriced nonempty peer is still usable and makes merged
	// money partial. Empty selections still carry null without missing evidence.
	peer.Total.Amount = &price.Amount{}
	peer.Total.Amount.Missing("tokens_unknown")
	if _, err := readPeerUsage(linkUsageBody(peer), machineID(t, st), federation.UsageQuery{Prices: true}); err != nil {
		t.Fatal("legitimate unpriced peer refused", err)
	}
	peer.Total = UsageSum{Amount: &price.Amount{}}
	peer.NotCounted = []NotCounted{}
	peer.Declared = UsageDeclared{}
	if _, err := readPeerUsage(linkUsageBody(peer), machineID(t, st), federation.UsageQuery{Prices: true}); err != nil {
		t.Fatal("empty selection refused", err)
	}
}

// An antigravity turn under an admitted google model. agy's inputTokens
// excludes the cache read (totalTokens is their sum in the recorded fixture),
// so each kind is priced once; thoughtTokens is inside output and adds
// nothing; a cache write of 0 needs no rate, a positive one has none and is
// unpriced, never $0.
func TestAntigravityTurnPrice(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "harness", "antigravity", "testdata", "usage", "normal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var turn struct {
		Usage struct{ InputTokens, OutputTokens, CachedReadTokens, CachedWriteTokens, ThoughtTokens, TotalTokens int64 }
	}
	if err := json.Unmarshal(raw, &turn); err != nil {
		t.Fatal(err)
	}
	u := turn.Usage
	if u.InputTokens+u.OutputTokens+u.CachedReadTokens != u.TotalTokens || u.CachedWriteTokens != 0 {
		t.Fatal("the recorded turn no longer shows input without the cache read", u)
	}
	dir := t.TempDir()
	body := `{"state":"checked","models":{"gemini-4-neon":[{"from":"2026-11-14T00:00:00Z","input":"3","output":"15","cacheRead":"0.15","provider":"google","source":"https://models.dev/api.json","read":"2026-11-19","basis":"admitted","rawCost":{"input":"3","output":"15","cache_read":"0.15"}}]}}`
	if err := os.WriteFile(filepath.Join(dir, "prices-fetched.json"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	p := price.New(dir, true, price.Options{}).Snapshot()
	for _, tc := range []struct {
		name                     string
		in, out, rd, wr, thought int64
		pico                     int64
		partial                  bool
	}{
		// The fixture: 3204*3 + 1*15 + 6821*0.15 micro-USD.
		{"B", u.InputTokens, u.OutputTokens, u.CachedReadTokens, u.CachedWriteTokens, u.ThoughtTokens, 10650150000, false},
		// A turn's 740 thought tokens are inside the 747 output tokens.
		{"D", 10418, 747, 0, 0, 740, 42459000000, false},
		// A positive cache write has no google rate: known money stays, marked.
		{"write", 1000, 0, 0, 5, 0, 3000000000, true},
	} {
		s := UsageSum{}
		s.addPrice(priceRecord(priceRow("gemini-4-neon", tc.in, tc.out, tc.rd, tc.wr, tc.thought)), nil, p)
		if pico(s.Amount) != tc.pico || s.Amount.Partial != tc.partial || tc.partial && s.Amount.Unpriced["no_kind_price"] != 1 {
			t.Fatal(tc.name, pico(s.Amount), s.Amount)
		}
	}
}

// A session's newly recorded item with a model that has no price asks the
// running price loop for a check by itself: nobody has to read the usage
// first. What the call did not store asks for nothing.
func TestRecordedModelAsksForItsPrice(t *testing.T) {
	t.Parallel()
	item := func(key, model string, input any) json.RawMessage {
		return joinedItem(key, "2025-03-12T10:09:00Z", model, "turn", "", input, 1)
	}
	for _, tc := range []struct {
		name  string
		items []json.RawMessage
		asks  bool
	}{
		{"new", []json.RawMessage{item("b", "never-recorded", 100)}, true},
		{"repeated key, other model", []json.RawMessage{item("a", "never-recorded", 100)}, false},
		{"repeated key and a priced new item", []json.RawMessage{item("a", "never-recorded", 100), item("b", "gpt-6.1-sol", 100)}, false},
		{"repeated key and an unpriced new item", []json.RawMessage{item("a", "gpt-6.1-sol", 100), item("b", "never-recorded", 100)}, true},
		{"one new key twice", []json.RawMessage{item("b", "gpt-6.1-sol", 100), item("b", "never-recorded", 100)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, _, _ := openBoth(t)
			reportItems(t, svc, "fake:s1", item("a", "gpt-6.1-sol", 100))
			dir := t.TempDir()
			version, _, _ := strings.Cut(price.Embedded().Info().Table, ":")
			saved := fmt.Sprintf(`{"state":"checked","models":{},"checkedAt":%q,"table":%q}`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano), version)
			if err := os.WriteFile(filepath.Join(dir, "prices-fetched.json"), []byte(saved), 0600); err != nil {
				t.Fatal(err)
			}
			fetched := make(chan struct{}, 8)
			p := price.New(dir, true, price.Options{Fetch: func(context.Context) (safehttp.Response, error) {
				fetched <- struct{}{}
				return safehttp.Response{Status: 503}, nil
			}})
			svc.SetPrices(p)
			// The report is applied before the loop starts, so an ask is
			// already waiting when it does.
			reportItems(t, svc, "fake:s1", tc.items...)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { p.Run(ctx); close(done) }()
			defer func() { cancel(); <-done }()
			if tc.asks {
				select {
				case <-fetched:
				case <-time.After(10 * time.Second):
					t.Fatal("no early check for a recorded model without a price")
				}
				return
			}
			select {
			case <-fetched:
				t.Fatal("a check for a model that was not recorded")
			case <-time.After(300 * time.Millisecond):
			}
		})
	}
}
