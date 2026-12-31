package menubar

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/ownerview/ownerviewtest"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/usageview"
)

// TestSwarmFixture shapes the swarm canvas into one row per swarm with its
// members hidden as rows, and writes it with a parent page and a member
// page for home-render.cjs when CUEJACK_HOME_FIXTURE names a directory.
func TestSwarmFixture(t *testing.T) {
	now := time.Now()
	m := shapeAt(plugins, ownerviewtest.Swarms(now), now)
	shapeMachines(plugins, &m, "mch_self", now)
	m.Online, m.StatusRead = true, true
	cards := homeCards(t, m)
	for _, id := range []string{"wsp_checkout-page", "wsp_big-port"} {
		c := cards[id]
		if c == nil || len(c.Chain) != 1 || c.Chain[0].TaskID != "task_"+id[4:] {
			t.Fatalf("%s: the swarm counts once on its branch: %+v", id, c)
		}
		if len(c.Rows) != 0 {
			t.Fatalf("%s: a member is a card row: %+v", id, c.Rows)
		}
	}
	if c := cards["wsp_checkout-page"]; c.Needs != 1 {
		t.Fatalf("the owner need on the branch: %+v", c)
	}
	dir := testenv.FixtureOption(t, "CUEJACK_HOME_FIXTURE")
	if dir == "" {
		return
	}
	ms := swarmModels(now, m)
	nogo, nogoPage := publishedVerdict(now, "NOGO")
	for name, v := range map[string]any{"swarm.json": ms["home"], "swarm-parent.json": ms["parent"], "swarm-parent-open.json": ms["open"], "swarm-member.json": ms["member"], "swarm-reported.json": ms["reported"], "swarm-real.json": ownerSwarms(t, now), "swarm-nogo.json": nogo, "swarm-parent-nogo.json": nogoPage} {
		raw, err := json.MarshalIndent(v, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/"+name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// swarmModels is the shaped canvas m with today's tokens, the parent page
// of the published swarm, the parent page of the swarm that needs the
// owner, and the page of its member that waits.
func swarmModels(now time.Time, m Model) map[string]any {
	m.Tokens = &TokensView{View: usageview.View{Today: usageview.Figure{Compact: "1.6M"}}, Read: true}
	canvas := ownerviewtest.Swarms(now)
	s, open := canvas.Repositories[0].Workspaces[4].Swarms[0], canvas.Repositories[0].Workspaces[0].Swarms[0]
	parent := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: s.TaskID, Title: s.Title, CreatedAt: s.CreatedAt, State: "completed", Generation: 4, Members: s.Members,
		Report: &service.Report{Summary: "Payment form builds; cart and payment pass review. 14 tests added, make check passes.", Commits: []string{"1234567 Payment form", "5e0d417 Cart totals"}}}, Page: swarmFacts(canvas, s)},
		RawState: "completed", Now: []service.StatusLine{}}
	parent.State = "completed"
	openPage := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: open.TaskID, Title: open.Title, CreatedAt: open.CreatedAt, State: "working", Generation: 2, Members: open.Members}, Page: swarmFacts(canvas, open)}, RawState: "working", Now: []service.StatusLine{}}
	openPage.State = "working"
	asks := open.Members[3]
	member := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: asks.TaskID, Title: asks.Role, State: "input-required", Reason: asks.Reason, Provider: asks.Provider, Generation: 1},
		Page: &service.PageFacts{Waits: map[string]service.TaskWait{asks.TaskID: openPage.Page.Waits[asks.TaskID]}}}, RawState: "input-required",
		Now: []service.StatusLine{{At: now.Add(-2 * time.Minute).UTC().Format(time.RFC3339), Text: "Asks to run npm test -- --run checkout"}}}
	member.State = "waiting · approval"
	for _, d := range []*TaskPage{&parent, &openPage, &member} {
		d.ReadAt = now.UTC().Format(time.RFC3339)
		d.decide(plugins)
	}
	// The same task when its end is not known, and when it reported and the
	// request still waits.
	uncertain, reported := member, member
	uncertain.State, uncertain.Reason = "pending · uncertain", task.ReasonOwnerResolution
	uncertain.Page = &service.PageFacts{Waits: map[string]service.TaskWait{asks.TaskID: {For: service.WaitOwner, Reason: task.ReasonOwnerResolution}}}
	reported.State, reported.RawState, reported.Reason = "delivered", task.Completed, ""
	reported.Report = &service.Report{Summary: "The cart total is wrong with a coupon.", Typed: outputs.Typed{Verdict: "NOGO"}}
	uncertain.decide(plugins)
	reported.decide(plugins)
	return map[string]any{"home": m, "parent": parent, "open": openPage, "member": member, "uncertain": uncertain, "reported": reported}
}

// swarmFacts are the page facts of swarm s of st, as the service reads them.
func swarmFacts(st service.Status, s service.StatusSwarm) *service.PageFacts {
	return &service.PageFacts{Waits: st.TaskWaits(), ActivityAt: map[string]string{}, Swarm: &s.SwarmRoster}
}

// The page's swarm: its row, roster, parent and member pages and the now
// strip, in the synthetic DOM.
func TestWebSwarm(t *testing.T) {
	node := webNode(t)
	now := time.Now()
	m := shapeAt(plugins, ownerviewtest.Swarms(now), now)
	shapeMachines(plugins, &m, "mch_self", now)
	m.Online, m.StatusRead = true, true
	models := swarmModels(now, m)
	models["real"] = ownerSwarms(t, now)
	for _, verdict := range []string{"GO", "NOGO"} {
		models["home"+verdict], models["parent"+verdict] = publishedVerdict(now, verdict)
	}
	raw, err := json.Marshal(models)
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/swarm.json"
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/swarm.test.cjs", path).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// publishedVerdict is the canvas with a verdict on its published swarm, and
// that swarm's page.
func publishedVerdict(now time.Time, verdict string) (Model, TaskPage) {
	st := ownerviewtest.Swarms(now)
	w := &st.Repositories[0].Workspaces[4]
	w.Swarms[0].Verdict, w.Chain[0].Verdict = verdict, verdict
	m := shapeAt(plugins, st, now)
	m.Online, m.StatusRead = true, true
	s := w.Swarms[0]
	page := TaskPage{TaskDetail: service.TaskDetail{Task: service.Task{ID: s.TaskID, Title: s.Title, CreatedAt: s.CreatedAt, State: "delivered", Generation: 4, Members: s.Members,
		Report: &service.Report{Summary: "The cart total is wrong with a coupon.", Typed: outputs.Typed{Verdict: verdict}}}, Page: swarmFacts(st, s)}, RawState: "completed", Now: []service.StatusLine{}, ReadAt: now.UTC().Format(time.RFC3339)}
	page.decide(plugins)
	return m, page
}

// ownerSwarms are the owner statuses of real swarm ledgers
// (TestOwnerSwarmStatuses in internal/service writes ownerview/testdata/owner-swarms.json
// with OWNER_SWARMS_FIXTURE=FILE), each shaped as the controller shapes a
// read.
func ownerSwarms(t *testing.T, now time.Time) map[string]Model {
	t.Helper()
	raw, err := os.ReadFile("../ownerview/testdata/owner-swarms.json")
	if err != nil {
		t.Fatal(err)
	}
	var scenes map[string]service.Status
	if err := json.Unmarshal(raw, &scenes); err != nil {
		t.Fatal(err)
	}
	out := map[string]Model{}
	for name, st := range scenes {
		m := shapeAt(plugins, st, now)
		shapeMachines(plugins, &m, "mch_self", now)
		m.Online, m.StatusRead = true, true
		out[name] = m
	}
	return out
}
