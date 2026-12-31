package executor_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// A member's brief turn names its swarm: its name and role, the roster in
// order with each member's handle, provider, role, state and task, the
// finalizer, the rule for shared files and how to send, read and ask;
// no siblings list and no originator line.
func TestSwarmMemberFraming(t *testing.T) {
	tk := task.Task{ID: "tsk_2", ContextID: "ctx_2", Brief: "Build level 1"}
	roster := []task.Member{
		{Name: "modeler", Role: "hero model", Finalizer: true, ContextID: "ctx_1", Handle: "agy-aaaaaa", Provider: "antigravity", TaskID: "tsk_1", State: "completed"},
		{Name: "integrator", Role: "engine\nand tests", ContextID: "ctx_2", Handle: "claude-bbbbbb", Profile: "claude-impl", TaskID: "tsk_2", State: "submitted"},
	}
	text := executor.Compose(task.Framing{Task: tk, Brief: true, Swarm: &task.SwarmFrame{Name: "integrator", Role: "engine\nand tests", Finalizer: "modeler", Members: roster}})
	for _, want := range []string{
		"You are integrator, a member of a swarm",
		"Your role:\n~~~\nengine\nand tests\n~~~",
		"\n- modeler, agy-aaaaaa, provider antigravity, role \"hero model\", completed, task tsk_1, the finalizer\n",
		"\n- integrator, claude-bbbbbb, profile claude-impl, role \"engine and tests\", submitted, task tsk_2, you\n",
		"Agree with the other members who changes what before you edit shared files.",
		"with a member's name or handle, or with all",
		"call the task tool with its task id",
		"When you need the caller, send your question to the finalizer, modeler, by name.",
		"You hand in by message: send your results to the finalizer, modeler, by name, and to the members that need them; put large output in files and send the path. " +
			"Then end your turn and wait: a message wakes you in this task. Do not call task_done: Cuejack refuses it from a member that is not the finalizer.",
		"A member's message to you comes as a message to your task. To read a member's task, call the task tool with its task id.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("framing lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, executor.SiblingsLead) || strings.Contains(text, "Your originator") || strings.Contains(text, "use ask") ||
		strings.Contains(text, "Before your task_done") || strings.Contains(text, "handed in") {
		t.Fatalf("framing:\n%s", text)
	}
	fin := executor.Compose(task.Framing{Task: tk, Brief: true, Swarm: &task.SwarmFrame{Name: "modeler", Finalizer: "modeler", Members: roster}})
	if !strings.Contains(fin, "You are the finalizer") || !strings.Contains(fin, "ends the swarm") || !strings.Contains(fin, "use ask") ||
		!strings.Contains(fin, "Put the swarm's answer in the summary of your report: the caller reads it there, in its one notice of the swarm's end.") ||
		!strings.Contains(fin, "The members send you their results by message") ||
		strings.Contains(fin, "send your question to the finalizer") || strings.Contains(fin, "hand in by message") {
		t.Fatalf("finalizer's framing:\n%s", fin)
	}
}

// A member's message names its sender by member name and handle; a
// member's first turn leads with the brief, a wake turn with the message.
func TestSwarmMemberMessageNamesTheMember(t *testing.T) {
	tk := task.Task{ID: "tsk_2", ContextID: "ctx_2", Brief: "Build level 1"}
	roster := []task.Member{
		{Name: "modeler", Finalizer: true, ContextID: "ctx_1", Handle: "agy-aaaaaa", Provider: "antigravity", TaskID: "tsk_1", State: "working"},
		{Name: "integrator", ContextID: "ctx_2", Handle: "claude-bbbbbb", Profile: "claude-impl", TaskID: "tsk_2", State: "submitted"},
	}
	msg := task.Message{Text: "fix the tests", Sender: "agy-aaaaaa", SenderMember: "modeler", Thread: "thr_1", Hop: 1}
	first := executor.Compose(task.Framing{Task: tk, Brief: true, Messages: []task.Message{msg},
		Swarm: &task.SwarmFrame{Name: "integrator", Finalizer: "modeler", Members: roster}})
	if !strings.Contains(first, "Context: ctx_2\nBrief:\n~~~\nBuild level 1\n~~~\nMessage from member modeler (agy-aaaaaa) of your swarm") {
		t.Fatalf("first turn:\n%s", first)
	}
	wake := executor.Compose(task.Framing{Task: tk, Messages: []task.Message{msg}})
	if !strings.Contains(wake, "Context: ctx_2\nMessage from member modeler (agy-aaaaaa) of your swarm:\n~~~\nfix the tests\n~~~\nThread thr_1, message 1.") ||
		strings.Contains(wake, "Brief:") {
		t.Fatalf("wake turn:\n%s", wake)
	}
}

// A queued message to a swarm's parent that the finalizer's host holds
// says so on its receipt and its repeat, naming the finalizer and no
// member task or attempt; the finalizer reads it before its report is
// recorded, in the same attempt. The other member's task_done is refused
// by its host (it hands in by message), and the swarm's end cancels its
// task without a report.
func TestSwarmHeldFollowUpReceipt(t *testing.T) {
	e := newEnv(t)
	p := e.delegate("fake:report-on-go", func(in *service.DelegateRequest) {
		in.Profile = ""
		in.Members = service.MemberList{Set: true, Members: []service.MemberRequest{
			{Name: service.Of("builder"), Profile: service.Of("fake")}, {Name: service.Of("judge"), Profile: service.Of("fake")}}}
		in.Finalizer = service.Of("judge")
	})
	parent, err := e.store.Get(e.ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	fin, builder := parent.Swarm.Members[1].TaskID, parent.Swarm.Members[0].TaskID
	e.eventually("the builder's turn runs", func() bool {
		a, err := e.store.Attempts(e.ctx, builder)
		return err == nil && len(a) == 1 && a[0].Phase == task.PhaseRunning
	})
	var att string
	e.eventually("the finalizer's turn runs", func() bool {
		a, err := e.store.Attempts(e.ctx, fin)
		if err != nil || len(a) != 1 || a[0].Phase != task.PhaseRunning {
			return false
		}
		att = a[0].ID
		return true
	})
	e.shutdown()
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc := e.pausedService(store)
	var id string
	for _, try := range []string{"first", "repeat"} {
		m, err := svc.Message(e.ctx, service.Agent, p.ID,
			service.MessageRequest{Originator: "orig", Key: "k1", Text: "must be read before reporting", Delivery: task.DeliveryQueue})
		if err != nil || m.TaskID != p.ID || m.AttemptID != "" || !strings.HasPrefix(m.DeliveryNote, "Held for the finalizer's running turn") ||
			strings.Contains(m.DeliveryNote, att) || strings.Contains(m.DeliveryNote, fin) {
			store.Close()
			t.Fatalf("%s receipt = %+v %v", try, m, err)
		}
		id = m.ID
	}
	store.Close()
	e.goReport()
	e.daemon()
	e.wait(p, "completed", state(task.Completed))
	got, err := e.store.MessageByID(e.ctx, id)
	if err != nil || got.State != "sent" || got.AttemptID != att {
		t.Fatalf("message = %+v %v", got, err)
	}
	if a, err := e.store.Attempts(e.ctx, fin); err != nil || len(a) != 1 {
		t.Fatalf("finalizer's attempts = %+v %v", a, err)
	}
	if b, err := e.store.Get(e.ctx, builder); err != nil || b.State != task.Canceled || b.Result != nil {
		t.Fatalf("builder = %+v %v", b, err)
	}
	e.eventually("the builder's refusal logged", func() bool {
		return strings.Contains(strings.Join(e.reports(), "\n"), "You are a member of a swarm, not its finalizer")
	})
}
