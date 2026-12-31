package executor_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A question waits for the originator, survives a daemon restart, and the
// answer, checked against the form, reaches the same turn; a secret value
// reaches the adapter and leaves the ledger once the host holds it.
func TestQuestionAnswerRelayedAfterDaemonRestart(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:ask-secret")
	e.wait(tk, "question", state(task.InputRequired+"/"+task.ReasonQuestion))
	e.shutdown()
	e.daemon()
	n := e.notices()
	if kinds(n) != "question" || n[0].QuestionID == "" {
		t.Fatalf("notices after restart = %s", kinds(n))
	}
	q, err := e.svc.Question(e.ctx, service.Agent, "orig", n[0].QuestionID)
	if err != nil || len(q.Fields) != 2 || q.Fields[1].Name != "token" || !q.Fields[1].Secret || !q.Fields[1].Required {
		t.Fatalf("question = %+v %v", q, err)
	}
	answer := func(content string) (service.Question, error) {
		return e.svc.Answer(e.ctx, service.Agent, q.ID, service.AnswerRequest{Originator: "orig", Content: json.RawMessage(content), Reason: "the user gave it"})
	}
	if _, err := answer(`{"note":"no token"}`); service.CodeOf(err) != service.InvalidArgument || !strings.Contains(err.Error(), `"token": give a value`) {
		t.Fatalf("missing field = %v", err)
	}
	got, err := answer(`{"token":"s3cr3t-value","note":"plain"}`)
	if err != nil || strings.Contains(string(got.Content), "s3cr3t-value") {
		t.Fatalf("answer = %+v %v", got, err)
	}
	e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	if b, _ := os.ReadFile(filepath.Join(e.agent, "answers.log")); !strings.Contains(string(b), "s3cr3t-value") {
		t.Fatalf("adapter got %s", b)
	}
	if strings.Contains(e.logged.String(), "s3cr3t-value") {
		t.Fatal("the daemon log holds the secret")
	}
	for _, f := range []string{host.JournalFile, "host.log"} {
		b, err := os.ReadFile(filepath.Join(e.hostDir(tk), f))
		if err != nil || strings.Contains(string(b), "s3cr3t-value") {
			t.Fatalf("%s holds the secret (%v)", f, err)
		}
	}
	after, _ := e.svc.Question(e.ctx, service.Owner, "", q.ID)
	if after.State != "answered" || after.OutcomeBy != "link" || !after.Relayed {
		t.Fatalf("question after relay = %+v", after)
	}
}

// A form of an ended turn stays pending; the task's cancel reaches it as
// a cancel answer at the adapter.
func TestTaskCancelReachesAnEndedTurnsQuestion(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:ask-abandon")
	e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	qs, err := e.svc.Questions(e.ctx, service.Agent, "orig", "", false)
	if err != nil || len(qs.Questions) != 1 {
		t.Fatalf("questions = %+v %v", qs, err)
	}
	if page, _ := e.svc.Tasks(e.ctx, service.Agent, service.TasksQuery{Originator: "orig"}); page.Tasks[0].QuestionID != qs.Questions[0].ID {
		t.Fatalf("task line = %+v", page.Tasks[0])
	}
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	e.eventuallyAnswered(`{"action":"cancel"}`)
	e.eventually("relayed", func() bool {
		q, _ := e.svc.Question(e.ctx, service.Owner, "", qs.Questions[0].ID)
		return q.State == "answered" && q.OutcomeBy == "cancel"
	})
}

// Closing the context of a task whose URL question waits settles the
// question; a later answer is refused.
func TestClosedSessionQuestionEndToEnd(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:ask-url")
	e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	qs, err := e.svc.Questions(e.ctx, service.Agent, "orig", "", false)
	if err != nil || len(qs.Questions) != 1 {
		t.Fatalf("questions = %+v %v", qs, err)
	}
	if _, err := e.svc.Cancel(e.ctx, service.Agent, tk.ID, service.CancelRequest{Originator: "orig", Reason: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, tk.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(tk)
	if _, err := e.svc.Answer(e.ctx, service.Agent, qs.Questions[0].ID, service.AnswerRequest{Originator: "orig", Decline: true, Reason: "late"}); err == nil {
		t.Fatal("an answer to a question of a closed session was taken")
	}
	q, _ := e.svc.Question(e.ctx, service.Owner, "", qs.Questions[0].ID)
	if q.State == "pending" {
		t.Fatalf("question after close = %+v", q)
	}
}

func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	testenv.Eventually(e.t, what, 20*time.Second, ok)
}

// eventuallyAnswered waits until the fake adapter logged the answer.
func (e *env) eventuallyAnswered(answer string) {
	e.t.Helper()
	e.eventually("answer "+answer, func() bool {
		b, _ := os.ReadFile(filepath.Join(e.agent, "answers.log"))
		return strings.Contains(string(b), answer)
	})
}

// A form of an ended turn on a completed task whose host died while the
// daemon was down is recovered: the host comes back, the question is lost,
// no turn starts, and an answer is refused.
func TestQuestionOfACompletedTaskRecoversItsHost(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:ask-abandon-secret")
	e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	qs, err := e.svc.Questions(e.ctx, service.Agent, "orig", "", false)
	if err != nil || len(qs.Questions) != 1 {
		t.Fatalf("questions = %+v %v", qs, err)
	}
	if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report finish"}); err != nil {
		t.Fatal(err)
	}
	e.wait(tk, "completed", state(task.Completed))
	dir := e.hostDir(tk)
	e.shutdown()
	e.killOwned()
	e.eventually("host gone", func() bool { running, _ := host.Running(dir); return !running })
	e.daemon()
	e.eventually("question lost", func() bool {
		q, _ := e.svc.Question(e.ctx, service.Owner, "", qs.Questions[0].ID)
		return q.State == "lost"
	})
	if _, err := e.svc.Answer(e.ctx, service.Agent, qs.Questions[0].ID, service.AnswerRequest{Originator: "orig",
		Content: json.RawMessage(`{"token":"STRANDED","note":"plain"}`), Reason: "given"}); err == nil {
		t.Fatal("an answer to a lost question was taken")
	}
	if n := e.prompts("Cuejack task: " + tk.ID); n != 2 {
		t.Fatalf("prompts = %d: recovery started a turn", n)
	}
}

// Through the service, an integer secret that differs beyond float64 is a
// different answer.
func TestNumericSecretThroughTheService(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:ask-secret-int")
	e.wait(tk, "question", state(task.InputRequired+"/"+task.ReasonQuestion))
	qs, err := e.svc.Questions(e.ctx, service.Agent, "orig", "", false)
	if err != nil || len(qs.Questions) != 1 {
		t.Fatalf("questions = %+v %v", qs, err)
	}
	in := service.AnswerRequest{Originator: "orig", Content: json.RawMessage(`{"token":9007199254740992,"note":"plain"}`), Reason: "given"}
	// A refused field is named with what it takes, never with its value.
	bad := in
	bad.Content = json.RawMessage(`{"token":"hunter2"}`)
	var refused *service.Error
	if _, err := e.svc.Answer(e.ctx, service.Agent, qs.Questions[0].ID, bad); !errors.As(err, &refused) || refused.Field == nil ||
		*refused.Field != (service.FieldRefusal{Position: 1, Name: "token", Problem: "give a whole number"}) || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("a refused field = %v", err)
	}
	if _, err := e.svc.Answer(e.ctx, service.Agent, qs.Questions[0].ID, in); err != nil {
		t.Fatal(err)
	}
	e.eventuallyAnswered("9007199254740992")
	if _, err := e.svc.Answer(e.ctx, service.Agent, qs.Questions[0].ID, in); err != nil {
		t.Fatalf("repeat = %v", err)
	}
	in.Content = json.RawMessage(`{"token":9007199254740993,"note":"plain"}`)
	if _, err := e.svc.Answer(e.ctx, service.Agent, qs.Questions[0].ID, in); service.CodeOf(err) != service.Conflict {
		t.Fatalf("a different integer secret = %v", err)
	}
}

// An accept recorded while the daemon is down reaches a live host on
// restart; with the host dead, it is lost, never marked relayed, noticed
// as not delivered, and neither case starts a turn.
func TestAnswerRecordedBeforeRelayAcrossRestart(t *testing.T) {
	for _, dead := range []bool{false, true} {
		t.Run(map[bool]string{false: "live-host", true: "dead-host"}[dead], func(t *testing.T) {
			e := newEnv(t)
			tk := e.delegate("fake:ask-abandon-secret")
			e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
			qs, err := e.svc.Questions(e.ctx, service.Agent, "orig", "", false)
			if err != nil || len(qs.Questions) != 1 {
				t.Fatalf("questions = %+v %v", qs, err)
			}
			if _, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "fake:report finish"}); err != nil {
				t.Fatal(err)
			}
			e.wait(tk, "completed", state(task.Completed))
			c, err := e.store.Context(e.ctx, tk.ContextID)
			if err != nil {
				t.Fatal(err)
			}
			dir := e.hostDir(tk)
			e.shutdown()
			// The daemon's crash window: the answer is committed, not relayed.
			s, err := task.Open(filepath.Join(e.root, "tasks.db"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.AnswerQuestion(e.ctx, task.Answer{ID: qs.Questions[0].ID, Originator: "orig", Action: "accept",
				Content: json.RawMessage(`{"token":"[secret]","note":"plain"}`), Secret: json.RawMessage(`{"token":"SYNTHETIC-SECRET"}`), Reason: "given"}); err != nil {
				t.Fatal(err)
			}
			s.Close()
			if dead {
				e.killOwned()
				e.eventually("host gone", func() bool { running, _ := host.Running(dir); return !running })
			}
			e.daemon()
			want := map[bool]string{false: "answered", true: "lost"}[dead]
			e.eventually("question settled", func() bool {
				q, _ := e.svc.Question(e.ctx, service.Agent, "orig", qs.Questions[0].ID)
				return q.State == want
			})
			q, _ := e.svc.Question(e.ctx, service.Agent, "orig", qs.Questions[0].ID)
			if !dead {
				e.eventuallyAnswered("SYNTHETIC-SECRET")
			}
			if q.Relayed == dead {
				t.Fatalf("relayed = %v with the host %s", q.Relayed, want)
			}
			if controls, err := e.store.Controls(e.ctx, c.SessionID); err != nil || len(controls.Answers) != 0 {
				t.Fatalf("controls = %+v %v", controls.Answers, err)
			}
			if dead {
				var noticed bool
				for _, n := range e.notices() {
					noticed = noticed || (n.QuestionID == q.ID && strings.Contains(n.Detail, "Your answer was not delivered"))
				}
				if !noticed {
					t.Fatalf("notices = %+v", e.notices())
				}
			}
			if e.prompts("Cuejack task: "+tk.ID) != 2 || len(e.task(tk.ID).Attempts) != 2 {
				t.Fatal("recovery started a turn")
			}
		})
	}
}

// A tool call fails with a secret answer in its output.
func TestIdleDoesNotCarrySecretAnswer(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:ask-secret-echo")
	e.wait(tk, "question", state(task.InputRequired+"/"+task.ReasonQuestion))
	n := e.notices()
	if len(n) == 0 || n[0].QuestionID == "" {
		t.Fatalf("notices = %s", kinds(n))
	}
	if _, err := e.svc.Answer(e.ctx, service.Agent, n[0].QuestionID, service.AnswerRequest{Originator: "orig",
		Content: json.RawMessage(`{"token":"s3cr3t-echo","note":"plain"}`), Reason: "the user gave it"}); err != nil {
		t.Fatal(err)
	}
	d := e.wait(tk, "idle", state(task.InputRequired+"/"+task.ReasonNoReport))
	want := "The turn ended without a report. Every tool call in this turn failed (1 of 1). The task's activity shows the error. " +
		"A text message can start a new turn. Once that turn's attempt is the task's current one, a report from this turn no longer decides the task."
	if d.ReasonDetail != want {
		t.Fatalf("view = %q", d.ReasonDetail)
	}
	for _, x := range e.notices() {
		if strings.Contains(x.Detail, "s3cr3t-echo") {
			t.Fatalf("the %s notice holds the answer", x.Kind)
		}
	}
}
