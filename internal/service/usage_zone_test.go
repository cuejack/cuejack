package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// zoneTurns records one turn of 1,000,000 input tokens at each instant.
func zoneTurns(t *testing.T, svc *Service, s *task.Store, key string, at ...string) {
	t.Helper()
	for i, a := range at {
		pricedTurn(t, s, delegate(t, svc, "me", fmt.Sprint(key, i)), a, harnessPriceRow("model-a", 1000000, 0, 0, 0, 0))
	}
}

// daysOf is a day answer's records by day key.
func daysOf(t *testing.T, a UsageAnswer) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, g := range a.Groups {
		out[g.Key] = g.Records
	}
	return out
}

func sameDays(got, want map[string]int) bool {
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

func TestUsageZoneCut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openTokenUsage(t)
	// Shanghai is UTC+8 with no daylight saving: its 13 Nov starts at
	// 12 Nov 16:00 UTC.
	zoneTurns(t, svc, s, "k", "2026-11-12T15:59:59Z", "2026-11-12T16:00:00Z", "2026-11-13T15:59:59.999999999Z", "2026-11-13T16:00:00Z")
	for zone, want := range map[string]map[string]int{
		"Asia/Shanghai":       {"2026-11-12": 1, "2026-11-13": 2, "2026-11-14": 1},
		"UTC":                 {"2026-11-12": 2, "2026-11-13": 2},
		"America/Los_Angeles": {"2026-11-12": 2, "2026-11-13": 2},
		"+08:00":              {"2026-11-12": 1, "2026-11-13": 2, "2026-11-14": 1},
		"-08:00":              {"2026-11-12": 2, "2026-11-13": 2},
		"+05:45":              {"2026-11-12": 2, "2026-11-13": 2},
		"+14:00":              {"2026-11-13": 2, "2026-11-14": 2},
	} {
		a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByDay, Zone: zone})
		if err != nil || a.Zone != zone || !sameDays(daysOf(t, a), want) || a.Total.Records != 4 {
			t.Fatalf("zone %s: zone %q days %v, %v", zone, a.Zone, daysOf(t, a), err)
		}
	}
	// Without a zone: the local zone of the machine that is asked.
	if err := svc.SetLocalZone("Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByDay})
	if err != nil || a.Zone != "Asia/Shanghai" || daysOf(t, a)["2026-11-14"] != 1 {
		t.Fatalf("local zone: %q %v %v", a.Zone, daysOf(t, a), err)
	}
	// An agent's read is the same read.
	if a, err = svc.Usage(ctx, Agent, UsageQuery{Originator: "me", By: UsageByDay}); err != nil || a.Zone != "Asia/Shanghai" || daysOf(t, a)["2026-11-13"] != 2 {
		t.Fatalf("agent: %q %v %v", a.Zone, daysOf(t, a), err)
	}
	// A read that cuts no day and reads no date names no zone.
	for _, q := range []UsageQuery{{}, {By: UsageByModel}, {Since: "2026-11-12T16:00:00Z", Zone: "UTC"}, {Since: "24h"}} {
		if a, err := svc.Usage(ctx, Owner, q); err != nil || a.Zone != "" {
			t.Fatalf("%+v: zone %q, %v", q, a.Zone, err)
		}
	}
	for _, bad := range []string{"Local", "Mars/Olympus", "+15:00", "+14:01", "+08:60", "+8:00", "0800", "../etc/passwd", "/etc/localtime", "Asia/Shanghai ", strings.Repeat("A", 65)} {
		if _, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByDay, Zone: bad}); !isCode(err, InvalidArgument) {
			t.Fatalf("zone %q: %v", bad, err)
		}
	}
}

// New York leaves daylight saving on 1 Nov 2026 (25 hours) and enters it on 8
// Mar 2026 (23 hours); São Paulo's clock jumped over midnight on 4 Nov 2018.
func TestUsageZoneDaylightSaving(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, s := openTokenUsage(t)
	// 1 Nov in New York is 04:00 UTC to 2 Nov 05:00 UTC.
	zoneTurns(t, svc, s, "fall", "2026-11-01T03:59:59Z", "2026-11-01T04:00:00Z", "2026-11-01T05:30:00Z", "2026-11-01T06:30:00Z", "2026-11-02T04:59:59Z", "2026-11-02T05:00:00Z")
	a, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByDay, Zone: "America/New_York"})
	if err != nil || !sameDays(daysOf(t, a), map[string]int{"2026-10-31": 1, "2026-11-01": 4, "2026-11-02": 1}) {
		t.Fatalf("the transition day: %v %v", daysOf(t, a), err)
	}
	for _, c := range []struct {
		zone, since, until string
		hours              float64
		records            int
	}{
		{"America/New_York", "2026-11-01", "2026-11-02", 25, 4},
		{"America/New_York", "2026-03-08", "2026-03-09", 23, 0},
		{"America/New_York", "2026-07-01", "2026-07-02", 24, 0},
		{"UTC", "2026-11-01", "2026-11-02", 24, 4},
		{"+08:00", "2026-11-01", "2026-11-02", 24, 4},
	} {
		a, err := svc.Usage(ctx, Owner, UsageQuery{Since: c.since, Until: c.until, Zone: c.zone})
		if err != nil {
			t.Fatal(c, err)
		}
		from, _ := time.Parse(task.TimeLayout, a.Since)
		to, _ := time.Parse(task.TimeLayout, a.Until)
		if to.Sub(from).Hours() != c.hours || a.Total.Records != c.records || a.Zone != c.zone {
			t.Fatalf("%+v: %s to %s, %d records, zone %q", c, a.Since, a.Until, a.Total.Records, a.Zone)
		}
	}
	// The date bounds and the day keys are one cut: the records of a date
	// range are those of its day groups.
	a, err = svc.Usage(ctx, Owner, UsageQuery{Since: "2026-11-01", Until: "2026-11-02", By: UsageByDay, Zone: "America/New_York"})
	if err != nil || !sameDays(daysOf(t, a), map[string]int{"2026-11-01": 4}) {
		t.Fatalf("a date range by day: %v %v", daysOf(t, a), err)
	}
	// A date bound uses the local zone when the query names none.
	if err := svc.SetLocalZone("America/New_York"); err != nil {
		t.Fatal(err)
	}
	if a, err = svc.Usage(ctx, Owner, UsageQuery{Since: "2026-11-01", Until: "2026-11-02"}); err != nil || a.Since != "2026-11-01T04:00:00.000000000Z" || a.Until != "2026-11-02T05:00:00.000000000Z" || a.Zone != "America/New_York" {
		t.Fatalf("local date bounds: %s %s %q %v", a.Since, a.Until, a.Zone, err)
	}
	sp, err := parseZone("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	if at, ok := sp.dayStart("2018-11-04"); !ok || task.Stamp(at) != "2018-11-04T03:00:00.000000000Z" || sp.day(task.Stamp(at)) != "2018-11-04" || sp.day(task.Stamp(at.Add(-time.Second))) != "2018-11-03" {
		t.Fatalf("a day that starts after a jump: %v", at)
	}
	for _, bad := range []string{"2026-11-31", "2026-13-01", "26-11-01", "yesterday"} {
		if _, err := svc.Usage(ctx, Owner, UsageQuery{Since: bad}); !isCode(err, InvalidArgument) {
			t.Fatalf("since %q: %v", bad, err)
		}
	}
}

func TestUsageProcessZone(t *testing.T) {
	t.Parallel()
	now := time.Now()
	z := processZone(now)
	_, want := now.In(time.Local).Zone()
	if _, got := now.In(z.loc).Zone(); got != want || z.name == "" || z.name == "Local" {
		t.Fatalf("zone %q offset %d, local offset %d", z.name, got, want)
	}
	if again, err := parseZone(z.name); err != nil || again.name != z.name {
		t.Fatalf("the local zone %q is not a zone of a query: %v", z.name, err)
	}
	// Kiritimati (UTC+14) and Etc/GMT+12 (UTC-12) cannot both give the
	// local offset: at least one of them becomes the offset.
	offsets := 0
	for _, name := range []string{"Pacific/Kiritimati", "Etc/GMT+12", "", "Local", "Mars/Olympus"} {
		got := namedOrOffset(name, now)
		if _, o := now.In(got.loc).Zone(); o != want || got.name == "Local" || got.name == "" {
			t.Fatalf("%q: zone %q offset %d, local offset %d", name, got.name, o, want)
		}
		if zoneOffset.MatchString(got.name) {
			offsets++
		}
	}
	if offsets < 4 {
		t.Fatalf("%d of 5 names became the offset", offsets)
	}
}

// Two machines whose local zones are a day apart, asked with one zone.
func TestUsageZoneTwoMachines(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svcA, a := openTokenUsage(t)
	svcB, b := tokenUsageOn(t, otherMachine(t))
	// Kiritimati is UTC+14, Etc/GMT+12 is UTC-12: never the same date.
	if err := errors.Join(svcA.SetLocalZone("Pacific/Kiritimati"), svcB.SetLocalZone("Etc/GMT+12")); err != nil {
		t.Fatal(err)
	}
	at := []string{"2026-11-12T09:59:59Z", "2026-11-12T10:00:00Z", "2026-11-13T11:00:00Z"}
	zoneTurns(t, svcA, a, "a", at...)
	zoneTurns(t, svcB, b, "b", at...)
	own := func(svc *Service) map[string]int {
		t.Helper()
		got, err := svc.Usage(ctx, Owner, UsageQuery{By: UsageByDay})
		if err != nil {
			t.Fatal(err)
		}
		return daysOf(t, got)
	}
	if da, db := own(svcA), own(svcB); !sameDays(da, map[string]int{"2026-11-12": 1, "2026-11-13": 1, "2026-11-14": 1}) || !sameDays(db, map[string]int{"2026-11-11": 2, "2026-11-12": 1}) {
		t.Fatalf("each machine's local days: %v %v", da, db)
	}
	// As A's owner's read asks: A's local zone, for both machines.
	zone, err := svcA.zone("", time.Now())
	if err != nil || zone.name != "Pacific/Kiritimati" {
		t.Fatal(zone, err)
	}
	mine, err := svcA.localUsage(ctx, ledgerRead{by: UsageByDay, now: time.Now(), machines: true, zone: zone})
	if err != nil {
		t.Fatal(err)
	}
	q := federation.UsageQuery{By: UsageByDay, Limit: UsageGroupsMax, Zone: zone.name}
	raw, err := svcB.LinkUsage(ctx, viewGrant, fmt.Sprint(federation.UsageShape), UsageQuery{By: q.By, Limit: q.Limit, Zone: q.Zone})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := readPeerUsage(raw, machineID(t, b), q)
	if err != nil || theirs.Zone != zone.name {
		t.Fatalf("B's answer in A's zone: %q %v", theirs.Zone, err)
	}
	merged := mergedOf(UsageByDay, 0, peerUsage{machine: mine.Machines[0], answer: &mine}, peerUsage{machine: theirs.Machines[0], answer: &theirs})
	if !sameDays(daysOf(t, merged), map[string]int{"2026-11-12": 2, "2026-11-13": 2, "2026-11-14": 2}) || merged.Total.Records != 6 {
		t.Fatalf("merged days: %v", daysOf(t, merged))
	}
	// Without a zone: UTC days and no zone member, the earlier answer.
	old := federation.UsageQuery{By: UsageByDay, Limit: UsageGroupsMax}
	if raw, err = svcB.LinkUsage(ctx, viewGrant, fmt.Sprint(federation.UsageShape), UsageQuery{By: old.By, Limit: old.Limit}); err != nil || strings.Contains(string(raw), `"zone"`) {
		t.Fatalf("an answer without a zone: %s %v", raw, err)
	}
	utc, err := readPeerUsage(raw, machineID(t, b), old)
	if err != nil || !sameDays(daysOf(t, utc), map[string]int{"2026-11-12": 2, "2026-11-13": 1}) {
		t.Fatalf("UTC days: %v %v", daysOf(t, utc), err)
	}
	// Those days never merge as days of the zone asked: the answer is
	// not read, in both directions.
	if _, err := readPeerUsage(raw, machineID(t, b), q); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("an answer without the zone asked was read: %v", err)
	}
	inTokyo, err := svcB.LinkUsage(ctx, viewGrant, fmt.Sprint(federation.UsageShape), UsageQuery{By: q.By, Limit: q.Limit, Zone: "Asia/Tokyo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, asked := range []federation.UsageQuery{q, old} {
		if _, err := readPeerUsage(inTokyo, machineID(t, b), asked); !errors.Is(err, errUsageUnreadable) {
			t.Fatalf("an answer in another zone was read for %+v: %v", asked, err)
		}
	}
	// A zone that the machine does not know is its typed refusal, which
	// the asking machine reads as a state and never as numbers.
	if _, err := svcB.LinkUsage(ctx, viewGrant, fmt.Sprint(federation.UsageShape), UsageQuery{By: UsageByDay, Zone: "Mars/Olympus"}); !errors.Is(err, ErrUsageZone) {
		t.Fatalf("an unknown zone: %v", err)
	}
	if state, _ := usagePeerState(&federation.StatusError{Status: http.StatusBadRequest, Reason: federation.UsageReasonZone}); state != UsageNotSupported {
		t.Fatal(state)
	}
}
