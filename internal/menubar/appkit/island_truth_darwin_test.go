//go:build darwin

package appkit

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/ebitengine/purego/objc"
)

// request is one approval of the daemon's: caller holds its task; end is 0
// while it waits, else its place among the ends.
type request struct {
	id, task, tool, caller string
	owner                  bool
	bond                   menubar.Bond
	by, decider            string
	end                    int
	at                     string // when it was asked
}

// query is an open question of a task's.
type query struct {
	id, task, at string
	owner        bool
}

// office is a daemon as the menu bar sees it: tasks with their approvals.
type office struct {
	tasks    []string // the ones that live
	requests []*request
	queries  []query
	unsure   map[string]bool // tasks whose work has an unknown end: the owner resolves it
	next     int
	ends     int
	window   int // how many ends a status has
}

var officeAgents = map[string]string{"alpha": "Alpha", "bravo": "Bravo"}

func (o *office) open() (out []*request) {
	for _, r := range o.requests {
		if r.end == 0 {
			out = append(out, r)
		}
	}
	return out
}

// at is the next moment that something is asked at.
func (o *office) at() string {
	o.next++
	return task.Stamp(time.Unix(int64(o.next), 0))
}

func (o *office) ask(id, tool, caller string) *request {
	at := o.at()
	r := &request{id: "ap" + strconv.Itoa(o.next), at: at, task: id, tool: tool, caller: caller, bond: menubar.BondCaller}
	o.requests = append(o.requests, r)
	return r
}

func (r *request) escalate() { r.owner, r.bond = true, menubar.BondOwner }

func (o *office) finish(r *request, bond menubar.Bond, by string) {
	if o.ends++; by == "agent" {
		r.decider = r.caller
	}
	r.end, r.bond, r.by = o.ends, bond, by
}

// status is what the daemon answers now: the ones that wait, then the newest
// ends.
func (o *office) status(complete bool) service.Status {
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "wsp_1", Name: "feature", Path: "/r/feature"}
	for h, name := range officeAgents {
		ws.Agents = append(ws.Agents, service.StatusAgent{Handle: h, RecordedName: task.RecordedName{Name: name}, Harness: "claude", Kind: "session", Status: "idle"})
	}
	for _, id := range o.tasks {
		ws.Agents = append(ws.Agents, service.StatusAgent{Handle: "x" + id, RecordedName: task.RecordedName{Name: "Exec" + id}, Harness: "codex", Kind: "executor", Status: "working", Originator: "alpha",
			Tasks: []service.StatusTask{{TaskID: id, State: "working"}}})
		if o.unsure[id] {
			t := &ws.Agents[len(ws.Agents)-1].Tasks[0]
			t.State, t.Reason, t.Unresolved = task.InputRequired, task.ReasonOwnerResolution, true
		}
	}
	st := service.Status{Complete: complete, Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{ws}}}}
	for _, r := range o.open() {
		st.Approvals = append(st.Approvals, service.StatusApproval{ID: r.id, TaskID: r.task, Tool: r.tool, OwnerOnly: r.owner, AgentAnswers: !r.owner, Caller: r.caller, CreatedAt: r.at})
	}
	for _, q := range o.queries {
		st.Questions = append(st.Questions, service.StatusQuestion{ID: q.id, TaskID: q.task, Mode: "form", Escalated: q.owner, CreatedAt: q.at})
	}
	for _, r := range o.requests {
		if r.end == 0 || r.end <= o.ends-o.window {
			continue
		}
		how := map[menubar.Bond]service.DigestRequest{
			menubar.BondAllowed: {Choice: service.RequestAllowedOnce, By: r.by}, menubar.BondRejected: {Choice: service.RequestRejected, By: r.by}, menubar.BondEnded: {End: service.EndCanceled},
		}[r.bond]
		st.EndedApprovals = append(st.EndedApprovals, service.StatusEndedApproval{ID: r.id, TaskID: r.task, DigestRequest: how, Tool: r.tool, Caller: r.caller, Decider: r.decider})
	}
	return st
}

// watcher is the menu bar's side: a status item and what its newest good read
// said.
type watcher struct {
	t     *testing.T
	n     *native
	names *harness.Registry
	known map[string]request // the newest complete read, by approval
	// waits is what the cards of that read stand for.
	waits map[string]service.TaskWait
	log   []string
	// motion is how long a play moves; late, for how long the other kind's
	// oldest play waits.
	motion time.Duration
	other  time.Time
	plays  int
	owed   int // the reports that did not play yet
	seen   map[menubar.Bond]int
	bound  map[string]bool // the bonds that showed, by approval
	// needed are the approvals whose need of the owner showed, or stood in the
	// first read that had them after a cut; asks, since when each task's card
	// owes one (demand).
	needed map[string]bool
	asks   map[string]time.Time
	asked  int                 // the needs that need plays told
	whole  bool                // the last read was whole
	asking map[string][]string // what each task needs of the owner by it
	cut    bool                // the last read was cut, or there was none
}

func newWatcher(t *testing.T) *watcher {
	w := &watcher{t: t, n: islandNative(&displays{focus: 1}), known: map[string]request{}, motion: time.Second, seen: map[menubar.Bond]int{}, bound: map[string]bool{}, needed: map[string]bool{}, asks: map[string]time.Time{}, cut: true}
	w.names, _ = harness.NewRegistry()
	w.n.played = w.n.gate()
	w.n.drawBonds = blankBonds
	return w
}

func (w *watcher) note(format string, a ...any) {
	w.log = append(w.log, fmt.Sprintf("%6.1fs ", time.Since(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)).Seconds())+fmt.Sprintf(format, a...))
}

func (w *watcher) fail(format string, a ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\n%s", fmt.Sprintf(format, a...), strings.Join(w.log[max(0, len(w.log)-60):], "\n"))
}

// read is a read of o, as the menu bar's loop takes it.
func (w *watcher) read(o *office, complete bool) {
	st := o.status(complete)
	m := menubar.Shape(w.names, st)
	was := w.known
	if complete {
		w.waits = st.TaskWaits()
		w.known = map[string]request{}
		for _, r := range o.requests {
			if r.end == 0 || r.end > o.ends-o.window {
				w.known["/"+r.id] = *r
			}
		}
	}
	if complete {
		for id, r := range w.known {
			if before, ok := was[id]; r.bond != menubar.BondOwner {
				delete(w.needed, id)
			} else if w.cut && (!ok || before.end != 0) {
				w.needed[id] = true
			}
		}
	}
	w.cut = !complete
	w.n.queue.add(time.Now(), w.n.watch.Next(m)...)
	dropped := w.n.queue.hear(time.Now(), w.n.watch.Approvals)
	w.n.queue.hearNeeds(time.Now(), w.n.watch.Needs)
	w.whole, w.asking = complete, map[string][]string{}
	for _, q := range o.queries {
		if q.owner {
			w.asking[q.task] = append(w.asking[q.task], attention.FaceQuestion)
		}
	}
	for id, unsure := range o.unsure {
		if unsure {
			w.asking[id] = append(w.asking[id], attention.FaceUncertain)
		}
	}
	w.note("read complete=%v, %d dropped", complete, dropped.Count)
}

// tick is one tick of the status item's loop; what starts must be true.
func (w *watcher) tick() {
	now, n := time.Now(), w.n
	w.demand(now)
	one := oneCard(n.play.event)
	s := n.motionStep(now)
	if s.end {
		n.play = motionPlay{}
		n.queue.ended(now)
	}
	if s.leave {
		w.note("leaves")
		n.play.until = now.Add(500 * time.Millisecond)
	}
	if i := slices.IndexFunc(n.queue.pending, func(e menubar.MotionEvent) bool { return e.Kind != menubar.MotionApproval }); i < 0 {
		w.other = time.Time{}
	} else if w.other.IsZero() {
		w.other = now
	} else if late := now.Sub(w.other); late > 4*(w.motion+bufferHold+bondDrawMost) {
		w.fail("a play of another kind waits for %v", late)
	}
	if !s.ok {
		return
	}
	if s.e.Kind != menubar.MotionApproval {
		w.other = time.Time{}
	}
	n.play.last = now.Add(w.motion)
	e := n.play.event
	w.note("%s %s %+v", s.how, e.Kind, cardFacts(e))
	if s.how == stageJoin && one != oneCard(e) {
		w.fail("a join turns one card into a row or back")
	}
	if s.e.Kind == menubar.MotionReport {
		w.owed -= s.e.Count
	}
	if e.Kind == menubar.MotionNeed {
		w.needs(s.how, e)
	}
	if e.Kind == menubar.MotionApproval {
		w.plays++
		w.isTrue(e)
	}
}

// needs: a row of needs names, as it opens, only tasks that need the owner by
// the newest read, which is whole, with what each needs.
func (w *watcher) needs(how string, e menubar.MotionEvent) {
	w.t.Helper()
	if how == stageJoin || !w.whole || len(e.Cards) != min(e.Count, menubar.MotionCards) {
		w.fail("%s of %+v, the last read whole %v", how, e, w.whole)
	}
	for _, c := range e.Cards {
		id := strings.TrimPrefix(c.Task, "/")
		if asks := w.asking[id]; !slices.Contains(asks, c.Need) {
			w.fail("card %+v, the task needs %v", c, asks)
		}
	}
	w.asked += e.Count
}

// demand: the need of the owner that a task's card stands for is shown, soon
// after the watch tells of it.
func (w *watcher) demand(now time.Time) {
	w.t.Helper()
	asks := map[string]time.Time{}
	for _, a := range w.n.watch.Approvals {
		if r := w.known[a.ID]; r.bond != menubar.BondOwner || w.waits[r.task].ID != r.id || w.needed[a.ID] {
			continue
		}
		since, ok := w.asks[a.ID]
		if !ok {
			since = now
		}
		if asks[a.ID] = since; now.Sub(since) > 6*(w.motion+bufferHold+bondDrawMost) {
			w.fail("%s needs the owner, and nothing shows it for %v", a.ID, now.Sub(since))
		}
		if !slices.ContainsFunc(w.n.queue.pending, func(e menubar.MotionEvent) bool {
			return slices.ContainsFunc(e.Cards, func(c menubar.MotionCard) bool { return c.Approval == a.ID })
		}) {
			w.fail("%s needs the owner, and no play waits for it", a.ID)
		}
	}
	w.asks = asks
}

func cardFacts(e menubar.MotionEvent) (out []string) {
	for _, c := range e.Cards {
		out = append(out, fmt.Sprintf("%s#%s %s>%s %s by=%s/%s caller=%s", c.Task, c.Approval, c.Was, c.Bond, c.Tool, c.By, c.Decider.Key, c.Caller.Key))
	}
	return out
}

// isTrue: every word of e is the newest read's, of the approval it is about.
func (w *watcher) isTrue(e menubar.MotionEvent) {
	w.t.Helper()
	key := func(h string) string {
		if officeAgents[h] == "" {
			return "" // the read does not know it
		}
		return "/" + h
	}
	count := map[menubar.Bond]int{}
	for _, c := range e.Cards {
		r, ok := w.known[c.Approval]
		if !ok || "/"+r.task != c.Task || r.bond != c.Bond || r.by != c.By || key(r.caller) != c.Caller.Key || key(r.decider) != c.Decider.Key {
			w.fail("card %+v, the newest read has %+v (%v)", c, r, ok)
		}
		mixed := false
		for _, a := range w.known {
			mixed = mixed || a.task == r.task && a.tool != r.tool
			// Nothing that matters more is hidden: a need that the watch tells of.
			if a.task == r.task && a.id == w.waits[a.task].ID && a.bond == menubar.BondOwner && r.bond != menubar.BondOwner && slices.ContainsFunc(w.n.watch.Approvals, func(x menubar.Approval) bool { return x.ID == "/"+a.id }) {
				w.fail("card %+v hides a need of the owner's: %+v", c, a)
			}
		}
		// A wait is the one that the task's card stands for: it never says that
		// the caller decides when the owner does.
		if want := map[menubar.Bond]string{menubar.BondOwner: service.WaitOwner, menubar.BondCaller: service.WaitCaller}[c.Bond]; want != "" {
			if t := w.waits[r.task]; t.For != want || t.Reason != task.ReasonApproval || t.ID != r.id {
				w.fail("card %+v waits, the task waits by %+v", c, t)
			}
		}
		if c.Tool != r.tool && (c.Tool != "" || !mixed) {
			w.fail("card %+v names the tool %q, its approval's is %q", c, c.Tool, r.tool)
		}
		if c.Was.Waits() && !w.bound[c.Approval+" "+string(c.Was)] {
			w.fail("card %+v shows a wait that the island never showed", c)
		}
		if c.Was != c.Bond && !c.Bond.Waits() && w.bound[c.Approval+" "+string(c.Bond)] {
			w.fail("the end of card %+v plays twice", c)
		}
		count[c.Bond]++
		w.seen[c.Bond]++
	}
	for _, c := range e.Cards {
		w.bound[c.Approval+" "+string(c.Bond)] = true
		if c.Bond == menubar.BondOwner {
			w.needed[c.Approval] = true
		}
	}
	wide := func(s string) float64 { return float64(len(s)) }
	text := bondLines(e, islandLayout{w: 10000}, wide, wide)
	if !oneCard(e) {
		words := text.count + " " + text.l2
		for bond, word := range map[menubar.Bond]string{menubar.BondOwner: "need", menubar.BondAllowed: "allowed", menubar.BondRejected: "rejected", menubar.BondEnded: "ended", menubar.BondCaller: "waiting"} {
			if has := strings.Contains(words, fmt.Sprintf("%d %s", count[bond], word)); has != (count[bond] > 0) {
				w.fail("%d %s, the words are %+v", count[bond], word, text)
			}
		}
		return
	}
	r := w.known[e.Cards[0].Approval]
	want := map[menubar.Bond]string{menubar.BondOwner: "Needs you · approval", menubar.BondAllowed: "Allowed", menubar.BondRejected: "Rejected", menubar.BondEnded: "No longer waits", menubar.BondCaller: "Waits for its caller"}[r.bond]
	switch {
	case r.by == "owner":
		want += " by you"
	case r.by == "agent" && officeAgents[r.decider] != "":
		want += " by " + officeAgents[r.decider]
	case r.bond == menubar.BondCaller && officeAgents[r.caller] != "":
		want = "Waits for " + officeAgents[r.caller]
	}
	if text.l2 != want || !strings.HasPrefix(text.line(), "Exec"+r.task) {
		w.fail("the words are %+v, want %q", text, want)
	}
}

// closes: with nothing new the island tells what waits and closes.
func (w *watcher) closes() {
	w.t.Helper()
	for range 600 {
		time.Sleep(100 * time.Millisecond)
		w.tick()
	}
	if w.n.play.kind != "" || len(w.n.queue.pending) > 0 || w.owed != 0 {
		w.fail("after a minute it shows %+v, waiting %+v, %d reports never played", w.n.play.event, w.n.queue.pending, w.owed)
	}
}

// Whatever order approvals are asked, claimed, escalated and answered in, with
// missed and cut reads, a daemon's restart, other plays, and drawings that are
// late or fail: each word shown was true in the newest read when its play
// started, a wait is the one that the task's card stands for, a live need of the
// owner that he has not seen is shown, a play of
// another kind never waits long, and the island closes.
func TestIslandTellsTheTruthAndCloses(t *testing.T) {
	seen, plays, asked := map[menubar.Bond]int{}, 0, 0
	for seed := range uint64(150) {
		synctest.Test(t, func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 22))
			w := newWatcher(t)
			w.motion = time.Duration(200+r.IntN(2500)) * time.Millisecond
			w.n.look.reduce = seed%2 == 0
			w.n.drawBonds = func(list []bondImage, done chan<- bondsDrawn) {
				d := bondsDrawn{images: map[string]objc.ID{}}
				for _, b := range list {
					d.images[b.key()] = 1
					if r.IntN(12) == 0 {
						d.images[b.key()] = 0
					}
				}
				wait := time.Duration(r.IntN(3)) * time.Duration(r.IntN(1500)) * time.Millisecond
				go func() { time.Sleep(wait); done <- d }()
			}
			o := &office{unsure: map[string]bool{}, tasks: []string{"1", "2", "3", "4"}, window: 2 + r.IntN(8)}
			pick := func() *request {
				if l := o.open(); len(l) > 0 {
					return l[r.IntN(len(l))]
				}
				return nil
			}
			callers := []string{"alpha", "bravo", "gone", ""}
			for range r.IntN(7) { // they wait before the first read
				o.ask(o.tasks[r.IntN(2)], "execute", "alpha")
			}
			w.read(o, true)
			for tick := 1; tick <= 1800; tick++ {
				time.Sleep(100 * time.Millisecond)
				if r.IntN(14) == 0 {
					q := pick()
					switch op := r.IntN(16); {
					case op < 4 || q == nil:
						if len(o.open()) < 8 && len(o.tasks) > 0 {
							q = o.ask(o.tasks[r.IntN(len(o.tasks))], []string{"execute", "edit", "delete"}[r.IntN(3)], callers[r.IntN(2)])
							w.note("ask %+v", *q)
						}
					case op == 4: // another agent claims the task
						to := callers[r.IntN(len(callers))]
						for _, a := range o.requests {
							if a.task == q.task {
								a.caller = to
							}
						}
						w.note("claim %s by %q", q.task, to)
					case op == 5 || op > 11:
						q.escalate()
						w.note("escalate %s", q.id)
					case op == 6:
						q.owner, q.bond = false, menubar.BondCaller
						w.note("back %s", q.id)
					case op < 10:
						bond := []menubar.Bond{menubar.BondAllowed, menubar.BondRejected}[r.IntN(2)]
						by := []string{"agent", "owner"}[r.IntN(2)]
						if q.owner {
							by = "owner"
						}
						if bond == menubar.BondRejected && r.IntN(4) == 0 {
							by = "" // a policy's
						}
						o.finish(q, bond, by)
						w.note("%s %s by %q", bond, q.id, by)
					case op == 10: // its task is canceled
						if len(o.tasks) > 2 {
							for _, a := range o.open() {
								if a.task == q.task {
									o.finish(a, menubar.BondEnded, "")
								}
							}
							o.tasks = slices.DeleteFunc(o.tasks, func(s string) bool { return s == q.task })
							w.note("cancel task %s", q.task)
							break
						}
						fallthrough
					default: // the daemon starts again: nobody answers what waited
						for _, a := range o.open() {
							o.finish(a, menubar.BondEnded, "")
						}
						w.note("restart")
					}
				}
				if r.IntN(25) == 0 && len(o.tasks) > 0 {
					// A question comes or is answered, or a task's work has an
					// unknown end or is resolved.
					id := o.tasks[r.IntN(len(o.tasks))]
					switch i := slices.IndexFunc(o.queries, func(q query) bool { return q.task == id }); {
					case i >= 0:
						o.queries = slices.Delete(o.queries, i, i+1)
						w.note("task %s: its question is answered", id)
					case r.IntN(4) == 0 || o.unsure[id]:
						o.unsure[id] = !o.unsure[id]
						w.note("task %s: unknown end %v", id, o.unsure[id])
					default:
						at := o.at()
						o.queries = append(o.queries, query{"q" + strconv.Itoa(o.next), id, at, r.IntN(3) > 0})
						w.note("%+v", o.queries[len(o.queries)-1])
					}
				}
				if r.IntN(80) == 0 {
					w.n.queue.add(time.Now(), cardsOf(menubar.MotionReport, "/r"+strconv.Itoa(tick)))
					w.owed++
					w.note("a report")
				}
				if tick%50 == 0 && r.IntN(9) > 0 { // else the read is missed
					w.read(o, r.IntN(12) > 0)
				}
				w.tick()
			}
			w.closes()
			plays += w.plays
			asked += w.asked
			for b, n := range w.seen {
				seen[b] += n
			}
		})
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
	for _, b := range menubar.BondOrder {
		if seen[b] < 20 {
			t.Errorf("only %d cards %s in %d plays: the orders do not cover it", seen[b], b, plays)
		}
	}
	if asked < 100 {
		t.Errorf("only %d questions and unknown ends played", asked)
	}
	t.Logf("%d plays, cards %v", plays, seen)
}
