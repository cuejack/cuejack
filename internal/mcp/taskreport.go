package mcp

import (
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/service"
)

// ReportShownMax bounds the report that a task read shows without
// wholeReport: the JSON of the report, measured with the wire's encoder.
// A worker's report and most reviews fit whole.
const ReportShownMax = 4 << 10

// minReportText is the shortest a cut keeps each text of a report before
// it leaves out list items.
const minReportText = 80

// reportNext is the one way to read a report that a task read cut.
const reportNext = "Call task with wholeReport true for the whole report."

// reportCut says that a task read shows less than the whole report, how
// much less, and how to read the rest.
type reportCut struct {
	// Bytes is the size of the whole report's JSON.
	Bytes int `json:"bytes"`
	// ShownAt is the time an earlier read of this connection showed the
	// same report: this read shows only its state and summary line.
	ShownAt string `json:"shownAt,omitempty"`
	// Left counts, per field, the list items that this read leaves out.
	Left map[string]int `json:"left,omitempty"`
	// TextMax is set when texts longer than this many bytes are cut;
	// each cut text ends in "…".
	TextMax int    `json:"textMax,omitempty"`
	Next    string `json:"next"`
}

// reportSize is the size of r's JSON, as the wire encodes it.
func reportSize(r service.Report) int {
	b, err := json.Marshal(r)
	if err != nil {
		return 0
	}
	return len(b)
}

// cutReport fits r into limit bytes of JSON. It leaves out, in order, the
// lists an originator reads least (toolFeedback, commits, checks), then
// cuts every text, the run and notRun items included, to the longest
// length that fits, at least minReportText. Then it trims the lists run,
// questions, findings and notRun from their ends, one item from each in
// that order per round, then the files (whole entries), down to each
// list's first item (its floor); only then do the floor items go, in the
// same order, the files last of all. So
// the first finding and the first evidence items (run, notRun) stay
// while any other item can go. The typed state (outcome, verdict, head,
// branch) stays. The cut counts what it left out.
func cutReport(r service.Report, limit int) (service.Report, *reportCut) {
	whole := reportSize(r)
	if whole <= limit {
		return r, nil
	}
	c := &reportCut{Bytes: whole, Left: map[string]int{}, Next: reportNext}
	if r.Files != nil {
		fl := *r.Files
		fl.Items = slices.Clone(fl.Items)
		r.Files = &fl
	}
	drops := []struct {
		name string
		n    func() int
		drop func()
	}{
		{"toolFeedback", func() int { return len(r.ToolFeedback) }, func() { r.ToolFeedback = nil }},
		{"commits", func() int { return len(r.Commits) }, func() { r.Commits = []string{} }},
		{"checks", func() int { return len(r.Checks) }, func() { r.Checks = []string{} }},
	}
	for _, d := range drops {
		if n := d.n(); n > 0 {
			c.Left[d.name] = n
			d.drop()
			if reportSize(r) <= limit {
				return r, c
			}
		}
	}
	longest := 0
	eachText(&r, func(s *string) { longest = max(longest, len(*s)) })
	// clipped is r with each text cut to n bytes, on copies of its lists.
	clipped := func(n int) service.Report {
		v := r
		v.Findings, v.NotRun, v.Questions, v.Run = slices.Clone(r.Findings), slices.Clone(r.NotRun), slices.Clone(r.Questions), slices.Clone(r.Run)
		eachText(&v, func(s *string) { *s = clipText(*s, n) })
		return v
	}
	if reportSize(clipped(minReportText)) <= limit {
		// clipped(minReportText) fits and clipped(longest) does not.
		lo, hi := minReportText, longest
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if reportSize(clipped(mid)) <= limit {
				lo = mid
			} else {
				hi = mid
			}
		}
		c.TextMax = lo
		return clipped(lo), c
	}
	if longest > minReportText {
		c.TextMax = minReportText
	}
	r = clipped(minReportText)
	// pop leaves out the last item of a list and returns its JSON size
	// with its comma; size tracks the report's size without encoding the
	// whole again for each item.
	lists := []struct {
		name string
		n    func() int
		pop  func() int
	}{
		{"run", func() int { return len(r.Run) }, func() int { return popLast(&r.Run) }},
		{"questions", func() int { return len(r.Questions) }, func() int { return popLast(&r.Questions) }},
		{"findings", func() int { return len(r.Findings) }, func() int { return popLast(&r.Findings) }},
		{"notRun", func() int { return len(r.NotRun) }, func() int { return popLast(&r.NotRun) }},
		{"files", func() int { return fileCount(r) }, func() int { return popLast(&r.Files.Items) }},
	}
	size := reportSize(r)
	// Rounds down to the floors (floor 1), then the floors (floor 0).
	for _, floor := range []int{1, 0} {
		for popped := true; popped; {
			popped = false
			for _, l := range lists {
				if size <= limit {
					return r, c
				}
				if l.n() > floor {
					size -= l.pop()
					if l.n() == 0 {
						size = reportSize(r) // an empty list may leave the JSON
					}
					c.Left[l.name]++
					popped = true
				}
			}
		}
	}
	return r, c
}

func fileCount(r service.Report) int {
	if r.Files == nil {
		return 0
	}
	return len(r.Files.Items)
}

// popLast leaves out the last item of *list and returns its JSON size
// with the comma before it.
func popLast[T any](list *[]T) int {
	l := *list
	b, _ := json.Marshal(l[len(l)-1])
	*list = l[:len(l)-1]
	return len(b) + 1
}

// eachText calls f with each free text of r that a cut may shorten.
func eachText(r *service.Report, f func(*string)) {
	f(&r.Summary)
	for i := range r.Questions {
		f(&r.Questions[i])
	}
	for i := range r.Findings {
		x := &r.Findings[i]
		f(&x.Location)
		f(&x.Scenario)
		f(&x.Evidence)
		f(&x.Cause)
		f(&x.Fix)
	}
	for i := range r.Run {
		f(&r.Run[i])
	}
	for i := range r.NotRun {
		f(&r.NotRun[i].Check)
		f(&r.NotRun[i].Reason)
	}
}

// repeatReport is r for a read that repeats it: its state, the summary's
// first line and no lists, its files too; the cut counts the lists left
// out.
func repeatReport(r service.Report, shownAt time.Time) (service.Report, *reportCut) {
	c := &reportCut{Bytes: reportSize(r), ShownAt: shownAt.UTC().Format(time.RFC3339), Left: map[string]int{}, Next: reportNext}
	for name, n := range map[string]int{"commits": len(r.Commits), "checks": len(r.Checks), "questions": len(r.Questions),
		"findings": len(r.Findings), "run": len(r.Run), "notRun": len(r.NotRun), "toolFeedback": len(r.ToolFeedback), "files": fileCount(r)} {
		if n > 0 {
			c.Left[name] = n
		}
	}
	if len(c.Left) == 0 {
		c.Left = nil
	}
	out := r
	out.Summary = delivery.OneLine(r.Summary)
	out.Commits, out.Checks, out.Questions = []string{}, []string{}, []string{}
	out.Findings, out.Run, out.NotRun, out.ToolFeedback, out.Files = nil, nil, nil, nil, nil
	return out, c
}

// shownReports remembers, for one server (a relayed connection), the report
// each caller last saw of each task, so a repeated read does not show it
// whole again. It forgets the oldest entry beyond maxShownReports; a
// forgotten one only shows once more.
type shownReports struct {
	mu    sync.Mutex
	seen  map[shownKey]shownReport
	order []shownKey
}

type shownKey struct{ who, taskID string }

// shownReport identifies a report (its attempt and time) and when this
// server showed it.
type shownReport struct {
	attemptID, createdAt string
	at                   time.Time
}

const maxShownReports = 512

func newShownReports() *shownReports {
	return &shownReports{seen: map[shownKey]shownReport{}}
}

// show returns the report a read shows of taskID to who, and its cut:
// whole asks for all of it; a report this server showed to who before
// shows as a repeat; else it is cut to ReportShownMax. It records the
// report as shown.
func (s *shownReports) show(who, taskID string, r service.Report, whole bool, now time.Time) (service.Report, *reportCut) {
	k := shownKey{who, taskID}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, ok := s.seen[k]
	if !ok {
		if len(s.order) >= maxShownReports {
			delete(s.seen, s.order[0])
			s.order = s.order[1:]
		}
		s.order = append(s.order, k)
	}
	s.seen[k] = shownReport{attemptID: r.AttemptID, createdAt: r.CreatedAt, at: now}
	switch {
	case whole:
		return r, nil
	case ok && before.attemptID == r.AttemptID && before.createdAt == r.CreatedAt:
		// The earlier time stays: it is when the caller saw it.
		s.seen[k] = before
		return repeatReport(r, before.at)
	}
	return cutReport(r, ReportShownMax)
}
