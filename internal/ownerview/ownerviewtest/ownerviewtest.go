// Package ownerviewtest holds synthetic statuses of an owner's Mac for the
// tests of the owner's view and of the screens that draw it. No real daemon,
// harness or state.
package ownerviewtest

import (
	"fmt"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
)

// Home is a synthetic snapshot with one worktree whose chain has
// two review rounds, and one task in each row state.
func Home(now time.Time) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	line := func(d time.Duration, text string) *service.StatusLine {
		return &service.StatusLine{At: at(d), Text: text}
	}
	exec := func(handle, profile string, tasks ...service.StatusTask) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: "executor", Harness: "claude", Profile: profile, Model: "claude-opus-5-5", Status: "working", Tasks: tasks}
	}
	link := func(id, profile, state string, reported bool, verdict string) service.StatusLink {
		return service.StatusLink{TaskID: id, Profile: profile, Title: id, State: state, Reported: reported, Verdict: verdict, CreatedAt: at(time.Hour), UpdatedAt: at(4 * time.Minute)}
	}
	ws := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "wsp_1", Name: "mod-claims", Path: "/r/mod-claims", Branch: "cuejack/mod-claims", Rounds: 2,
		Chain: []service.StatusLink{link("t1", "impl", "completed", true, ""), link("t2", "review", "completed", true, "NOGO"),
			link("t3", "impl", "completed", true, ""), link("t4", "review", "completed", true, "NOGO"),
			link("t5", "impl", "working", false, ""), link("t6", "review", "submitted", false, "")},
		Agents: []service.StatusAgent{
			exec("impl-1", "impl", service.StatusTask{TaskID: "t5", State: "working", CreatedAt: at(14 * time.Minute), UpdatedAt: at(time.Minute),
				Activity: line(time.Minute, "tool: go test"), Now: line(2*time.Minute, "Runs the form tests against both browsers")}),
			exec("review-1", "review", service.StatusTask{TaskID: "t6", State: "submitted", CreatedAt: at(14 * time.Minute), UpdatedAt: at(14 * time.Minute),
				Wait: service.WaitWorkspace, WaitKind: "report", WaitOn: "t5"}),
		}}
	states := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "wsp_2", Name: "states", Path: "/r/states",
		Agents: []service.StatusAgent{
			exec("silent-1", "impl", service.StatusTask{TaskID: "s1", State: "working", CreatedAt: at(41 * time.Minute), UpdatedAt: at(12 * time.Minute),
				Activity: line(12*time.Minute, "message: x"), Now: line(12*time.Minute, "Backend tests for card balances")}),
			exec("asked-1", "impl", service.StatusTask{TaskID: "s8", State: "working", CreatedAt: at(30 * time.Minute), UpdatedAt: at(time.Minute),
				Activity: line(time.Minute, "tool: go test"), Now: line(time.Minute, "Tests that do not need the answer"), AskedAt: at(12 * time.Minute)}),
			exec("start-1", "review", service.StatusTask{TaskID: "s2", State: "working", Wait: service.WaitStarting, CreatedAt: at(8 * time.Second), UpdatedAt: at(8 * time.Second)}),
			exec("ask-1", "review", service.StatusTask{TaskID: "s3", State: "input-required", Reason: "approval", CreatedAt: at(6 * time.Minute), UpdatedAt: at(time.Minute)}),
			exec("q-1", "impl", service.StatusTask{TaskID: "s4", State: "input-required", Reason: "question", CreatedAt: at(32 * time.Minute), UpdatedAt: at(time.Minute)}),
			exec("rep-1", "review", service.StatusTask{TaskID: "s5", State: "completed", Verdict: "GO", CreatedAt: at(4 * time.Minute), UpdatedAt: at(2 * time.Minute)}),
			exec("unk-1", "impl", service.StatusTask{TaskID: "s6", State: "input-required", Reason: "owner-resolution", Unresolved: true, CreatedAt: at(time.Hour), UpdatedAt: at(5 * time.Minute)}),
			exec("mute-1", "impl", service.StatusTask{TaskID: "s9", State: "input-required", Reason: "no-report", CreatedAt: at(20 * time.Minute), UpdatedAt: at(3 * time.Minute)}),
			exec("done-1", "impl", service.StatusTask{TaskID: "s7", State: "completed", Accepted: true, CreatedAt: at(time.Hour), UpdatedAt: at(time.Hour)}),
		}}
	return service.Status{
		Complete:     true,
		Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{ws, states}}},
		Approvals: []service.StatusApproval{{ID: "apr_1", TaskID: "s3", Summary: "Run npm install in web-store?", Escalated: true,
			Options: []service.StatusOption{{ID: "allow", Kind: "allow_once"}, {ID: "deny", Kind: "reject_once"}}}},
		Questions: []service.StatusQuestion{{ID: "q_1", TaskID: "s4", Mode: "form", Escalated: true, Summary: "Keep claude.R60 text or replace it?"}},
	}
}

// AskChain is one branch whose chain holds a working asker (run dot),
// an input-required asker without a report (run dot), an approval with an
// open ask, and a queued re-review whose task page is open.
func AskChain(now time.Time) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	exec := func(handle string, t service.StatusTask) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: "executor", Harness: "claude", Profile: "impl", Status: "working", Tasks: []service.StatusTask{t}}
	}
	link := func(id, title, state string) service.StatusLink {
		return service.StatusLink{TaskID: id, Title: title, Profile: "impl", State: state, CreatedAt: at(time.Hour), UpdatedAt: at(time.Minute)}
	}
	return service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit, Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceWorktree, ID: "wsp_ask", Name: "ask", Path: "/r/ask", Branch: "cuejack/ask",
		Chain: []service.StatusLink{link("task_w", "Working asker", "working"), link("task_i", "Idle asker", "input-required"),
			link("task_a", "Approval waits", "input-required"), link("task_rev", "Re-review", "submitted")},
		Agents: []service.StatusAgent{
			exec("w-1", service.StatusTask{TaskID: "task_w", State: "working", CreatedAt: at(30 * time.Minute), UpdatedAt: at(time.Minute), AskedAt: at(12 * time.Minute)}),
			exec("i-1", service.StatusTask{TaskID: "task_i", State: "input-required", Reason: "no-report", CreatedAt: at(30 * time.Minute), UpdatedAt: at(time.Minute), AskedAt: at(7 * time.Minute)}),
			exec("a-1", service.StatusTask{TaskID: "task_a", State: "input-required", Reason: "approval", CreatedAt: at(30 * time.Minute), UpdatedAt: at(time.Minute), AskedAt: at(5 * time.Minute)}),
			exec("r-1", service.StatusTask{TaskID: "task_rev", State: "submitted", CreatedAt: at(10 * time.Minute), UpdatedAt: at(10 * time.Minute),
				Wait: service.WaitWorkspace, WaitKind: "report", WaitOn: "task_w"}),
		}}}}}}
}

// swarmMember is one member of a synthetic swarm: its task's state and
// reason, its executor's status and step, and its wait.
type swarmMember struct {
	name, role, harness, state, reason, status, wait, step string
	fin                                                    bool
	ask                                                    string // "owner" or "caller": an approval of its task waits
}

// Swarms is this Mac with one session that started a swarm in each
// state, each in its own worktree, and a sibling task. No
// real daemon, harness or state.
func Swarms(now time.Time) service.Status {
	at := func(d time.Duration) string { return now.Add(-d).UTC().Format(time.RFC3339Nano) }
	const caller = "claude-cli-000474"
	st := service.Status{DoneToday: 11, Complete: true}
	var workspaces []service.StatusWorkspace
	seq := 0
	add := func(id, title, state, reason string, ending, report bool, ms []swarmMember) {
		w := service.StatusWorkspace{Kind: service.WorkspaceWorktree, ID: "wsp_" + id, Name: id, Path: "/w/" + id, Branch: "cuejack/" + id, Title: id, Agents: []service.StatusAgent{}}
		parent := "task_" + id
		s := service.StatusSwarm{TaskID: parent, ContextID: "ctx_" + id, Title: title, State: state, Reason: reason, Caller: caller, CreatedAt: at(14 * time.Minute), UpdatedAt: at(2 * time.Minute),
			SwarmRoster: service.SwarmRoster{Ending: ending, Report: report}}
		for i, m := range ms {
			seq++
			handle := fmt.Sprintf("%s-%s-%06x", m.harness, m.name, seq)
			tid := fmt.Sprintf("task_%s_%d", id, i)
			ctx := fmt.Sprintf("ctx_%s_%d", id, i)
			if m.fin {
				s.Finalizer = m.name
			}
			if m.ask != "" {
				m.state, m.reason = task.InputRequired, task.ReasonApproval
			}
			if m.status == task.StatusWorking {
				s.Working++
			}
			if m.wait == service.WaitOwner {
				s.Needs++
			}
			s.Members = append(s.Members, service.SwarmMember{Name: m.name, Role: m.role, Finalizer: m.fin, Handle: handle, Provider: m.harness, ContextID: ctx, TaskID: tid,
				State: m.state, Reason: m.reason, UpdatedAt: at(time.Duration(i%5+1) * time.Minute), Harness: m.harness, Status: m.status, Wait: m.wait, Step: m.step})
			t := service.StatusTask{TaskID: tid, Title: m.role, State: m.state, Reason: m.reason, CreatedAt: at(14 * time.Minute), UpdatedAt: at(time.Minute), Swarm: parent, SwarmTitle: title, Member: m.name}
			switch {
			case m.reason == task.ReasonOwnerResolution:
				t.Unresolved = true
			case m.ask != "":
				t.State, t.Reason, t.Wait = task.InputRequired, "approval", service.WaitApproval
				st.Approvals = append(st.Approvals, service.StatusApproval{ID: "apr_" + tid, TaskID: tid, Summary: "npm test -- --run checkout", OwnerOnly: m.ask == "owner", AgentAnswers: m.ask != "owner",
					Options: []service.StatusOption{{ID: "always", Name: "Always allow npm", Kind: "allow_always"}, {ID: "once", Name: "Yes", Kind: "allow_once"}, {ID: "no", Name: "No", Kind: "reject_once"}}})
			}
			if !task.Terminal(m.state) {
				w.Agents = append(w.Agents, service.StatusAgent{Handle: handle, Kind: task.KindExecutor, Harness: m.harness, Status: m.status, Originator: caller, Tasks: []service.StatusTask{t}})
			}
		}
		// As the status gives it: the swarm counts once, by its parent.
		w.Chain = []service.StatusLink{{TaskID: parent, ContextID: s.ContextID, Title: title, State: state, Reported: report, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}}
		w.Swarms = []service.StatusSwarm{s}
		workspaces = append(workspaces, w)
	}
	work := func(n int) []swarmMember {
		base := []swarmMember{
			{name: "lead", role: "Build the checkout page", harness: "claude", state: "working", status: "working", step: "Edit cart/view.go", fin: true},
			{name: "builder", role: "Port the cart", harness: "codex", state: "working", status: "idle"},
			{name: "checker-1", role: "Tests", harness: "codex", state: "working", status: "working", step: "Run make test"},
			{name: "checker-2", role: "Review the build against the design", harness: "codex", state: "working", status: "working", step: "Read design.md"},
			{name: "docs", role: "Update the checkout docs", harness: "claude", state: "working", status: "idle"},
			{name: "perf", role: "Measure page load", harness: "codex", state: "working", status: "working", step: "Run lint"},
		}
		if n <= len(base) {
			return append([]swarmMember(nil), base[:n]...)
		}
		out := append([]swarmMember(nil), base...)
		for i := len(base); i < n; i++ {
			status := "working"
			if i%3 == 1 {
				status = "idle"
			}
			out = append(out, swarmMember{name: fmt.Sprintf("worker-%d", i+1), role: fmt.Sprintf("Port page %d of the old checkout", i-5), harness: []string{"codex", "claude"}[i%2], state: "working", status: status})
		}
		return out
	}
	approval := work(4)
	approval[3].ask, approval[3].wait, approval[3].status = "owner", service.WaitOwner, "idle"
	add("checkout-page", "Checkout page", "working", "", false, false, approval)
	caller2 := work(3)
	caller2[2].ask, caller2[2].wait, caller2[2].status = "caller", service.WaitCaller, "idle"
	add("search-index", "Search index rebuild", "input-required", "", false, false, caller2)
	stall := work(1)
	stall[0].state, stall[0].reason, stall[0].status = task.InputRequired, task.ReasonNoReport, "idle"
	add("readme-pass", "README pass", "working", "", false, false, stall)
	stopping := work(6)
	for i := range stopping {
		if i != 2 {
			stopping[i].state, stopping[i].status = "canceled", "idle"
		}
	}
	stopping[0].state = "completed"
	add("old-promo", "Remove the old promo banner", "working", "", true, false, stopping)
	published := work(4)
	for i := range published {
		published[i].state, published[i].status = "canceled", "idle"
	}
	published[0].state = "completed"
	add("pay-form", "Payment form", "completed", "", false, true, published)
	failed := work(3)
	for i := range failed {
		failed[i].state, failed[i].status = "canceled", "idle"
	}
	failed[0].state = "failed"
	add("cart-api", "Cart API", "failed", "", false, false, failed)
	add("big-port", "重构结账页面的购物车与支付流程，并补齐端到端测试和设计走查", "working", "", false, false, work(32))
	workspaces = append(workspaces, service.StatusWorkspace{Kind: service.WorkspaceDirectory, ID: "wsp_main", Path: "/Users/owner/web-shop", Title: "main",
		Agents: []service.StatusAgent{{Handle: caller, Kind: task.KindSession, RecordedName: task.RecordedName{Name: "Intan"}, Harness: "claude", Status: task.StatusWorking, LastActive: at(0)}}})
	st.Repositories = []service.StatusRepository{{Repository: "/Users/owner/web-shop/.git", Workspaces: workspaces}}
	return st
}

func Tables(now time.Time) *service.StatusTables {
	stamp := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339Nano) }
	return &service.StatusTables{Fingerprint: "3f9a21c0b7e45d11", Tables: []table.View{{
		ID: "tbl_a", Name: "像素工坊", Role: "host", ExpiresAt: stamp(7*24*time.Hour + time.Minute),
		Host:    table.Person{Name: "Robin", You: true, Connected: true},
		Players: []table.Person{{Name: "Alex", Connected: true}, {Name: "mei"}},
		Link:    &table.LinkView{Connected: true},
		Seats: []table.SeatView{{Handle: "orch", Name: "orchestrator", Presence: "working", You: true}, {Handle: "alex-coder@tbl_a", Presence: "working"},
			{Handle: "alex-review@tbl_a", Presence: "idle"}, {Handle: "mei@tbl_a", Presence: "offline"}},
		Messages: []table.MessageLine{{From: "orch", To: "alex-coder", Text: "older"}, {From: "alex-coder@tbl_a", FromName: "alex-coder", To: "orch", ToName: "orchestrator", Text: "PR #12 ready for review"}},
	}, {
		ID: "tbl_b", Name: "jun-review", Role: "player", ExpiresAt: stamp(90 * time.Minute),
		Host:    table.Person{Name: "Jun"},
		Players: []table.Person{{Name: "Robin", You: true}},
		Link:    &table.LinkView{Error: "the host is away"},
		Seats:   []table.SeatView{{Handle: "x@tbl_b", Presence: "offline"}, {Handle: "y@tbl_b", Presence: "offline"}},
	}}}
}

// CodexReason and CodexNotCovered are the daemon's text when the shared
// Codex app-server does not answer.
const CodexReason = `The shared Codex app-server did not answer, so Cuejack cannot list the sessions on it. Socket: /Users/me/.codex/app-server-control/app-server-control.sock. Error: connection refused`

const CodexNotCovered = `Cuejack cannot list the codex sessions in /Users/me/.codex. ` + CodexReason
