package menubar

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

const (
	finHolder = "claude-cli-000474"
	finPath   = "/Users/owner/cuejack/.git"
)

// finishedHome is Home with workspaces that finHolder has finished, by name.
func finishedHome(now time.Time, names []string) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	st := homeCanvas(now)
	ws := &st.Repositories[0].Workspaces
	*ws = slices.DeleteFunc(*ws, func(w service.StatusWorkspace) bool { return w.AtRest })
	for i, n := range names {
		id := fmt.Sprintf("wsp_f%d", i)
		*ws = append(*ws, service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: id, Name: n, Seq: int64(100 - i), State: "ready", AtRest: true, Finished: finHolder,
			Path: "/w/" + id, Branch: "cuejack/" + id, Chain: []service.StatusLink{{TaskID: "task_" + id, Title: n, Profile: "worker", State: task.Completed, Accepted: true, Reported: true,
				CreatedAt: at(30 * time.Hour), UpdatedAt: at(time.Duration(i+2) * time.Hour)}}, Agents: []service.StatusAgent{}})
	}
	return st
}

// finishedOwner is a controller whose daemon answers for finishedReasons and
// records each workspace it closes, in calls; broken fails a call.
func finishedOwner(t *testing.T, names []string, calls *[]string, broken func(call string) bool) *Controller {
	c := &Controller{Plugins: plugins, Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		call, one := "read", strings.HasSuffix(r.URL.Path, "/close")
		if one {
			call = strings.Split(r.URL.Path, "/")[3]
		}
		*calls = append(*calls, call)
		if broken != nil && broken(call) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if one {
			json.NewEncoder(w).Encode(finishedAnswer(call, true))
			return
		}
		var in service.FinishedRequest
		if r.URL.Path != "/v1/finished" || json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		var out service.FinishedList
		for _, id := range in.WorkspaceIDs {
			out.Workspaces = append(out.Workspaces, finishedAnswer(id, false))
		}
		json.NewEncoder(w).Encode(out)
	})}
	now := time.Now()
	c.Model = shapeAt(plugins, finishedHome(now, names), now)
	c.Model.Online = true
	return c
}

var finishedNames = []string{"open-store", "cart-rows", "stock-record", "quiet-search", "tax-audit", "closable", "fast-login", "orders-page", "gift-ticket", "image-sink", "sales-days", "ship-track", "theme-review"}

// finishedReasons answers for finishedNames: every case and every reason.
var finishedReasons = []service.FinishedWorkspace{{Case: service.CloseMerged}, {Case: service.CloseMerged}, {Case: service.CloseNoChanges}, {Case: service.CloseFolder},
	{Kept: &service.CloseCheck{Reason: service.KeptNotMerged}}, {Kept: &service.CloseCheck{Reason: service.KeptUncommitted}},
	{Kept: &service.CloseCheck{Reason: service.KeptOperation, Detail: "merge"}}, {Kept: &service.CloseCheck{Reason: service.KeptOtherHolder}},
	{Kept: &service.CloseCheck{Reason: service.KeptOpenTask}}, {Kept: &service.CloseCheck{Reason: service.KeptMoreOpen}},
	{Kept: &service.CloseCheck{Reason: service.KeptHeadUnknown, Detail: "unknown revision"}}, {Kept: &service.CloseCheck{Reason: service.KeptGitError, Detail: "signal: killed"}},
	{Kept: &service.CloseCheck{Reason: service.KeptRecent}}}

func finishedAnswer(id string, closing bool) service.FinishedWorkspace {
	var i int
	fmt.Sscanf(id, "wsp_f%d", &i)
	w := finishedReasons[i%len(finishedReasons)]
	w.WorkspaceID, w.Since = id, time.Now().Add(-time.Duration(i+2)*time.Hour).UTC().Format(time.RFC3339)
	if closing {
		if w.Closed = i != 1; !w.Closed { // it changed under the question
			w.Case, w.Kept = "", &service.CloseCheck{Reason: service.KeptUncommitted}
		}
	}
	return w
}

func openLine(value bool) []byte {
	return fmt.Appendf(nil, `{"action":"finished","id":%q,"path":%q,"value":%t}`, finHolder, finPath, value)
}

var shut = []byte(`{"action":"finished-close"}`)

// The line reads when it opens, closes one by one exactly what it showed as
// able to close, and says what came of each.
func TestFinishedLine(t *testing.T) {
	var calls []string
	scenes := map[string]Model{}
	c := finishedOwner(t, finishedNames, &calls, nil)
	var steps []string
	c.show = func() {
		v := c.Model.Finished
		steps = append(steps, fmt.Sprint(v.State, v.Step, v.Steps, len(v.Rows)))
		if v.Step != 1 {
			scenes[v.State] = c.Model
		}
	}
	ui := &fakeUI{}
	do := func(raw []byte) error { return c.Handle(t.Context(), raw, ui) }
	// later is Home at the next poll.
	later := func(names ...string) Model {
		now := time.Now()
		m := shapeAt(plugins, finishedHome(now, names), now)
		m.Online, m.Finished = true, c.Model.Finished
		return m
	}
	scenes["closed"] = c.Model
	if err := do(openLine(true)); err != nil || !slices.Equal(calls, []string{"read"}) {
		t.Fatal(err, calls)
	}
	v := c.Model.Finished
	if v == nil || v.State != "" || len(v.Rows) != 13 || !v.Rows[0].Can || v.Rows[0].Why != "Merged" || v.Rows[4].Can || v.Rows[4].Why != "Commits not merged" || v.Rows[11].Detail != "signal: killed" {
		t.Fatalf("open = %+v", v)
	}
	for _, r := range v.Rows {
		if !strings.Contains(r.Why, " ") && r.Why != "Merged" {
			t.Errorf("no words for %q", r.Why)
		}
	}
	scenes["open"] = c.Model
	if err := do(shut); err != nil || ui.confirmations != 1 || len(calls) != 1 {
		t.Fatal("Cancel wrote", err, calls)
	}
	if s := ui.sheet; s.Title != "Close 4 finished workspaces?" || s.Text != "9 stay open. Tasks, reports and commits stay. Closing can delete agent conversations. Removing a worktree deletes its ignored files." || !s.Danger || len(s.Facts) != 4 {
		t.Errorf("it asks %+v", s)
	}
	ui.confirmed = true
	if err := do(shut); err != nil || !slices.Equal(calls[1:], []string{"wsp_f0", "wsp_f1", "wsp_f2", "wsp_f3"}) {
		t.Fatal(err, calls)
	}
	v = c.Model.Finished
	if v.Result != "3 closed, 1 kept: “cart-rows” (Uncommitted files)" || len(v.Rows) != 10 || v.Rows[0].Can {
		t.Fatalf("after the close = %+v", v)
	}
	if want := []string{"reading0 0 13", "closing1 4 13", "closing2 4 12", "closing3 4 12", "closing4 4 11"}; !slices.Equal(steps, want) {
		t.Errorf("shown on the way: %q, want %q", steps, want)
	}
	scenes["partial"] = later(append([]string{"cart-rows"}, finishedNames[4:]...)...)
	if err := do([]byte(`{"action":"dismiss"}`)); err != nil || c.Model.Finished == nil {
		t.Error("closing the popover took the result", err)
	}
	if err := do(openLine(false)); err != nil || c.Model.Finished != nil || len(calls) != 5 {
		t.Error("closing the line", err, c.Model.Finished)
	}
	if err := do(shut); err == nil {
		t.Error("a close without an open line")
	}

	// The daemon stops while the third closes.
	calls = nil
	c = finishedOwner(t, finishedNames, &calls, func(call string) bool { return call == "wsp_f2" })
	if err := errors.Join(do(openLine(true)), do(shut)); err != nil || !slices.Equal(calls, []string{"read", "wsp_f0", "wsp_f1", "wsp_f2"}) {
		t.Fatal(err, calls)
	}
	if v := c.Model.Finished; v.Result != "1 closed, 1 kept: “cart-rows” (Uncommitted files). Stopped: no answer for “stock-record”, 1 not tried" || len(v.Rows) != 12 || v.State != "" {
		t.Fatalf("stopped = %+v", v)
	}
	scenes["stopped"] = c.Model

	calls = nil
	c = finishedOwner(t, finishedNames, &calls, func(string) bool { return true })
	if err := do(openLine(true)); err != nil || c.Model.Finished.State != FinishedFailed {
		t.Fatal(err, c.Model.Finished)
	}
	if err := do(shut); err == nil {
		t.Error("a close after a failed read")
	}
	scenes["failed"] = c.Model
	for name, names := range map[string][]string{"one": {"open-store"}, "long": {"a-very-long-workspace-name-that-does-not-fit-the-width-of-the-popover-at-all", "把花园的浇水日程改成按星期几排列显示并核对早上八点以前的数字和它们的来源", "stock-record", "quiet-search", "再次审查第三步实验的记录证据与结论是否一致并写出报告"}} {
		c = finishedOwner(t, names, &calls, nil)
		if err := do(openLine(true)); err != nil {
			t.Fatal(err)
		}
		scenes[name] = c.Model
	}

	// More than a hundred are one read and one close each.
	many := make([]string, 101)
	for i := range many {
		many[i] = fmt.Sprintf("work-%d", i)
	}
	calls = nil
	c = finishedOwner(t, many, &calls, nil)
	if err := do(openLine(true)); err != nil || len(calls) != 1 || len(c.Model.Finished.Rows) != 101 {
		t.Fatal(err, calls)
	}
	can := len(slices.DeleteFunc(slices.Clone(c.Model.Finished.Rows), func(r FinishedRow) bool { return !r.Can }))
	if err := do(shut); err != nil || len(calls) != 1+can || !strings.HasPrefix(c.Model.Finished.Result, fmt.Sprintf("%d closed, 1 kept", can-1)) {
		t.Fatal(err, len(calls), can, c.Model.Finished.Result)
	}
	// A paired Mac's, with nothing of its own open here.
	now := time.Now()
	st, far := homeCanvas(now), finishedHome(now, append(slices.Clone(finishedNames), "hotel-rooms", "stock-record", "orders-compact", "login-roles"))
	st.Repositories, far.Machines = nil, nil
	st.Machines = []service.MachineView{{Name: "mini", MachineID: "m_mini", Reachable: true, View: &far}}
	paired := shapeAt(plugins, st, now)
	paired.Online = true
	paired.Settings.MachineNames = map[string]string{"mch_self": "Mac Studio", "m_mini": "Mac mini"}
	shapeMachines(plugins, &paired, "mch_self", now)
	scenes["far"] = paired
	if dir := testenv.FixtureOption(t, "CUEJACK_HOME_FIXTURE"); dir != "" {
		b, err := json.Marshal(scenes)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "finished.json"), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// A worktree's ignored files are named only when a worktree is among them.
func TestFinishedSheetForFolders(t *testing.T) {
	if s := finishedSheet([]FinishedRow{{Name: "notes", Can: true, folder: true}}, 0); strings.Contains(s.Text, "worktree") {
		t.Errorf("a folder alone: %q", s.Text)
	}
}

// The open line follows Home's rows: it reads again once per change, and an
// empty line goes unless it has a result.
func TestFinishedLineFollows(t *testing.T) {
	home := func(names ...string) ownerview.Presentation {
		now := time.Now()
		return shapeAt(plugins, finishedHome(now, names), now).Presentation
	}
	row := func(i int, name string) FinishedRow {
		return FinishedRow{WorkspaceID: fmt.Sprintf("wsp_f%d", i), Name: name, Can: true, Why: "Merged"}
	}
	v := &FinishedView{Holder: finHolder, Path: finPath, Rows: []FinishedRow{row(1, "b"), row(0, "a")}}
	if followFinished(v, home("a", "b")) != v {
		t.Error("the same rows read again")
	}
	n := followFinished(v, home("a", "b", "c"))
	if n.State != FinishedReading || len(n.Rows) != 3 {
		t.Errorf("one more = %+v", n)
	}
	if followFinished(n, home("a", "b", "c")) != n {
		t.Error("a second read for one change")
	}
	if n := followFinished(v, home()); n != nil {
		t.Errorf("an empty line stays: %+v", n)
	}
	v.Result = "1 closed"
	if n := followFinished(v, home()); n == nil || n.Result != "1 closed" || n.State != "" || len(n.Rows) != 0 {
		t.Errorf("the result went with the last row: %+v", n)
	}
}

// The line of the holders without a row opens and closes as a session's does;
// when their session has a row again, its line goes to it.
func TestFinishedLineWithoutAHolder(t *testing.T) {
	home := func(holder string) ownerview.Presentation {
		now := time.Now()
		st := finishedHome(now, []string{"a"})
		for i := range st.Repositories[0].Workspaces {
			if w := &st.Repositories[0].Workspaces[i]; w.Finished != "" {
				w.Finished = holder
			}
		}
		return shapeAt(plugins, st, now).Presentation
	}
	var calls []string
	c := finishedOwner(t, []string{"a"}, &calls, nil)
	c.Model.Presentation = home(service.FinishedUnlisted)
	open := fmt.Appendf(nil, `{"action":"finished","id":%q,"path":%q,"value":true}`, service.FinishedUnlisted, finPath)
	ui := &fakeUI{confirmed: true}
	if err := errors.Join(c.Handle(t.Context(), open, ui), c.Handle(t.Context(), shut, ui)); err != nil || !slices.Equal(calls, []string{"read", "wsp_f0"}) {
		t.Fatal(err, calls)
	}
	if v := c.Model.Finished; v.Result != "1 closed" || len(v.Rows) != 0 {
		t.Fatalf("closed = %+v", v)
	}
	v := &FinishedView{Holder: service.FinishedUnlisted, Path: finPath, Rows: []FinishedRow{{WorkspaceID: "wsp_f0", Name: "a"}}}
	if followFinished(v, home(service.FinishedUnlisted)) != v || followFinished(v, home(finHolder)) != nil {
		t.Error("the line does not follow the holder's row")
	}
}

// The poll makes the line follow, and the worker reads it once.
func TestFinishedLineReadsAgain(t *testing.T) {
	reads := make(chan []string, 8)
	now := time.Now()
	c := &Controller{Plugins: plugins, Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/status":
			json.NewEncoder(w).Encode(finishedHome(now, []string{"a", "b"}))
		case "/v1/finished":
			var in service.FinishedRequest
			json.NewDecoder(r.Body).Decode(&in)
			reads <- in.WorkspaceIDs
			json.NewEncoder(w).Encode(service.FinishedList{Workspaces: []service.FinishedWorkspace{finishedAnswer("wsp_f0", false), finishedAnswer("wsp_f1", false)}})
		default:
			fmt.Fprint(w, `{}`)
		}
	})}
	c.Model.Finished = &FinishedView{Holder: finHolder, Path: finPath, Rows: []FinishedRow{{WorkspaceID: "wsp_f0", Name: "a"}}}
	w := StartWorker(t.Context(), c, &fakeUI{})
	refreshed := false
	for {
		var u Update
		select {
		case u = <-w.Updates:
		case <-time.After(20 * time.Second):
			t.Fatal("the line did not read its new row")
		}
		v := u.Model.Finished
		if v == nil {
			t.Fatal("the line went")
		}
		if v.State != "" || len(v.Rows) != 2 {
			continue
		}
		if !refreshed { // one more poll over the same rows
			refreshed = true
			if err := w.Submit([]byte(`{"action":"refresh"}`)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if !u.Busy && !u.Model.Reading {
			break
		}
	}
	if len(reads) != 1 {
		t.Errorf("%d reads for one change", len(reads))
	}
}
