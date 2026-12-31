package schedule

import (
	"strings"
	"testing"
	"time"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skip("zone data missing:", err)
	}
	return loc
}

func spec(t *testing.T, c Cadence, zone string, start time.Time) Spec {
	t.Helper()
	s, err := New(c, zone, start, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func at(t *testing.T, loc *time.Location, text string) time.Time {
	t.Helper()
	v, err := time.ParseInLocation("2006-01-02 15:04", text, loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCronSubset(t *testing.T) {
	utc := time.UTC
	start := at(t, utc, "2026-10-26 08:30") // a Monday
	cases := []struct {
		expr string
		want []string
	}{
		{"0 9 * * 1-5", []string{"2026-10-26 09:00", "2026-10-27 09:00", "2026-10-28 09:00"}},
		{"*/20 9 * * *", []string{"2026-10-26 09:00", "2026-10-26 09:20", "2026-10-26 09:40", "2026-10-27 09:00"}},
		{"0 9,17 * * *", []string{"2026-10-26 09:00", "2026-10-26 17:00", "2026-10-27 09:00"}},
		{"5-7 10 * * *", []string{"2026-10-26 10:05", "2026-10-26 10:06", "2026-10-26 10:07"}},
		// Both day fields set: the 1st of the month OR a Sunday.
		{"0 0 1 * 0", []string{"2026-11-01 00:00", "2026-11-08 00:00", "2026-11-15 00:00"}},
		{"0 0 * * 7", []string{"2026-11-01 00:00", "2026-11-08 00:00"}},
		{"30 8 26 10 *", []string{"2027-10-26 08:30"}},
	}
	for _, c := range cases {
		s := spec(t, Cadence{Cron: c.expr}, "UTC", start)
		cur := start
		for _, w := range c.want {
			next, ok := s.Next(cur)
			if !ok || !next.Equal(at(t, utc, w)) {
				t.Fatalf("%s after %s = %v %v, want %s", c.expr, cur, next, ok, w)
			}
			cur = next
		}
	}
	for _, bad := range []string{"0 9 * *", "0 9 * * MON", "0 9 L * *", "0 9 ? * *", "60 9 * * *", "0 9 * * 1W", "*/0 * * * *", "5-2 * * * *"} {
		if _, err := New(Cadence{Cron: bad}, "UTC", start, time.Time{}); err == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
	if w := spec(t, Cadence{Cron: "*/3 * * * *"}, "UTC", start).Warning(); w == "" {
		t.Fatal("no warning for minutes 3 apart")
	}
	if w := spec(t, Cadence{Cron: "0,30 * * * *"}, "UTC", start).Warning(); w != "" {
		t.Fatal("warning for minutes 30 apart:", w)
	}
}

func TestEveryIsAnchored(t *testing.T) {
	start := time.Date(2026, 10, 26, 9, 0, 7, 0, time.UTC)
	s := spec(t, Cadence{Every: time.Hour}, "UTC", start)
	first, ok := s.First()
	if !ok || !first.Equal(start.Add(time.Hour)) {
		t.Fatal("first", first)
	}
	next, _ := s.Next(start.Add(5*time.Hour + 59*time.Minute + 3*time.Second))
	if !next.Equal(start.Add(6 * time.Hour)) {
		t.Fatal("drifted:", next)
	}
	next, _ = s.Next(start.Add(6 * time.Hour))
	if !next.Equal(start.Add(7 * time.Hour)) {
		t.Fatal("not strictly after:", next)
	}
	if _, err := New(Cadence{Every: 4 * time.Minute}, "UTC", start, time.Time{}); err == nil {
		t.Fatal("--every under the minimum was accepted")
	}
	// Passed walks no dues one by one: a year of 5-minute dues folds.
	s = spec(t, Cadence{Every: 5 * time.Minute}, "UTC", start)
	latest, older, of, ol, ok := s.Passed(start.Add(5*time.Minute), start.Add(365*24*time.Hour+time.Minute))
	if !ok || !latest.Equal(start.Add(365*24*time.Hour)) || older != 365*24*12-1 || !of.Equal(start.Add(5*time.Minute)) || !ol.Equal(latest.Add(-5*time.Minute)) {
		t.Fatal(latest, older, of, ol)
	}
}

func TestDSTGapAndRepeat(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	s := spec(t, Cadence{Cron: "30 2 * * *"}, "Europe/Berlin", at(t, berlin, "2026-03-28 03:00"))
	next, _ := s.Next(at(t, berlin, "2026-03-28 03:00"))
	if want := at(t, berlin, "2026-03-30 02:30"); !next.Equal(want) {
		t.Fatalf("spring gap: %v, want %v (29 March has no 02:30)", next.In(berlin), want)
	}
	// 25 October 2026: 02:30 occurs at +02:00 then at +01:00.
	s = spec(t, Cadence{Cron: "30 2 * * *"}, "Europe/Berlin", at(t, berlin, "2026-10-24 12:00"))
	first, _ := s.Next(at(t, berlin, "2026-10-24 12:00"))
	if want := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC); !first.Equal(want) {
		t.Fatalf("autumn: %v, want the first instant %v", first, want)
	}
	second, _ := s.Next(first)
	if want := at(t, berlin, "2026-10-26 02:30"); !second.Equal(want) {
		t.Fatalf("autumn repeat fired again: %v, want %v", second.In(berlin), want)
	}
	// An hourly cron runs the repeated 02:00 once: 00:00Z is 02:00 CEST,
	// 01:00Z (02:00 CET again) does not run, 02:00Z is 03:00 CET.
	s = spec(t, Cadence{Cron: "0 * * * *"}, "Europe/Berlin", time.Date(2026, 10, 24, 23, 30, 0, 0, time.UTC))
	var got []string
	cur := time.Date(2026, 10, 24, 23, 30, 0, 0, time.UTC)
	for range 4 {
		cur, _ = s.Next(cur)
		got = append(got, cur.Format("15:04Z"))
	}
	if strings.Join(got, " ") != "00:00Z 02:00Z 03:00Z 04:00Z" {
		t.Fatal("autumn hourly:", got)
	}
}

func TestOffsetFreeTimeInZone(t *testing.T) {
	berlin := mustZone(t, "Europe/Berlin")
	_, err := ParseTime("2026-03-29T02:30", berlin)
	if err == nil || err.Error() != "02:30 does not exist on 2026-03-29 in Europe/Berlin. Give the time with an offset." {
		t.Fatal(err)
	}
	if _, err := ParseTime("2026-10-25 02:30", berlin); err == nil || !strings.Contains(err.Error(), "occurs twice") {
		t.Fatal(err)
	}
	v, err := ParseTime("2026-10-25T02:30:00+01:00", berlin)
	if err != nil || !v.Equal(time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC)) {
		t.Fatal(v, err)
	}
	v, err = ParseTime("2026-10-27 09:00", berlin)
	if err != nil || !v.Equal(time.Date(2026, 10, 27, 8, 0, 0, 0, time.UTC)) {
		t.Fatal(v, err)
	}
	if _, err := ParseTime("tomorrow", berlin); err == nil {
		t.Fatal("a word was read as a time")
	}
}

func TestGraceDefaults(t *testing.T) {
	utc := time.UTC
	start := at(t, utc, "2026-10-26 08:00") // Monday
	hourly := spec(t, Cadence{Cron: "0 * * * *"}, "UTC", start)
	if g := hourly.Grace(at(t, utc, "2026-10-26 09:00"), nil); g != 30*time.Minute {
		t.Fatal("hourly", g)
	}
	twice := spec(t, Cadence{Cron: "0 9,17 * * 1-5"}, "UTC", start)
	for _, c := range []struct {
		due  string
		want time.Duration
	}{{"2026-10-26 09:00", 4 * time.Hour}, {"2026-10-26 17:00", 8 * time.Hour}, {"2026-10-30 17:00", 12 * time.Hour}} {
		if g := twice.Grace(at(t, utc, c.due), nil); g != c.want {
			t.Fatalf("%s: %v, want %v", c.due, g, c.want)
		}
	}
	once := spec(t, Cadence{At: at(t, utc, "2026-10-27 09:00")}, "UTC", start)
	if g := once.Grace(once.Cadence.At, nil); g != MaxGrace {
		t.Fatal("once", g)
	}
	until, err := New(Cadence{Every: time.Hour}, "UTC", start, at(t, utc, "2026-10-26 11:30"))
	if err != nil {
		t.Fatal(err)
	}
	if g := until.Grace(at(t, utc, "2026-10-26 10:00"), nil); g != 30*time.Minute {
		t.Fatal("before the last", g)
	}
	if g := until.Grace(at(t, utc, "2026-10-26 11:00"), nil); g != MaxGrace {
		t.Fatal("last before until", g)
	}
	fixed := 10 * time.Minute
	if g := hourly.Grace(at(t, utc, "2026-10-26 09:00"), &fixed); g != fixed {
		t.Fatal("fixed", g)
	}
}

func TestGraceZeroKeepsTolerance(t *testing.T) {
	start := time.Date(2026, 10, 26, 8, 0, 0, 0, time.UTC)
	s := spec(t, Cadence{Every: time.Hour}, "UTC", start)
	zero := time.Duration(0)
	due := start.Add(time.Hour)
	if s.Late(due, due.Add(119*time.Second), &zero) {
		t.Fatal("late within the tolerance")
	}
	if !s.Late(due, due.Add(121*time.Second), &zero) {
		t.Fatal("not late past the tolerance")
	}
	if s.Late(due, due.Add(31*time.Minute), nil) {
		t.Fatal("hourly grace plus tolerance is 32 min")
	}
}

func TestFirstDueAfterStart(t *testing.T) {
	start := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	if f, _ := spec(t, Cadence{Cron: "0 9 * * *"}, "UTC", start).First(); !f.Equal(start.AddDate(0, 0, 1)) {
		t.Fatal("cron at the start itself is not after it:", f)
	}
	once := start.Add(time.Minute)
	if f, ok := spec(t, Cadence{At: once}, "UTC", start).First(); !ok || !f.Equal(once) {
		t.Fatal(f, ok)
	}
	s, _ := New(Cadence{Every: time.Hour}, "UTC", start, start.Add(time.Hour))
	if _, ok := s.First(); ok {
		t.Fatal("a due at the cutoff was given")
	}
	// A one-shot has the start's lower bound too, as Next has.
	for _, at := range []time.Time{start.Add(-time.Minute), start} {
		s := spec(t, Cadence{At: at}, "UTC", start)
		if f, ok := s.First(); ok {
			t.Fatal("a one-shot at or before its start was given:", f)
		}
		if f, ok := s.Next(at.Add(-time.Hour)); ok {
			t.Fatal(f)
		}
	}
}

// The leap-day counterexample: no due in a year's scan, then two dues
// three minutes apart on 2028-02-29.
func TestLeapDayDues(t *testing.T) {
	start := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	s := spec(t, Cadence{Cron: "0,3 9 29 2 *"}, "UTC", start)
	a, ok := s.First()
	b, _ := s.Next(a)
	if !ok || !a.Equal(time.Date(2028, 2, 29, 9, 0, 0, 0, time.UTC)) || b.Sub(a) != 3*time.Minute {
		t.Fatal(a, b)
	}
	if s.Warning() == "" {
		t.Fatal("no warning")
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"1h": time.Hour, "90m": 90 * time.Minute, "2d": 48 * time.Hour, "0": 0} {
		if d, err := ParseDuration(in); err != nil || d != want {
			t.Fatal(in, d, err)
		}
	}
	for _, bad := range []string{"", "x", "-1h", "1.5d"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Fatal(bad)
		}
	}
	if words(90*time.Minute) != "1h30m" || words(10*time.Minute) != "10m" || words(48*time.Hour) != "2d" {
		t.Fatal(words(90*time.Minute), words(10*time.Minute))
	}
}

// The examples of the brief read as given.
func TestCronWords(t *testing.T) {
	mustZone(t, "Asia/Shanghai")
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	s := spec(t, Cadence{Cron: "0 10 * * 5"}, "Asia/Shanghai", start)
	if got := s.Describe(); got != "cron 0 10 * * 5 (Asia/Shanghai): Fridays at 10:00" {
		t.Fatalf("Describe = %q", got)
	}
	for _, c := range []struct{ expr, want string }{
		{"0 10 * * 5", "Fridays at 10:00"},
		{"0 9,13,18 * * *", "daily at 09:00, 13:00 and 18:00"},
		{"0 10 * * 1,3,5", "Mon, Wed and Fri at 10:00"},
		{"*/30 9-18 * * 1-5", "every 30 min, 09:00-18:59, Mon-Fri"},
		{"30 8 * * *", "daily at 08:30"},
		{"0,30 9 * * *", "daily at 09:00 and 09:30"},
		{"* * * * *", "every minute"},
		{"*/15 * * * *", "every 15 min"},
		{"*/30 * * * 1,3,5", "every 30 min, Mon, Wed and Fri"},
		{"0-59/5 9 * * *", "every 5 min, 09:00-09:59"},
		{"15 * * * *", "hourly at :15"},
		{"0 9-17 * * 1-5", "hourly at :00, 09:00-17:59, Mon-Fri"},
		{"0 */2 * * *", "every 2 h at :00"},
		{"0 */12 * * *", "daily at 00:00 and 12:00"},
		{"0 10 * * 6,0", "Sat and Sun at 10:00"},
		{"0 10 * * 7", "Sundays at 10:00"},
		{"0 10 * * 1-3,5", "Mon-Wed and Fri at 10:00"},
		{"0 10 * * 0-6", "daily at 10:00"},
		{"0 9 1 * *", "monthly on day 1 at 09:00"},
		{"0 9 1,15 * *", "monthly on days 1 and 15 at 09:00"},
		{"0 9 1-7 * *", "monthly on days 1-7 at 09:00"},
		{"0 9 1 * 1", "on day 1 or Mondays at 09:00"},
		{"0 9 1-7 * 1-5", "on days 1-7 or Mon-Fri at 09:00"},
		{"0 9 1-31 * 1", "daily at 09:00"},
		{"0 9 25 12 *", "yearly on Dec 25 at 09:00"},
	} {
		s := spec(t, Cadence{Cron: c.expr}, "UTC", start)
		if got, want := s.Describe(), "cron "+c.expr+" (UTC): "+c.want; got != want {
			t.Errorf("%s: Describe = %q, want %q", c.expr, got, want)
		}
	}
}

func TestCronWordsCut(t *testing.T) {
	start := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	for _, expr := range []string{
		"0 9 1 1,4,7,10 *",           // day of month with a month list
		"0 9 * 6-8 1-5",              // a month range with weekdays
		"0 9 1,15 * 1,3",             // both day fields with lists
		"5/15 * * * *",               // a step that does not start at zero
		"*/7 * * * *",                // a step that does not divide the hour
		"0,10,45 9-17 * * *",         // irregular minutes
		"0 9-11,14-17 * * *",         // an hour window with a gap
		"0 9-17/2 * * *",             // an hour step in a window
		"0 9,12,15,18 * * 1,2,4,5,0", // over maxWords
		"0 9 */2 * *",                // sixteen days of the month
	} {
		s := spec(t, Cadence{Cron: expr}, "UTC", start)
		if got, want := s.Describe(), "cron "+expr+" (UTC)"; got != want {
			t.Errorf("%s: Describe = %q, want the expression alone", expr, got)
		}
	}
}
