package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// longTitle is a task title at its bound (task.MaxTitle) of four-byte
// characters, unique by i.
func longTitle(i int) string {
	p := fmt.Sprintf("%04d ", i)
	return p + strings.Repeat("𝄞", task.MaxTitle-len(p))
}

// oneWorktreeTask is the owner status of one open task in its own
// worktree, read from a ledger.
func oneWorktreeTask(t *testing.T) Status {
	t.Helper()
	svc, _ := open(t)
	svc.SetWorktreeRoot(t.TempDir())
	ctx := context.Background()
	if _, err := svc.Delegate(ctx, Agent, DelegateRequest{Originator: "me", Key: "k", Profile: "fake", Brief: "b", Title: longTitle(0), Cwd: gitRepo(t)}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// manyWorktreeTasks is st, of one task in its own worktree, with n such
// workspaces, each with its executor and task, newer by i. Each seventh
// waits for the owner's approval.
func manyWorktreeTasks(t *testing.T, st Status, n int) Status {
	t.Helper()
	var one *StatusWorkspace
	for i := range st.Repositories {
		for j := range st.Repositories[i].Workspaces {
			if w := &st.Repositories[i].Workspaces[j]; w.Kind == task.WorktreeKind {
				one = w
			}
		}
	}
	if one == nil || len(one.Agents) != 1 || len(one.Agents[0].Tasks) != 1 {
		t.Fatalf("status = %+v", st)
	}
	base := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	var ws []StatusWorkspace
	for i := range n {
		id := fmt.Sprintf("%04d", i)
		w := *one
		w.ID, w.Name, w.Title, w.Seq = w.ID[:len(w.ID)-4]+id, w.Name+id, longTitle(i), int64(i+1)
		w.Path, w.Branch = w.Path+id, w.Branch+id
		a := w.Agents[0]
		a.Handle, a.ContextID, a.Cwd = a.Handle+id, a.ContextID[:len(a.ContextID)-4]+id, w.Path
		tk := a.Tasks[0]
		tk.TaskID, tk.Title = tk.TaskID[:len(tk.TaskID)-4]+id, w.Title
		tk.CreatedAt = base.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
		tk.UpdatedAt = tk.CreatedAt
		if i%7 == 0 {
			tk.State, tk.Reason, tk.Wait = task.InputRequired, "approval", WaitApproval
		}
		a.Tasks = []StatusTask{tk}
		w.Agents, w.UsedBy = []StatusAgent{a}, []string{a.Handle}
		w.Chain = nil
		for _, l := range one.Chain {
			l.TaskID, l.ContextID, l.Title, l.State, l.CreatedAt = tk.TaskID, a.ContextID, tk.Title, tk.State, tk.CreatedAt
			w.Chain = append(w.Chain, l)
		}
		ws = append(ws, w)
	}
	st.Repositories = []StatusRepository{{Repository: st.Repositories[0].Repository, Kind: st.Repositories[0].Kind, Workspaces: ws}}
	return st
}

// shownTasks counts st's tasks by state, and its executors and workspaces.
func shownTasks(st Status) (map[string]int, int, int) {
	tasks, agents, workspaces := map[string]int{}, 0, 0
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			workspaces++
			for _, a := range w.Agents {
				agents++
				for _, tk := range a.Tasks {
					tasks[tk.State]++
				}
			}
		}
	}
	return tasks, agents, workspaces
}

// checkCounts fails unless what got shows and counts as not shown adds up
// to the n tasks of want, by state, and to its executors and workspaces.
func checkCounts(t *testing.T, want, got Status) {
	t.Helper()
	wantTasks, wantAgents, wantWs := shownTasks(want)
	tasks, agents, ws := shownTasks(got)
	ns := got.NotShown
	if ns == nil {
		t.Fatal("no notShown")
	}
	for state, n := range wantTasks {
		if tasks[state]+ns.Tasks[state] != n {
			t.Fatalf("%s: %d shown + %d not shown, want %d", state, tasks[state], ns.Tasks[state], n)
		}
	}
	if agents+ns.Agents != wantAgents || ws+ns.Workspaces != wantWs {
		t.Fatalf("agents %d+%d of %d, workspaces %d+%d of %d", agents, ns.Agents, wantAgents, ws, ns.Workspaces, wantWs)
	}
}

// 500 and 2,000 open tasks, each in its own worktree with titles of 160
// four-byte characters.
func TestStatusTasksFitTheFederationView(t *testing.T) {
	t.Parallel()
	one := oneWorktreeTask(t)
	svc, _ := open(t)
	for _, n := range []int{500, 2000} {
		st := manyWorktreeTasks(t, one, n)
		whole := encodedSize(ShortTitles(st))
		v, err := svc.machineView(st)
		if err != nil || len(v.Status) > viewBytes {
			t.Fatalf("%d tasks (%d B with short titles): %d B, %v", n, whole, len(v.Status), err)
		}
		var got Status
		if err := json.Unmarshal(v.Status, &got); err != nil {
			t.Fatal(err)
		}
		checkCounts(t, st, got)
		shown, _, _ := shownTasks(got)
		t.Logf("%d tasks, %d B whole with short titles: view %d B, %v shown, not shown %+v", n, whole, len(v.Status), shown, *got.NotShown)
		if st.NotShown != nil {
			t.Fatal("the owner's status was changed")
		}
	}
}

func TestStatusFitKeepsWhatNeedsTheOwnerFirst(t *testing.T) {
	t.Parallel()
	st := manyWorktreeTasks(t, oneWorktreeTask(t), 40)
	// Tasks 0, 7, ... 35 wait for the owner. Ten of the others ended.
	for i := 1; i <= 10; i++ {
		tk := &st.Repositories[0].Workspaces[40-i].Agents[0].Tasks[0]
		if tk.State == task.InputRequired {
			continue
		}
		tk.State, tk.Wait, tk.Accepted = task.Completed, "", true
	}
	size := func(x Status) int { return encodedSize(x) }
	whole := size(st)
	per := whole / 40
	// Room for about 12 workspaces: the 6 waiting, then the 6 newest open.
	bound := whole - 28*per
	got := st
	if !FitStatus(&got, size, bound) || size(got) > bound {
		t.Fatalf("%d B over %d", size(got), bound)
	}
	checkCounts(t, st, got)
	kept := map[int]string{}
	for _, w := range got.Repositories[0].Workspaces {
		i, err := strconv.Atoi(w.Name[len(w.Name)-4:])
		if err != nil {
			t.Fatal(err)
		}
		kept[i] = w.Agents[0].Tasks[0].State
	}
	t.Logf("kept %v", kept)
	// Every waiting task, then a prefix of the open ones newest first
	// (29, 27, 26, ...: 28 waits, 30-39 ended or wait), and no ended one.
	var open []int
	for i := 39; i >= 0; i-- {
		switch {
		case i%7 == 0:
			if kept[i] != task.InputRequired {
				t.Fatalf("waiting task %d not kept: %v", i, kept)
			}
		case i < 30:
			open = append(open, i)
		default:
			if _, ok := kept[i]; ok {
				t.Fatalf("ended task %d kept: %v", i, kept)
			}
		}
	}
	n := len(kept) - 6
	if n < 1 {
		t.Fatalf("no open task kept: %v", kept)
	}
	for j, i := range open {
		if _, ok := kept[i]; ok != (j < n) {
			t.Fatalf("open tasks kept are not the %d newest: %v", n, kept)
		}
	}
}

func TestStatusFitLeavesASmallStatusAsItIs(t *testing.T) {
	t.Parallel()
	st := manyWorktreeTasks(t, oneWorktreeTask(t), 20)
	var before bytes.Buffer
	if err := EncodeJSON(&before, st); err != nil {
		t.Fatal(err)
	}
	got := st
	if !FitStatus(&got, func(x Status) int { return encodedSize(x) }, viewBytes) {
		t.Fatal("does not fit")
	}
	var after bytes.Buffer
	if err := EncodeJSON(&after, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before.Bytes(), after.Bytes()) || got.NotShown != nil {
		t.Fatal("a status that fits was changed")
	}
}
