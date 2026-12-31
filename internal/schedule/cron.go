package schedule

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// cron is a parsed five-field expression of the subset Cuejack takes:
// minute, hour, day of month, month, day of week; each field `*`, a value,
// a range, a step of either, or a list of these. No names, `L`, `W` or `?`.
type cron struct {
	minutes, hours, days, months, weekdays []int
	// anyDay and anyWeekday: the field was `*`. When both day fields are
	// set (neither `*`), a day matches either (the vixie OR).
	anyDay, anyWeekday bool
}

var cronFields = []struct {
	name     string
	min, max int
}{{"minute", 0, 59}, {"hour", 0, 23}, {"day of month", 1, 31}, {"month", 1, 12}, {"day of week", 0, 7}}

func parseCron(expr string) (*cron, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("a cron expression has five fields (minute hour day-of-month month day-of-week); %q has %d", expr, len(fields))
	}
	var sets [5][]int
	for i, f := range fields {
		set, err := parseField(f, cronFields[i].min, cronFields[i].max)
		if err != nil {
			return nil, fmt.Errorf("cron %s field %q: %w", cronFields[i].name, f, err)
		}
		sets[i] = set
	}
	// Day of week 7 is Sunday, as 0.
	weekdays := sets[4]
	if slices.Contains(weekdays, 7) {
		weekdays = slices.DeleteFunc(slices.Clone(weekdays), func(d int) bool { return d == 7 })
		if !slices.Contains(weekdays, 0) {
			weekdays = append([]int{0}, weekdays...)
		}
	}
	return &cron{minutes: sets[0], hours: sets[1], days: sets[2], months: sets[3], weekdays: weekdays,
		anyDay: fields[2] == "*", anyWeekday: fields[4] == "*"}, nil
}

// parseField returns the sorted values a field names.
func parseField(f string, lo, hi int) ([]int, error) {
	seen := map[int]bool{}
	for _, part := range strings.Split(f, ",") {
		base, stepText, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("the step %q is not a whole number of at least 1", stepText)
			}
			step = n
		}
		from, to := lo, hi
		switch {
		case base == "*":
		case strings.Contains(base, "-"):
			a, b, _ := strings.Cut(base, "-")
			x, err1 := value(a, lo, hi)
			y, err2 := value(b, lo, hi)
			if err1 != nil || err2 != nil || x > y {
				return nil, fmt.Errorf("the range %q is not two values from %d to %d in order", base, lo, hi)
			}
			from, to = x, y
		default:
			x, err := value(base, lo, hi)
			if err != nil {
				return nil, err
			}
			from, to = x, x
			if stepped {
				to = hi // a value with a step runs to the end, as in vixie cron
			}
		}
		for v := from; v <= to; v += step {
			seen[v] = true
		}
	}
	out := make([]int, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	slices.Sort(out)
	return out, nil
}

func value(s string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%q is not a value from %d to %d (names, L, W and ? are not supported)", s, lo, hi)
	}
	return n, nil
}

// dayMatches reports whether the day of month, month and weekday match.
func (c *cron) dayMatches(day, month, weekday int) bool {
	if !slices.Contains(c.months, month) {
		return false
	}
	d, w := slices.Contains(c.days, day), slices.Contains(c.weekdays, weekday)
	switch {
	case c.anyDay && c.anyWeekday:
		return true
	case c.anyDay:
		return w
	case c.anyWeekday:
		return d
	}
	return d || w
}

// closeMinutes reports whether two minute values of the expression are
// less than MinGap apart within an hour, or across the hour when every
// hour runs (a warning only).
func (c *cron) closeMinutes() bool {
	m := c.minutes
	for i := 1; i < len(m); i++ {
		if m[i]-m[i-1] < int(MinGap.Minutes()) {
			return true
		}
	}
	if len(m) > 1 && len(c.hours) == 24 && m[0]+60-m[len(m)-1] < int(MinGap.Minutes()) {
		return true
	}
	return false
}

// maxWords bounds the words of a cron expression; a longer phrase is cut.
const maxWords = 48

var (
	dayShort = []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	dayLong  = []string{"Sundays", "Mondays", "Tuesdays", "Wednesdays", "Thursdays", "Fridays", "Saturdays"}
	monthAbb = []string{"", "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}
)

// words is the expression in short English, or false when
// no short exact phrase exists.
func (c *cron) words() (string, bool) {
	days, ok := c.dayWords()
	if !ok {
		return "", false
	}
	var w string
	if len(c.minutes)*len(c.hours) <= 4 {
		var times []string
		for _, h := range c.hours {
			for _, m := range c.minutes {
				times = append(times, fmt.Sprintf("%02d:%02d", h, m))
			}
		}
		w = days + " at " + join(times)
	} else {
		w, ok = c.repeatWords()
		if !ok {
			return "", false
		}
		if days != "daily" {
			w += ", " + days
		}
	}
	return w, len(w) <= maxWords
}

// repeatWords is a cadence of more than four times a day: a minute
// pattern in an hour window, or one minute every n hours.
func (c *cron) repeatWords() (string, bool) {
	m, h := c.minutes, c.hours
	if n, ok := step(h, 24); ok && n > 1 && len(m) == 1 {
		return fmt.Sprintf("every %d h at :%02d", n, m[0]), true
	}
	var w string
	switch n, ok := step(m, 60); {
	case len(m) == 1:
		w = fmt.Sprintf("hourly at :%02d", m[0])
	case ok && n == 1:
		w = "every minute"
	case ok:
		w = fmt.Sprintf("every %d min", n)
	default:
		return "", false
	}
	if len(h) == 24 {
		return w, true
	}
	if h[len(h)-1]-h[0] != len(h)-1 {
		return "", false
	}
	return fmt.Sprintf("%s, %02d:00-%02d:59", w, h[0], h[len(h)-1]), true
}

// step returns n when the values are 0, n, 2n... and n divides the period,
// so the gap is the same across the period's end.
func step(v []int, period int) (int, bool) {
	if len(v) < 2 || v[0] != 0 {
		return 0, false
	}
	n := v[1]
	if period%n != 0 || len(v) != period/n {
		return 0, false
	}
	for i, x := range v {
		if x != i*n {
			return 0, false
		}
	}
	return n, true
}

// dayWords is the days the expression runs on: "daily", weekdays, days of
// the month, either of both (the vixie OR) or one day a year.
func (c *cron) dayWords() (string, bool) {
	allDays, allWeekdays := len(c.days) == 31, len(c.weekdays) == 7
	if len(c.months) != 12 {
		// Only one day of one month is short; month lists are cut.
		if len(c.months) == 1 && len(c.days) == 1 && c.anyWeekday {
			return fmt.Sprintf("yearly on %s %d", monthAbb[c.months[0]], c.days[0]), true
		}
		return "", false
	}
	switch {
	case c.anyDay && c.anyWeekday, c.anyDay && allWeekdays, c.anyWeekday && allDays,
		!c.anyDay && !c.anyWeekday && (allDays || allWeekdays):
		return "daily", true
	case c.anyDay:
		return weekdayWords(c.weekdays), true
	case c.anyWeekday:
		return "monthly on " + dayOfMonthWords(c.days), true
	}
	// Both day fields set: a day matches either. Only one value or one
	// range on each side reads clearly.
	if len(runs(c.days)) != 1 || len(runs(weekdayOrder(c.weekdays))) != 1 {
		return "", false
	}
	return "on " + dayOfMonthWords(c.days) + " or " + weekdayWords(c.weekdays), true
}

func dayOfMonthWords(d []int) string {
	if len(d) == 1 {
		return "day " + strconv.Itoa(d[0])
	}
	return "days " + join(runWords(d, strconv.Itoa))
}

// weekdayWords is "Fridays" for one day, else short names in runs from
// Monday: "Mon-Fri", "Mon, Wed and Fri", "Sat and Sun".
func weekdayWords(w []int) string {
	if len(w) == 1 {
		return dayLong[w[0]]
	}
	return join(runWords(weekdayOrder(w), func(d int) string { return dayShort[d%7] }))
}

// weekdayOrder puts Sunday last (as 7), so a week reads from Monday.
func weekdayOrder(w []int) []int {
	out := make([]int, len(w))
	for i, d := range w {
		if d == 0 {
			d = 7
		}
		out[i] = d
	}
	slices.Sort(out)
	return out
}

// runs splits sorted values into runs of consecutive values.
func runs(v []int) [][]int {
	var out [][]int
	for i, x := range v {
		if i > 0 && x == v[i-1]+1 {
			out[len(out)-1] = append(out[len(out)-1], x)
			continue
		}
		out = append(out, []int{x})
	}
	return out
}

// runWords names each run of three or more as "a-b", shorter runs value by value.
func runWords(v []int, name func(int) string) []string {
	var out []string
	for _, r := range runs(v) {
		if len(r) >= 3 {
			out = append(out, name(r[0])+"-"+name(r[len(r)-1]))
			continue
		}
		for _, x := range r {
			out = append(out, name(x))
		}
	}
	return out
}

// join is "a", "a and b", "a, b and c".
func join(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
