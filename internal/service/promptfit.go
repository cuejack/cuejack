package service

import (
	"bytes"
	"cmp"
	"slices"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Bounded answers carry open prompts as room allows. Each answer with a byte
// bound is built to fit it, measured with its wire's own encoder on the answer
// itself.

// PromptSlot is one session's prompts in an answer, oldest first, and its
// count of open prompts the answer does not show.
type PromptSlot struct {
	Prompts  *[]harness.Prompt
	NotShown *int
}

// promptSlotRoom is what a session's first prompt adds to an answer
// beside the prompt itself: the key and brackets of its list.
const promptSlotRoom = len(`,"prompts":[]`) + 4

// FitPrompts leaves in the slots the prompts that fit bound, as size
// measures the whole answer, and counts the others in NotShown. When all
// fit, nothing changes. Else prompts are kept in this order while the
// answer fits: each session's oldest open prompt, oldest first; then
// each session's second; and so on. The oldest prompts have waited
// longest, and every waiting session gets one before any session gets a
// second. A prompt that does not fit is skipped and a later one may
// still fit. Each slot keeps its prompts oldest first. It reports
// whether the answer fits, which it does not only when it is over bound
// with no prompt at all.
func FitPrompts(slots []PromptSlot, size func() int, bound int) bool {
	fs := make([]fitSlot[harness.Prompt], len(slots))
	for i, s := range slots {
		fs[i] = fitSlot[harness.Prompt]{Items: s.Prompts, NotShown: s.NotShown}
	}
	return fitSlots(fs, func(a, b harness.Prompt) int { return a.Created.Compare(b.Created) }, promptSlotRoom, size, bound)
}

// fitSlot is one list of a bounded answer whose items the answer may leave
// out, in the order the list keeps, and its count of those left out.
type fitSlot[T any] struct {
	Items    *[]T
	NotShown *int
}

// fitSlots is the fit of every bounded answer whose lists may lose items
// (FitPrompts, the paired providers answer): it leaves in the slots the
// items that fit bound, as size measures the whole answer, and sets each
// NotShown to the count it left out. When all fit, nothing changes. Else
// items are kept while the answer fits: each slot's first item, by before
// and then slot order; then each slot's second; and so on. An item that
// does not fit is skipped and a later one may still fit. Each slot keeps
// its order. slotRoom is what a slot's first item adds beside itself (its
// list's key and brackets). It reports whether the answer fits, which it
// does not only when it is over bound with no item at all.
func fitSlots[T any](slots []fitSlot[T], before func(a, b T) int, slotRoom int, size func() int, bound int) bool {
	if size() <= bound {
		return true
	}
	type entry struct {
		slot, rank int
		item       T
	}
	var all []entry
	full := make([][]T, len(slots))
	for i, s := range slots {
		full[i] = *s.Items
		for r, it := range full[i] {
			all = append(all, entry{i, r, it})
		}
		*s.Items = nil
		*s.NotShown = len(full[i])
	}
	slices.SortStableFunc(all, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), before(a.item, b.item), cmp.Compare(a.slot, b.slot))
	})
	// The answer without items, with each count at its largest, is the
	// base; an item adds its encoded size, and the first of a slot its
	// list's room too. The sum is an upper bound of the real size, which
	// is measured at the end.
	used := size()
	if used > bound {
		return false
	}
	kept := make([]map[int]bool, len(slots))
	var order []entry
	for _, e := range all {
		add := itemSize(e.item)
		if len(kept[e.slot]) == 0 {
			add += slotRoom
		}
		if used+add > bound {
			continue
		}
		used += add
		if kept[e.slot] == nil {
			kept[e.slot] = map[int]bool{}
		}
		kept[e.slot][e.rank] = true
		order = append(order, e)
	}
	apply := func() {
		for i, s := range slots {
			var items []T
			for r, it := range full[i] {
				if kept[i][r] {
					items = append(items, it)
				}
			}
			*s.Items, *s.NotShown = items, len(full[i])-len(items)
		}
	}
	apply()
	// The estimate holds; measure the answer itself all the same.
	for len(order) > 0 && size() > bound {
		last := order[len(order)-1]
		order = order[:len(order)-1]
		delete(kept[last.slot], last.rank)
		apply()
	}
	return true
}

// statusPromptSlots gives st's sessions' prompt slots, on copies of its
// repositories, workspaces and agents: a status read may be shared, and
// its prompts stay whole for the other readers.
func statusPromptSlots(st *Status) []PromptSlot {
	var slots []PromptSlot
	st.Repositories = slices.Clone(st.Repositories)
	for i := range st.Repositories {
		r := &st.Repositories[i]
		r.Workspaces = slices.Clone(r.Workspaces)
		for j := range r.Workspaces {
			w := &r.Workspaces[j]
			w.Agents = slices.Clone(w.Agents)
			for k := range w.Agents {
				if a := &w.Agents[k]; len(a.Prompts) > 0 {
					slots = append(slots, PromptSlot{Prompts: &a.Prompts, NotShown: &a.PromptsNotShown})
				}
			}
		}
	}
	return slots
}

// encodedSize is v's size as EncodeJSON writes it, without the newline.
func encodedSize(v any) int {
	var b bytes.Buffer
	_ = EncodeJSON(&b, v)
	return len(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// A bounded status answer fits its tasks the same way.

// StatusNotShown is what a bounded answer left out: its tasks by A2A state, and
// the executors and workspaces that were shown only for them.
type StatusNotShown struct {
	Tasks      map[string]int `json:"tasks,omitempty"`
	Agents     int            `json:"agents,omitempty"`
	Workspaces int            `json:"workspaces,omitempty"`
	// Swarms counts the swarm rows left out with all their members'
	// executors.
	Swarms int `json:"swarms,omitempty"`
}

// FitStatus leaves in st what fits bound, as size measures the answer built
// from it with the reader's own encoder. When st fits, nothing changes. Else,
// first, the open prompts are fitted with every task shown (FitPrompts); over
// bound even with no prompt, the prompts are fitted on the answer with no task,
// and then the tasks are kept in the cut's order while the answer fits
// (statusCut). st.NotShown counts what was cut, and st.Complete is cleared
// once anything is. It reports whether the answer fits. It copies what it
// changes: st's slices may be shared with other readers.
func FitStatus(st *Status, size func(Status) int, bound int) bool {
	if size(*st) <= bound {
		return true
	}
	// A cut status claims no event, so it needs no ended approvals.
	st.Complete, st.EndedApprovals = false, nil
	trial := *st
	if FitPrompts(statusPromptSlots(&trial), func() int { return size(trial) }, bound) {
		*st = trial
		return true
	}
	cut := newStatusCut(*st)
	base := cut.keep(0)
	if !FitPrompts(statusPromptSlots(&base), func() int { return size(base) }, bound) {
		*st = base
		return false
	}
	prompts := map[string]StatusAgent{}
	for _, r := range base.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Prompts != nil || a.PromptsNotShown > 0 {
					prompts[a.Handle] = a
				}
			}
		}
	}
	build := func(k int) Status {
		x := cut.keep(k)
		for i := range x.Repositories {
			for j := range x.Repositories[i].Workspaces {
				for l := range x.Repositories[i].Workspaces[j].Agents {
					a := &x.Repositories[i].Workspaces[j].Agents[l]
					if p, ok := prompts[a.Handle]; ok {
						a.Prompts, a.PromptsNotShown = p.Prompts, p.PromptsNotShown
					}
				}
			}
		}
		return x
	}
	// The largest number of units that fits. The size grows with each unit
	// but for the counts' digits, so the search may stop below the
	// largest; what it keeps was measured to fit.
	lo, hi := 0, len(cut.units)
	best := base
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if x := build(mid); size(x) <= bound {
			lo, best = mid, x
		} else {
			hi = mid - 1
		}
	}
	*st = best
	return true
}

// statusCut is a status's units in the order they are kept (FitStatus).
type statusCut struct {
	st    Status
	units []cutUnit
	tasks int
}

// cutUnit is a task (task >= 0) of an agent of a workspace, or, with
// task -1, an executor with no task (agent >= 0) or a workspace with no
// agent (agent -1).
type cutUnit struct {
	repo, ws, agent, task int
}

// uncut reports whether a is no executor: the cut never takes it.
func uncut(a StatusAgent) bool { return a.Kind != task.KindExecutor }

func newStatusCut(st Status) statusCut {
	c, waits := statusCut{st: st}, st.TaskWaits()
	type ranked struct {
		u     cutUnit
		tier  int
		newer string
		id    string
	}
	var tasks []ranked
	var nodes []cutUnit
	var seqs = map[cutUnit]int64{}
	for i, r := range st.Repositories {
		for j, w := range r.Workspaces {
			if len(w.Agents) == 0 {
				u := cutUnit{i, j, -1, -1}
				nodes, seqs[u] = append(nodes, u), w.Seq
			}
			for k, a := range w.Agents {
				if uncut(a) {
					continue
				}
				if len(a.Tasks) == 0 {
					u := cutUnit{i, j, k, -1}
					nodes, seqs[u] = append(nodes, u), w.Seq
				}
				for l, t := range a.Tasks {
					tier := 2
					switch {
					case waits[t.TaskID].For == WaitOwner || t.State == task.InputRequired:
						tier = 0
					case !task.Terminal(t.State) || (t.State == task.Completed && !t.Accepted):
						tier = 1
					}
					tasks = append(tasks, ranked{cutUnit{i, j, k, l}, tier, t.CreatedAt, t.TaskID})
				}
			}
		}
	}
	slices.SortStableFunc(tasks, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(a.tier, b.tier), cmp.Compare(b.newer, a.newer), cmp.Compare(a.id, b.id))
	})
	slices.SortStableFunc(nodes, func(a, b cutUnit) int { return cmp.Compare(seqs[b], seqs[a]) })
	for _, t := range tasks {
		c.units = append(c.units, t.u)
	}
	c.tasks = len(c.units)
	c.units = append(c.units, nodes...)
	return c
}

// keep is the status with the first k units, the sessions and what holds
// them, and the count of the rest in NotShown (nil when nothing is cut).
func (c statusCut) keep(k int) Status {
	type key struct{ repo, ws, agent int }
	tasks := map[cutUnit]bool{}
	held := map[key]bool{}
	for n, u := range c.units[:k] {
		if n < c.tasks {
			tasks[u] = true
		}
		held[key{u.repo, u.ws, u.agent}] = true
		held[key{u.repo, u.ws, -1}] = true
	}
	// A swarm row kept with one of its members' executors keeps the
	// resolution task of each member it names as waiting for the owner, and
	// that executor's row: the needs a reader builds from the kept tasks
	// then name every owner wait the kept rosters show.
	for i, r := range c.st.Repositories {
		for j, w := range r.Workspaces {
			at := map[string]int{}
			for l, a := range w.Agents {
				if a.Kind == task.KindExecutor {
					at[a.Handle] = l
				}
			}
			for _, sw := range w.Swarms {
				if !slices.ContainsFunc(sw.Members, func(m SwarmMember) bool {
					l, ok := at[m.Handle]
					return ok && m.Handle != "" && held[key{i, j, l}]
				}) {
					continue
				}
				for _, m := range sw.Members {
					l, ok := at[m.Handle]
					if !ok || m.Handle == "" || m.Wait != WaitOwner {
						continue
					}
					for x, t := range w.Agents[l].Tasks {
						if t.Unresolved {
							tasks[cutUnit{i, j, l, x}] = true
							held[key{i, j, l}], held[key{i, j, -1}] = true, true
						}
					}
				}
			}
		}
	}
	out := c.st
	notShown := StatusNotShown{}
	out.Repositories = nil
	for i, r := range c.st.Repositories {
		var ws []StatusWorkspace
		for j, w := range r.Workspaces {
			var agents []StatusAgent
			keepWs := held[key{i, j, -1}]
			for l, a := range w.Agents {
				if uncut(a) {
					agents, keepWs = append(agents, a), true
					continue
				}
				var shown []StatusTask
				for m, t := range a.Tasks {
					if tasks[cutUnit{i, j, l, m}] {
						shown = append(shown, t)
					} else {
						if notShown.Tasks == nil {
							notShown.Tasks = map[string]int{}
						}
						notShown.Tasks[t.State]++
					}
				}
				if !held[key{i, j, l}] {
					notShown.Agents++
					continue
				}
				if shown == nil {
					shown = []StatusTask{}
				}
				a.Tasks = shown
				agents = append(agents, a)
			}
			// A swarm stays while one of its members' executors stays.
			kept := map[string]bool{}
			for _, a := range agents {
				kept[a.Handle] = a.Kind == task.KindExecutor
			}
			var swarms []StatusSwarm
			for _, sw := range w.Swarms {
				if slices.ContainsFunc(sw.Members, func(m SwarmMember) bool { return m.Handle != "" && kept[m.Handle] }) {
					swarms = append(swarms, sw)
				} else {
					notShown.Swarms++
				}
			}
			w.Swarms = swarms
			if !keepWs {
				notShown.Workspaces++
				continue
			}
			if agents == nil {
				agents = []StatusAgent{}
			}
			w.Agents = agents
			ws = append(ws, w)
		}
		if len(ws) > 0 || len(r.Workspaces) == 0 {
			r.Workspaces = ws
			if r.Workspaces == nil {
				r.Workspaces = []StatusWorkspace{}
			}
			out.Repositories = append(out.Repositories, r)
		}
	}
	if out.Repositories == nil {
		out.Repositories = []StatusRepository{}
	}
	if notShown.Tasks != nil || notShown.Agents > 0 || notShown.Workspaces > 0 || notShown.Swarms > 0 {
		out.NotShown = &notShown
	}
	return out
}
