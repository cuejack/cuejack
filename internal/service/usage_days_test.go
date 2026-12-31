package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/task"
)

// dayKeys lists a day series' keys in their order.
func dayKeys(d *UsageDays) string {
	var out []string
	for _, g := range d.Groups {
		out = append(out, fmt.Sprintf("%s=%d", g.Key, g.Records))
	}
	return strings.Join(out, " ")
}

func TestUsageDaySeries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openTokenUsage(t)
	zoneTurns(t, svc, s, "k", "2026-11-10T08:00:00Z", "2026-11-12T23:59:59Z", "2026-11-13T00:00:00Z", "2026-11-13T09:00:00Z", "2026-11-14T00:00:00Z")
	q := UsageQuery{Prices: true, Since: "2026-11-13", Until: "2026-11-14", By: UsageByModel, Zone: "UTC", Days: &UsageSpan{Since: "2026-11-07", Until: "2026-11-15"}}
	a, err := svc.Usage(ctx, Owner, q)
	if err != nil {
		t.Fatal(err)
	}
	d := a.Days
	if d == nil || d.Since != "2026-11-07T00:00:00.000000000Z" || d.Until != "2026-11-15T00:00:00.000000000Z" || a.Zone != "UTC" ||
		dayKeys(d) != "2026-11-10=1 2026-11-12=1 2026-11-13=2 2026-11-14=1" || d.Rest != nil || d.GroupsCut != nil {
		t.Fatalf("days: %+v", d)
	}
	// The selection: its total, its group, its ranges and declarations.
	if a.Total.Records != 2 || *a.Total.Input.Tokens != 2000000 || len(a.Groups) != 1 || a.Groups[0].Records != 2 || a.Since != "2026-11-13T00:00:00.000000000Z" ||
		a.Declared.Records != 2 || a.Machines[0].Ranges[0].Since != a.Since || a.Machines[0].Ranges[0].Until != a.Until {
		t.Fatalf("the selection: %+v", a)
	}
	// Today's day is the total, tokens and amount: one fold.
	today := d.Groups[2]
	if *today.Input.Tokens != *a.Total.Input.Tokens || today.Amount == nil || a.Total.Amount == nil || pico(today.Amount) != pico(a.Total.Amount) {
		t.Fatalf("today's day %+v, total %+v", today.UsageSum, a.Total)
	}
	// Each day is what a read of that day alone gives.
	for _, g := range d.Groups {
		day, _ := time.Parse(time.DateOnly, g.Key)
		one, err := svc.Usage(ctx, Owner, UsageQuery{Since: g.Key, Until: day.AddDate(0, 0, 1).Format(time.DateOnly), Zone: "UTC"})
		if err != nil || one.Total.Records != g.Records || *one.Total.Input.Tokens != *g.Input.Tokens {
			t.Fatalf("day %s: %+v, alone %+v %v", g.Key, g.UsageSum, one.Total, err)
		}
	}
	// The series is cut in the read's zone: in Shanghai the turn of
	// 12 Nov 23:59:59 UTC is of 13 Nov, and of the selection.
	q.Zone = "Asia/Shanghai"
	if a, err = svc.Usage(ctx, Owner, q); err != nil || dayKeys(a.Days) != "2026-11-10=1 2026-11-13=3 2026-11-14=1" || a.Total.Records != 3 {
		t.Fatalf("Shanghai: %s total %d %v", dayKeys(a.Days), a.Total.Records, err)
	}
	// Open sides hold every range.
	if a, err = svc.Usage(ctx, Owner, UsageQuery{Since: "2026-11-13", Zone: "UTC", Days: &UsageSpan{}}); err != nil || len(a.Days.Groups) != 4 || a.Total.Records != 3 || a.By != "" || a.Groups != nil {
		t.Fatalf("open days: %+v %v", a.Days, err)
	}
	for name, bad := range map[string]UsageQuery{
		"by day":         {By: UsageByDay, Days: &UsageSpan{}},
		"starts later":   {Since: "2026-11-13", Days: &UsageSpan{Since: "2026-11-14"}},
		"ends earlier":   {Since: "2026-11-10", Until: "2026-11-14", Days: &UsageSpan{Since: "2026-11-07", Until: "2026-11-13"}},
		"open selection": {Days: &UsageSpan{Since: "2026-11-07"}},
		"no date":        {Since: "2026-11-13", Days: &UsageSpan{Since: "last week"}},
	} {
		if _, err := svc.Usage(ctx, Owner, bad); !isCode(err, InvalidArgument) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestUsageDaySeriesBounds(t *testing.T) {
	t.Parallel()
	n := int64(1)
	sum := UsageSum{Records: 1, Input: KindSum{Tokens: &n}}
	make := func(groups, days, pad int) UsageAnswer {
		a := UsageAnswer{By: UsageByModel, Days: &UsageDays{}, NotCounted: []NotCounted{}}
		for i := range groups {
			big := int64(i + 1)
			a.Groups = append(a.Groups, UsageGroup{Key: fmt.Sprintf("model-%04d-%s", i, strings.Repeat("k", pad)), UsageSum: UsageSum{Records: 1, Input: KindSum{Tokens: &big}}})
		}
		first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for i := range days {
			a.Days.Groups = append(a.Days.Groups, UsageGroup{Key: first.AddDate(0, 0, i).Format(time.DateOnly), UsageSum: sum})
		}
		return a
	}
	records := func(groups []UsageGroup, rest *UsageSum) int {
		total := 0
		for _, g := range groups {
			total += g.Records
		}
		if rest != nil {
			total += rest.Records
		}
		return total
	}
	// 300 days: the newest 200 stay, in date order.
	a := make(3, 300, 0)
	boundGroups(&a, 0, UsageAnswerMax, usageSize)
	if c := a.Days.GroupsCut; c == nil || c.Shown != 200 || c.Of != 300 || c.Reason != "limit" || c.Kept != "newest" || len(a.Days.Groups) != 200 ||
		c.From != "" || a.Days.Groups[0].Key != "2026-04-11" || a.Days.Groups[199].Key != "2026-10-27" || a.Days.Rest.Records != 100 || a.GroupsCut != nil || len(a.Groups) != 3 {
		t.Fatalf("300 days: %+v first %s", a.Days.GroupsCut, a.Days.Groups[0].Key)
	}
	// Over the size bound because of the groups: only they are cut, the
	// largest stay, and the days are whole.
	a = make(50, 200, 6000)
	boundGroups(&a, 0, UsageAnswerMax, usageSize)
	if usageSize(a) > UsageAnswerMax || a.GroupsCut == nil || a.GroupsCut.Reason != "size" || a.GroupsCut.Kept != "largest" || a.GroupsCut.Shown != 25 || *a.Groups[0].Input.Tokens != 50 ||
		a.Days.GroupsCut != nil || len(a.Days.Groups) != 200 {
		t.Fatalf("%d bytes, groups %+v, days %+v", usageSize(a), a.GroupsCut, a.Days.GroupsCut)
	}
	// Over a bound because of the days: only they are cut, the newest
	// stay, in date order.
	a = make(3, 200, 0)
	boundGroups(&a, 0, 16<<10, usageSize)
	if c := a.Days.GroupsCut; usageSize(a) > 16<<10 || c == nil || c.Reason != "size" || c.Kept != "newest" || a.GroupsCut != nil || len(a.Groups) != 3 ||
		a.Days.Groups[len(a.Days.Groups)-1].Key != "2026-07-19" || a.Days.Groups[0].Key >= a.Days.Groups[1].Key {
		t.Fatalf("%d bytes, groups %+v, days %+v", usageSize(a), a.GroupsCut, a.Days.GroupsCut)
	}
	if records(a.Groups, a.Rest) != 3 || records(a.Days.Groups, a.Days.Rest) != 200 {
		t.Fatalf("groups plus rest %d, days plus rest %d", records(a.Groups, a.Rest), records(a.Days.Groups, a.Days.Rest))
	}
	// The federation document has the same cut with its own encoder.
	a = make(200, 200, 2000)
	a.Machines = []UsageMachine{{ID: "mch_a", State: UsageAnswered}}
	body, err := fitLinkUsage(&a, UsageGroupsMax)
	if err != nil || len(body) > federation.MaxUsage || a.GroupsCut == nil || a.Days.GroupsCut != nil || records(a.Groups, a.Rest) != 200 || records(a.Days.Groups, a.Days.Rest) != 200 {
		t.Fatalf("%d bytes %v, groups %+v days %+v", len(body), err, a.GroupsCut, a.Days.GroupsCut)
	}
	// The view's own read (50 model groups with the ledger's longest
	// keys, 200 days). With sums as records give them (every kind and a
	// priced amount) it fits with no cut. With every member of every sum
	// at its largest it is over the bound: the days are cut, the newest
	// stay, and the cut says so; nothing is sent over the bound.
	view := func(sum UsageSum) (UsageAnswer, int) {
		a := UsageAnswer{By: UsageByModel, Days: &UsageDays{}, NotCounted: []NotCounted{}, Total: sum}
		for i := range 50 {
			a.Groups = append(a.Groups, UsageGroup{Key: fmt.Sprintf("%0128d", i), UsageSum: sum})
		}
		for i := range 200 {
			a.Days.Groups = append(a.Days.Groups, UsageGroup{Key: time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), UsageSum: sum})
		}
		boundGroups(&a, 0, UsageAnswerMax, usageSize)
		var wire bytes.Buffer
		json.NewEncoder(&wire).Encode(a)
		return a, wire.Len()
	}
	full := UsageSum{}
	fillSum(&full)
	usual := full
	usual.UnknownRecords, usual.PartialRecords, usual.Caveats = nil, nil, nil
	priced := price.Amount{}
	priced.Add(1<<40, 1<<20)
	usual.Amount = &priced
	a, size := view(usual)
	t.Logf("50 groups and 200 days, usual sums: %d bytes of %d", size, UsageAnswerMax)
	if a.GroupsCut != nil || a.Days.GroupsCut != nil || size > UsageAnswerMax {
		t.Fatalf("usual sums: %d bytes, cuts %+v %+v", size, a.GroupsCut, a.Days.GroupsCut)
	}
	a, size = view(full)
	t.Logf("50 groups and 200 days, every member at its largest: %d bytes after the cut %+v", size, a.Days.GroupsCut)
	if c := a.Days.GroupsCut; size > UsageAnswerMax || c == nil || c.Kept != "newest" || c.Reason != "size" || a.GroupsCut != nil || len(a.Groups) != 50 || a.Days.Groups[len(a.Days.Groups)-1].Key != "2026-07-19" {
		t.Fatalf("largest sums: %d bytes, cuts %+v %+v", size, a.GroupsCut, a.Days.GroupsCut)
	}
}

// fillSum gives a sum every member, at a large value.
func fillSum(u *UsageSum) {
	big := int64(1) << 60
	for _, k := range u.kinds() {
		n := big
		*k = KindSum{Tokens: &n, Partial: true, Incomplete: 1 << 30, NotGiven: 1 << 30}
	}
	u.Records, u.FallbackModelRecords = 1<<30, 1<<30
	u.UnknownRecords = map[string]int{"recovered": 1 << 30, "not_captured": 1 << 30, "absent": 1 << 30, "unreadable": 1 << 30, "cut": 1 << 30, "refused": 1 << 30, "unattributed": 1 << 30}
	u.PartialRecords = map[string]int{"subagents": 1 << 30, "nested_calls": 1 << 30}
	u.Caveats = map[string]int{"zero_or_missing": 1 << 30}
	amount := price.Amount{}
	amount.Add(1<<40, 1<<20)
	for _, reason := range []string{"no_price", "model_unknown", "no_kind_price", "tokens_unknown", "pricing_unavailable"} {
		amount.Missing(reason)
	}
	u.Amount = &amount
}

func TestUsageDaySeriesMachines(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, sa := openTokenUsage(t)
	b, sb := tokenUsageOn(t, otherMachine(t))
	at := []string{"2026-11-09T10:00:00Z", "2026-11-10T10:00:00Z", "2026-11-12T10:00:00Z", "2026-11-13T10:00:00Z"}
	zoneTurns(t, a, sa, "a", at...)
	zoneTurns(t, a, sa, "x", "2026-11-11T10:00:00Z")
	zoneTurns(t, b, sb, "b", at...)
	idb := machineID(t, sb)
	since, until := "2026-11-13T00:00:00.000000000Z", "2026-11-14T00:00:00.000000000Z"
	span := &federation.UsageSpan{Since: "2026-11-07T00:00:00.000000000Z", Until: until}
	q := federation.UsageQuery{Since: since, Until: until, By: UsageByModel, Limit: UsageGroupsMax, Zone: "UTC", Days: span}
	link := func(q federation.UsageQuery) ([]byte, error) {
		in := UsageQuery{Since: q.Since, Until: q.Until, By: q.By, Limit: q.Limit, Zone: q.Zone}
		if q.Days != nil {
			in.Days = &UsageSpan{Since: q.Days.Since, Until: q.Days.Until}
		}
		return b.LinkUsage(ctx, viewGrant, fmt.Sprint(federation.UsageShape), in)
	}
	raw, err := link(q)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := readPeerUsage(raw, idb, q)
	if err != nil || dayKeys(theirs.Days) != "2026-11-09=1 2026-11-10=1 2026-11-12=1 2026-11-13=1" || theirs.Total.Records != 1 {
		t.Fatalf("B's series: %+v %v", theirs.Days, err)
	}
	zone, _ := parseZone("UTC")
	mine, err := a.localUsage(ctx, ledgerRead{sel: task.UsageSelection{Since: since, Until: until, Wider: &task.UsageSpan{Since: span.Since, Until: span.Until}}, by: UsageByModel, now: time.Now(), machines: true, zone: zone})
	if err != nil {
		t.Fatal(err)
	}
	self := peerUsage{machine: mine.Machines[0], answer: &mine}
	m := mergedOf(UsageByModel, 0, self, peerUsage{machine: theirs.Machines[0], answer: &theirs})
	if dayKeys(m.Days) != "2026-11-09=2 2026-11-10=2 2026-11-11=1 2026-11-12=2 2026-11-13=2" || m.Days.GroupsCut != nil || m.Total.Records != 2 || m.Machines[1].DaysCut || m.Days.Since != span.Since {
		t.Fatalf("merged days: %s %+v", dayKeys(m.Days), m.Days)
	}
	// B kept its newest two days: 12 and 13 Nov.
	cut := theirs
	days := *theirs.Days
	rest := UsageSum{}
	rest.merge(days.Groups[0].UsageSum)
	rest.merge(days.Groups[1].UsageSum)
	days.Groups, days.Rest, days.GroupsCut = days.Groups[2:], &rest, &UsageCut{Shown: 2, Of: 4, Reason: "size", Kept: "newest", From: "2026-11-12"}
	cut.Days = &days
	m = mergedOf(UsageByModel, 0, self, peerUsage{machine: cut.Machines[0], answer: &cut})
	lacking := map[string]bool{}
	for _, g := range m.Days.Groups {
		lacking[g.Key] = g.Lacking
		if g.Lacking != g.Input.Partial {
			t.Fatalf("day %s: lacking %v, partial %v", g.Key, g.Lacking, g.Input.Partial)
		}
	}
	if dayKeys(m.Days) != "2026-11-09=1 2026-11-10=1 2026-11-11=1 2026-11-12=2 2026-11-13=2" || !lacking["2026-11-09"] || !lacking["2026-11-10"] || !lacking["2026-11-11"] || lacking["2026-11-12"] || lacking["2026-11-13"] ||
		!m.Machines[1].DaysCut || m.Machines[1].DaysFrom != "2026-11-12" || m.Machines[0].DaysFrom != "" || m.Days.GroupsCut.From != "2026-11-12" || m.Machines[1].GroupsCut || m.Machines[0].DaysCut || m.Days.Rest == nil || m.Days.Rest.Records != 2 || m.Days.GroupsCut == nil || m.Days.GroupsCut.Reason != "machine" || m.GroupsCut != nil {
		t.Fatalf("a machine that cut its days: %s lacking %v cut %+v", dayKeys(m.Days), lacking, m.Days.GroupsCut)
	}
	// The strict read: a series only when asked, of the range asked.
	plain := q
	plain.Days, plain.Zone = nil, ""
	other := q
	other.Days = &federation.UsageSpan{Since: "2026-11-01T00:00:00.000000000Z", Until: until}
	for name, asked := range map[string]federation.UsageQuery{"not asked": plain, "another range": other} {
		if _, err := readPeerUsage(raw, idb, asked); !errors.Is(err, errUsageUnreadable) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	without, err := link(federation.UsageQuery{Since: since, Until: until, By: UsageByModel, Limit: UsageGroupsMax, Zone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readPeerUsage(without, idb, q); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("an answer without the series asked: %v", err)
	}
	// The route's own rules for a series.
	for name, bad := range map[string]federation.UsageQuery{
		"no zone":         {Since: since, Until: until, By: UsageByModel, Days: span},
		"by day":          {Since: since, Until: until, By: UsageByDay, Zone: "UTC", Days: span},
		"does not hold":   {Since: "2026-11-01T00:00:00Z", Until: until, Zone: "UTC", Days: span},
		"not a time":      {Since: since, Until: until, Zone: "UTC", Days: &federation.UsageSpan{Since: "2026-11-07"}},
		"open selection":  {Zone: "UTC", Days: span},
		"selection later": {Since: since, Zone: "UTC", Days: span},
	} {
		if _, err := link(bad); !isCode(err, InvalidArgument) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestUsageDayCutSaysItsFirstDay(t *testing.T) {
	t.Parallel()
	n := int64(1)
	answer := func(zone, by string, days int) UsageAnswer {
		a := UsageAnswer{By: by, Zone: zone, NotCounted: []NotCounted{}}
		list := &a.Groups
		if by != UsageByDay {
			a.Days = &UsageDays{}
			list = &a.Days.Groups
			a.Groups = []UsageGroup{{Key: "m1", UsageSum: UsageSum{Records: 1, Input: KindSum{Tokens: &n}}}, {Key: "m2", UsageSum: UsageSum{Records: 1, Input: KindSum{Tokens: &n}}}}
		}
		for i := range days {
			*list = append(*list, UsageGroup{Key: time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), UsageSum: UsageSum{Records: 1, Input: KindSum{Tokens: &n}}})
		}
		return a
	}
	// The limit of 200 days, then a size bound.
	a := answer("UTC", UsageByModel, 300)
	boundGroups(&a, 1, UsageAnswerMax, usageSize)
	if c := a.Days.GroupsCut; c == nil || c.From != "2026-04-11" || a.Days.Groups[0].Key != c.From || a.GroupsCut == nil || a.GroupsCut.From != "" {
		t.Fatalf("limit: days %+v groups %+v", a.Days.GroupsCut, a.GroupsCut)
	}
	a = answer("UTC", UsageByModel, 300)
	boundGroups(&a, 0, 8<<10, usageSize)
	if c := a.Days.GroupsCut; c == nil || c.Reason != "size" || len(a.Days.Groups) == 0 || c.From != a.Days.Groups[0].Key || usageSize(a) > 8<<10 || !strings.Contains(fmt.Sprintf("%s", mustJSON(t, a)), `"from":"`+c.From+`"`) {
		t.Fatalf("size: %+v, %d bytes", a.Days.GroupsCut, usageSize(a))
	}
	// by day is the same list rule.
	a = answer("Asia/Shanghai", UsageByDay, 10)
	boundGroups(&a, 3, UsageAnswerMax, usageSize)
	if c := a.GroupsCut; c == nil || c.From != "2026-01-08" || a.Groups[0].Key != "2026-01-08" {
		t.Fatalf("by day: %+v", a.GroupsCut)
	}
	// No day kept: the day after the newest one.
	a = answer("UTC", UsageByModel, 10)
	a.groupings()[1].order()
	a.groupings()[1].cutTo(0, "size")
	if c := a.Days.GroupsCut; c.From != "2026-01-11" || len(a.Days.Groups) != 0 {
		t.Fatalf("no day kept: %+v", c)
	}
	// Without a named zone: the cut of a build before zones.
	a = answer("", UsageByDay, 10)
	boundGroups(&a, 3, UsageAnswerMax, usageSize)
	if c := a.GroupsCut; c == nil || c.From != "" || strings.Contains(string(mustJSON(t, a)), `"from"`) {
		t.Fatalf("no zone: %+v", a.GroupsCut)
	}
	// The strict read.
	day := func(keys ...string) []UsageGroup {
		var out []UsageGroup
		for _, k := range keys {
			out = append(out, UsageGroup{Key: k})
		}
		return out
	}
	for _, c := range []struct {
		name   string
		cut    *UsageCut
		groups []UsageGroup
		days   bool
		ok     bool
	}{
		{"no cut", nil, day("2026-11-12"), true, true},
		{"the oldest shown day", &UsageCut{From: "2026-11-12"}, day("2026-11-12", "2026-11-13"), true, true},
		{"no day shown", &UsageCut{From: "2026-11-14"}, nil, true, true},
		{"no day said", &UsageCut{}, day("2026-11-12"), true, false},
		{"a later day than the oldest shown", &UsageCut{From: "2026-11-13"}, day("2026-11-12", "2026-11-13"), true, false},
		{"an earlier day", &UsageCut{From: "2026-11-01"}, day("2026-11-12"), true, false},
		{"no date", &UsageCut{From: "soon"}, nil, true, false},
		{"other groups say none", &UsageCut{}, day("m1"), false, true},
		{"other groups with a day", &UsageCut{From: "2026-11-12"}, day("m1"), false, false},
	} {
		if got := cutFromValid(c.cut, c.groups, c.days); got != c.ok {
			t.Fatalf("%s: %v", c.name, got)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
