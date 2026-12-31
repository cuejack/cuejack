package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// stamp is a ledger stamp of a time.
func stamp(t time.Time) string { return task.Stamp(t) }

// seconds gives the values of a date's hours as numbers, -1 for null.
func seconds(d UsageDelegation, date string) []int64 {
	for _, x := range d.Hours.Days {
		if x.Date == date {
			out := make([]int64, len(x.Seconds))
			for i, v := range x.Seconds {
				out[i] = -1
				if v != nil {
					out[i] = *v
				}
			}
			return out
		}
	}
	return nil
}

func TestDelegationOutcomes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ state, outcome, want string }{
		{task.Submitted, "", DelegationOpen}, {task.Working, "", DelegationOpen}, {task.InputRequired, "", DelegationOpen},
		{task.Completed, "succeeded", DelegationSucceeded}, {task.Completed, "", DelegationSucceeded}, {task.Completed, "failed", DelegationFailed},
		{task.Failed, "", DelegationFailed}, {task.Failed, "succeeded", DelegationFailed}, {task.Rejected, "", DelegationFailed},
		{task.Canceled, "", DelegationCanceled}, {task.Canceled, "succeeded", DelegationCanceled},
	} {
		if got := delegationOutcome(c.state, c.outcome); got != c.want {
			t.Errorf("%s/%s = %s, want %s", c.state, c.outcome, got, c.want)
		}
	}
}

// The fold in a zone with daylight saving (America/New_York; the clock goes
// back on 1 Nov 2026 and forward on 8 Mar 2026).
func TestDelegationFold(t *testing.T) {
	t.Parallel()
	ny, err := parseZone("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, ny.loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// The period: 31 Oct to 2 Nov (3 days, 73 hours), now 2 Nov 13:20.
	now := at("2026-11-02 13:20")
	f := newDelegationFold(ny, stamp(at("2026-10-31 00:00")), stamp(at("2026-11-03 00:00")), now)
	for _, tk := range []task.DelegatedTask{
		{CreatedAt: stamp(at("2026-10-30 23:59")), Profile: "p", State: task.Completed}, // a day of the series only: in its day's count, not in the period's
		{CreatedAt: stamp(at("2026-11-01 23:30")), Profile: "p", State: task.Completed},
		{CreatedAt: stamp(at("2026-11-01 01:30")), Profile: "q", State: task.Completed, Outcome: "failed"},
		{CreatedAt: stamp(at("2026-11-02 09:00")), Session: true, State: task.Working},
		{CreatedAt: stamp(at("2026-11-02 10:00")), Profile: "p", State: task.Canceled},
	} {
		f.task(tk)
	}
	for _, a := range []task.AttemptSpan{
		{CreatedAt: stamp(at("2026-11-02 10:30")), EndedAt: stamp(at("2026-11-02 12:15")), Phase: task.PhaseEnded, SessionID: "s1"},
		{CreatedAt: stamp(at("2026-11-02 12:50")), Phase: task.PhaseRunning, SessionID: "s2"},
		// 00:30 to 03:00 on the day the clock goes back: 3.5 hours.
		{CreatedAt: stamp(at("2026-11-01 00:30")), EndedAt: stamp(at("2026-11-01 03:00")), Phase: task.PhaseCancelled, SessionID: "s1"},
		// Before the range: only its part in it.
		{CreatedAt: stamp(at("2026-10-30 23:00")), EndedAt: stamp(at("2026-10-31 00:10")), Phase: task.PhaseInterrupted, SessionID: "s4"},
		{CreatedAt: stamp(at("2026-11-02 09:00")), EndedAt: stamp(at("2026-11-02 10:00")), Phase: task.PhaseUncertain, SessionID: "s3"},
		{CreatedAt: stamp(at("2026-11-02 09:00")), EndedAt: stamp(at("2026-11-02 10:00")), Phase: task.PhaseResolved, SessionID: "s3"},
		{CreatedAt: stamp(at("2026-11-02 09:00")), Phase: task.PhaseEnded, SessionID: "s3"},
	} {
		f.span(a)
	}
	d := f.done()
	if d.Tasks != 4 || d.Outcomes != (DelegationOutcomes{Succeeded: 1, Failed: 1, Canceled: 1, Open: 1}) || d.Hours.LeftOut != 3 || d.Hours.Sessions != 3 || d.Connected != 1 || d.Hours.Unit != "second" {
		t.Fatalf("counts %+v", d)
	}
	if want := []DelegationGroup{{Key: "p", Tasks: 2}, {Key: "", Session: true, Tasks: 1}, {Key: "q", Tasks: 1}}; !slices.Equal(d.Profiles, want) {
		t.Fatalf("profiles %+v", d.Profiles)
	}
	if want := []DelegationDay{{"2026-10-30", 1}, {"2026-11-01", 2}, {"2026-11-02", 2}}; !slices.Equal(d.Days, want) {
		t.Fatalf("days %+v", d.Days)
	}
	if len(d.Hours.Days) != 3 || d.Hours.Days[0].Date != "2026-10-31" {
		t.Fatalf("hours %+v", d.Hours.Days)
	}
	oct31, nov1, nov2 := seconds(d, "2026-10-31"), seconds(d, "2026-11-01"), seconds(d, "2026-11-02")
	if oct31[0] != 600 || oct31[1] != 0 || nov1[0] != 1800 || nov1[1] != 3600 || nov1[2] != 3600 || nov1[3] != 0 {
		t.Fatalf("31 Oct %v\n1 Nov %v", oct31, nov1)
	}
	if nov2[10] != 1800 || nov2[11] != 3600 || nov2[12] != 900+600 || nov2[13] != 1200 || nov2[14] != -1 || nov2[23] != -1 || nov2[9] != 0 {
		t.Fatalf("2 Nov %v", nov2)
	}
	// The day the clock goes forward: 02:00 does not exist.
	march := newDelegationFold(ny, stamp(at("2026-03-08 00:00")), stamp(at("2026-03-09 00:00")), now)
	march.span(task.AttemptSpan{CreatedAt: stamp(at("2026-03-08 01:30")), EndedAt: stamp(at("2026-03-08 03:30")), Phase: task.PhaseEnded, SessionID: "s1"})
	if h := seconds(march.done(), "2026-03-08"); h[1] != 1800 || h[2] != -1 || h[3] != 1800 || h[4] != 0 {
		t.Fatalf("8 Mar %v", h)
	}
}

// delegationAnswer is a machine's answer with delegated work, as the
// read across machines takes it.
func delegationAnswer(id string, d UsageDelegation, since string) UsageAnswer {
	a := UsageAnswer{Zone: "UTC", NotCounted: []NotCounted{}, Delegation: &d,
		Machines: []UsageMachine{{ID: id, Name: id, State: UsageAnswered, Coverage: UsageCoverageComplete, TasksSince: since}}}
	return a
}

func hourRow(date string, values ...int64) DelegationHourDay {
	row := DelegationHourDay{Date: date, Seconds: make([]*int64, 24)}
	for i, v := range values {
		if v >= 0 {
			row.Seconds[i] = &v
		}
	}
	return row
}

func TestDelegationMachines(t *testing.T) {
	t.Parallel()
	a := delegationAnswer("mch_a", UsageDelegation{Tasks: 3, Outcomes: DelegationOutcomes{Succeeded: 2, Open: 1},
		Profiles: []DelegationGroup{{Key: "p", Tasks: 2}, {Session: true, Tasks: 1}},
		Days:     []DelegationDay{{"2026-11-12", 1}, {"2026-11-13", 2}},
		Hours:    DelegationHours{Unit: DelegationUnit, LeftOut: 1, Days: []DelegationHourDay{hourRow("2026-11-13", 100, -1, 5)}}}, "2026-11-01T00:00:00Z")
	b := delegationAnswer("mch_b", UsageDelegation{Tasks: 4, Outcomes: DelegationOutcomes{Failed: 1, Canceled: 3},
		Profiles: []DelegationGroup{{Key: "p", Tasks: 1}}, ProfilesRest: &DelegationRest{Groups: 2, Tasks: 3},
		Days:  []DelegationDay{{"2026-11-13", 4}},
		Hours: DelegationHours{Unit: DelegationUnit, Days: []DelegationHourDay{hourRow("2026-11-13", 50, 60, -1)}}}, "")
	m := MergeForTest(UsageByModel, "UTC", a, b)
	d := m.Delegation
	if d == nil || d.Tasks != 7 || d.Outcomes != (DelegationOutcomes{Succeeded: 2, Failed: 1, Canceled: 3, Open: 1}) || d.Hours.LeftOut != 1 {
		t.Fatalf("sums %+v", d)
	}
	if want := []DelegationGroup{{Key: "p", Tasks: 3}, {Session: true, Tasks: 1}}; !slices.Equal(d.Profiles, want) || *d.ProfilesRest != (DelegationRest{Groups: 2, Tasks: 3}) {
		t.Fatalf("profiles %+v rest %+v", d.Profiles, d.ProfilesRest)
	}
	if want := []DelegationGroup{{Key: "mch_a", Tasks: 3}, {Key: "mch_b", Tasks: 4}}; !slices.Equal(d.Machines, want) {
		t.Fatalf("machines %+v", d.Machines)
	}
	if want := []DelegationDay{{"2026-11-12", 1}, {"2026-11-13", 6}}; !slices.Equal(d.Days, want) {
		t.Fatalf("days %+v", d.Days)
	}
	if h := seconds(*d, "2026-11-13"); h[0] != 150 || h[1] != 60 || h[2] != 5 || h[3] != -1 {
		t.Fatalf("hours %v", h)
	}
	if m.Machines[0].TasksSince != "2026-11-01T00:00:00Z" || m.Machines[1].TasksSince != "" {
		t.Fatalf("machines %+v", m.Machines)
	}
	// More than 50 profiles: the largest stay, the others are in the rest.
	var many UsageDelegation
	for i := range 60 {
		many.Profiles = append(many.Profiles, DelegationGroup{Key: fmt.Sprintf("p%02d", i), Tasks: 100 - i})
	}
	boundProfiles(&many, nil)
	if len(many.Profiles) != 50 || many.Profiles[49].Key != "p49" || *many.ProfilesRest != (DelegationRest{Groups: 10, Tasks: 10*100 - (50+59)*10/2}) {
		t.Fatalf("bound %d %+v", len(many.Profiles), many.ProfilesRest)
	}
}

// On a real ledger the read gives this machine's tasks and its first task.
func TestDelegationQuery(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	ctx := context.Background()
	delegate(t, svc, "me", "k1")
	delegate(t, svc, "me", "k2")
	today := time.Now().UTC().Format(time.DateOnly)
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	good := UsageQuery{Machines: true, Delegation: true, Zone: "UTC", Since: today, Until: tomorrow, Days: &UsageSpan{Since: today, Until: tomorrow}}
	for name, q := range map[string]UsageQuery{
		"no machines":   {Delegation: true, Zone: "UTC", Since: today, Until: tomorrow, Days: good.Days},
		"no days":       {Machines: true, Delegation: true, Zone: "UTC", Since: today, Until: tomorrow},
		"open range":    {Machines: true, Delegation: true, Zone: "UTC", Since: today, Days: &UsageSpan{Since: today}},
		"93 days":       {Machines: true, Delegation: true, Zone: "UTC", Since: "2026-01-01", Until: "2026-04-04", Days: &UsageSpan{Since: "2026-01-01", Until: "2026-04-04"}},
		"202 days back": {Machines: true, Delegation: true, Zone: "UTC", Since: "2026-06-01", Until: "2026-06-02", Days: &UsageSpan{Since: "2026-01-01", Until: "2026-07-22"}},
	} {
		if _, err := svc.Usage(ctx, Owner, q); !isInvalid(err) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := svc.Usage(ctx, Agent, UsageQuery{Originator: "me", Delegation: true, Since: today, Until: tomorrow, Days: good.Days}); !isInvalid(err) {
		t.Fatalf("an agent: %v", err)
	}
	a, err := svc.Usage(ctx, Owner, good)
	if err != nil {
		t.Fatal(err)
	}
	d := a.Delegation
	if d == nil || d.Tasks != 2 || d.Outcomes.Open != 2 || len(d.Profiles) != 1 || d.Profiles[0] != (DelegationGroup{Key: "fake", Tasks: 2}) ||
		len(d.Machines) != 1 || d.Machines[0] != (DelegationGroup{Key: machineID(t, s), Tasks: 2}) || len(d.Days) != 1 || d.Days[0] != (DelegationDay{Date: today, Tasks: 2}) ||
		len(d.Hours.Days) != 1 || a.Machines[0].TasksSince == "" {
		t.Fatalf("the read: %+v machines %+v", d, a.Machines)
	}
	// Without the ask, no member.
	good.Delegation = false
	if a, err = svc.Usage(ctx, Owner, good); err != nil || a.Delegation != nil || a.Machines[0].TasksSince != "" {
		t.Fatalf("without the ask: %+v %v", a.Delegation, err)
	}
}

func isInvalid(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == InvalidArgument
}

func TestDelegationMalformedWhole(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	delegate(t, svc, "me", "k1")
	// Whole UTC days, yesterday and today, so that the hours have two
	// dates at every time of day; a range from now on would end on
	// tomorrow's date from 23:00 UTC.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	since, until := task.Stamp(today.AddDate(0, 0, -1)), task.Stamp(today.AddDate(0, 0, 1))
	days := &UsageSpan{Since: task.Stamp(today.AddDate(0, 0, -2)), Until: until}
	// The asking machine sends ledger stamps, which are RFC 3339 times.
	q := UsageQuery{Since: since, Until: until, Zone: "UTC", Days: &UsageSpan{Since: days.Since, Until: days.Until}, Delegation: true}
	wire := federation.UsageQuery{Since: q.Since, Until: q.Until, Zone: "UTC", Days: &federation.UsageSpan{Since: q.Days.Since, Until: q.Days.Until}, Delegation: true}
	raw, err := svc.LinkUsage(context.Background(), viewGrant, "1", q)
	if err != nil {
		t.Fatal(err)
	}
	id := machineID(t, s)
	good, err := readPeerUsage(raw, id, wire)
	if err != nil || good.Delegation == nil || good.Delegation.Tasks != 1 || good.Machines[0].TasksSince == "" || len(good.Delegation.Hours.Days) != 2 {
		t.Fatalf("the real answer: %+v %v", good.Delegation, err)
	}
	// No owner count is a member: the answer has none, and one in the period
	// or in a day is a member this build does not know, so the answer is
	// refused whole.
	if strings.Contains(string(raw), "neededOwner") {
		t.Fatalf("usage.R71: the answer has an owner count: %s", raw)
	}
	var older map[string]any
	json.Unmarshal(raw, &older)
	older["answer"].(map[string]any)["delegation"].(map[string]any)["neededOwner"] = 5.0
	b, _ := json.Marshal(older)
	if _, err := readPeerUsage(b, id, wire); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("a period's owner count was read: %v", err)
	}
	json.Unmarshal(raw, &older)
	older["answer"].(map[string]any)["delegation"].(map[string]any)["days"].([]any)[0].(map[string]any)["neededOwner"] = 1.0
	b, _ = json.Marshal(older)
	if _, err := readPeerUsage(b, id, wire); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("a day's owner count was read: %v", err)
	}
	// Asked and absent, or present and not asked.
	unasked := wire
	unasked.Delegation = false
	if _, err := readPeerUsage(raw, id, unasked); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("not asked: %v", err)
	}
	plain, err := svc.LinkUsage(context.Background(), viewGrant, "1", UsageQuery{Since: q.Since, Until: q.Until, Zone: "UTC", Days: q.Days})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readPeerUsage(plain, id, wire); !errors.Is(err, errUsageUnreadable) {
		t.Fatalf("asked and absent: %v", err)
	}
	var required [][]string
	nullable := map[string]bool{}
	requiredMembers(reflect.TypeOf(UsageDelegation{}), []string{"answer", "delegation"}, &required, nullable)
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
			json.Unmarshal(raw, &doc)
			if !mutate(doc, path, change) {
				continue
			}
			tried++
			b, _ := json.Marshal(doc)
			if _, err := readPeerUsage(b, id, wire); !errors.Is(err, errUsageUnreadable) {
				t.Errorf("%s %s was read: %v", strings.Join(path, "."), what, err)
			}
		}
	}
	if len(required) < 15 || tried < 2*len(required) {
		t.Fatalf("%d required members, %d mutations tried", len(required), tried)
	}
	// Counts that do not add up.
	for name, edit := range map[string]func(d map[string]any){
		"more tasks": func(d map[string]any) { d["tasks"] = 2.0 },
		"negative hour": func(d map[string]any) {
			d["hours"].(map[string]any)["days"].([]any)[0].(map[string]any)["seconds"].([]any)[0] = -1.0
		},
		"23 hours": func(d map[string]any) {
			h := d["hours"].(map[string]any)["days"].([]any)[0].(map[string]any)
			h["seconds"] = h["seconds"].([]any)[:23]
		},
		"another unit":       func(d map[string]any) { d["hours"].(map[string]any)["unit"] = "minute" },
		"machine groups":     func(d map[string]any) { d["machines"] = []any{map[string]any{"key": "x", "tasks": 1.0}} },
		"a session with key": func(d map[string]any) { d["profiles"].([]any)[0].(map[string]any)["session"] = true },
	} {
		var doc map[string]any
		json.Unmarshal(raw, &doc)
		edit(doc["answer"].(map[string]any)["delegation"].(map[string]any))
		b, _ := json.Marshal(doc)
		if _, err := readPeerUsage(b, id, wire); !errors.Is(err, errUsageUnreadable) {
			t.Errorf("%s was read: %v", name, err)
		}
	}
	// The route's own checks.
	for name, bad := range map[string]UsageQuery{
		"no days":    {Since: q.Since, Until: q.Until, Zone: "UTC", Delegation: true},
		"open range": {Until: q.Until, Zone: "UTC", Days: &UsageSpan{Until: q.Until}, Delegation: true},
	} {
		if _, err := svc.LinkUsage(context.Background(), viewGrant, "1", bad); !isInvalid(err) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// One session with one or two attempts over the same hour (a queued attempt)
// gives that hour 3600 seconds, never 7200; two sessions give 7200.
func TestUsageHoursFoldOverlapPerSession(t *testing.T) {
	t.Parallel()
	z, _ := parseZone("UTC")
	from := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	for _, c := range []struct {
		name     string
		sessions []task.AttemptSpan
		want     int64
	}{
		{"one attempt", []task.AttemptSpan{{SessionID: "ses_1"}}, 3600},
		{"two attempts of one executor session", []task.AttemptSpan{{SessionID: "ses_1"}, {SessionID: "ses_1"}}, 3600},
		{"two sessions", []task.AttemptSpan{{SessionID: "ses_1"}, {SessionID: "ses_2"}}, 7200},
	} {
		f := newDelegationFold(z, task.Stamp(from), task.Stamp(to), to)
		for _, a := range c.sessions {
			a.CreatedAt, a.EndedAt, a.Phase = task.Stamp(from), task.Stamp(to), task.PhaseEnded
			f.span(a)
		}
		d := f.done()
		if got := seconds(d, "2026-11-10")[10]; got != c.want || d.Hours.Sessions != int(c.want/3600) {
			t.Errorf("%s: %d session-seconds, %d sessions; want %d", c.name, got, d.Hours.Sessions, c.want)
		}
	}
	// Overlapping and touching parts of one session join: 10:00-10:40 and
	// 10:20-11:00 are one hour, not 80 minutes.
	f := newDelegationFold(z, task.Stamp(from), task.Stamp(to), to)
	f.span(task.AttemptSpan{CreatedAt: task.Stamp(from), EndedAt: task.Stamp(from.Add(40 * time.Minute)), Phase: task.PhaseEnded, SessionID: "s"})
	f.span(task.AttemptSpan{CreatedAt: task.Stamp(from.Add(20 * time.Minute)), EndedAt: task.Stamp(to), Phase: task.PhaseEnded, SessionID: "s"})
	if got := seconds(f.done(), "2026-11-10")[10]; got != 3600 {
		t.Fatalf("overlapping parts: %d", got)
	}
}

// peerDoc is a real LinkUsage answer with the delegated work of a
// selection of one whole day in UTC, today, and its query.
func peerDoc(t *testing.T) (raw []byte, id string, wire federation.UsageQuery) {
	t.Helper()
	svc, s := open(t)
	delegate(t, svc, "me", "k")
	day := time.Now().UTC().Truncate(24 * time.Hour)
	since, until := task.Stamp(day), task.Stamp(day.AddDate(0, 0, 1))
	q := UsageQuery{Since: since, Until: until, Zone: "UTC", Days: &UsageSpan{Since: since, Until: until}, Delegation: true}
	wire = federation.UsageQuery{Since: since, Until: until, Zone: "UTC", Days: &federation.UsageSpan{Since: since, Until: until}, Delegation: true}
	raw, err := svc.LinkUsage(context.Background(), viewGrant, "1", q)
	if err != nil {
		t.Fatal(err)
	}
	if a, err := readPeerUsage(raw, machineID(t, s), wire); err != nil || a.Delegation.Tasks != 1 {
		t.Fatalf("the real answer: %+v %v", a.Delegation, err)
	}
	return raw, machineID(t, s), wire
}

// editPeer changes the delegated work of a document and reads it.
func editPeer(raw []byte, id string, wire federation.UsageQuery, edit func(d map[string]any)) error {
	var doc map[string]any
	json.Unmarshal(raw, &doc)
	edit(doc["answer"].(map[string]any)["delegation"].(map[string]any))
	b, _ := json.Marshal(doc)
	_, err := readPeerUsage(b, id, wire)
	return err
}

func TestDelegationAdmission(t *testing.T) {
	t.Parallel()
	raw, id, wire := peerDoc(t)
	day := func(d map[string]any) map[string]any { return d["days"].([]any)[0].(map[string]any) }
	hours := func(d map[string]any) map[string]any { return d["hours"].(map[string]any) }
	for name, edit := range map[string]func(d map[string]any){
		"more connected than tasks": func(d map[string]any) { d["connected"] = 2.0 },
		"a negative count":          func(d map[string]any) { hours(d)["leftOut"] = -1.0 },
		"a day out of the range": func(d map[string]any) {
			day(d)["date"] = time.Now().UTC().AddDate(0, 0, 3).Format(time.DateOnly)
		},
		"an hour over its sessions": func(d map[string]any) {
			hours(d)["sessions"] = 1.0
			hours(d)["days"].([]any)[0].(map[string]any)["seconds"].([]any)[0] = 3601.0
		},
		"no sessions and an hour": func(d map[string]any) {
			hours(d)["sessions"] = 0.0
			hours(d)["days"].([]any)[0].(map[string]any)["seconds"].([]any)[0] = 1.0
		},
		// probe TestUDReviewPeerHourBound: 94 rows for a day.
		"94 hour rows": func(d map[string]any) {
			rows := []any{}
			for i := range 94 {
				rows = append(rows, map[string]any{"date": time.Now().UTC().AddDate(0, 0, i-47).Format(time.DateOnly), "seconds": make([]any, 24)})
			}
			hours(d)["days"] = rows
		},
		"another date for the hours": func(d map[string]any) {
			hours(d)["days"].([]any)[0].(map[string]any)["date"] = "2020-01-01"
		},
	} {
		if err := editPeer(raw, id, wire, edit); !errors.Is(err, errUsageUnreadable) {
			t.Errorf("%s was read: %v", name, err)
		}
	}
	// The local read gives what the boundary takes: its sessions bound
	// its hours, also at their largest.
	if err := editPeer(raw, id, wire, func(d map[string]any) {
		hours(d)["sessions"] = 1.0
		hours(d)["days"].([]any)[0].(map[string]any)["seconds"].([]any)[0] = 3600.0
	}); err != nil {
		t.Fatalf("an hour of one full session: %v", err)
	}
}
