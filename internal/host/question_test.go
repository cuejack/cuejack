package host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/redact"
)

// answers reads the fake agent's answers.log: what the adapter received.
func (e *env) answers() []string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "answers.log"))
	return strings.Fields(strings.ReplaceAll(string(b), "error ", "error_"))
}

func (e *env) question(id string) host.QuestionView {
	e.t.Helper()
	var q host.QuestionView
	if err := e.call(host.MethodQuestion, host.QuestionParams{QuestionID: id}, &q); err != nil {
		e.t.Fatalf("question %s: %v", id, err)
	}
	return q
}

func (e *env) waitQuestions(n int) host.Hello {
	e.t.Helper()
	var h host.Hello
	e.eventually("questions", func() bool { var err error; h, err = e.hello(); return err == nil && len(h.Questions) == n })
	return h
}

// The host advertises form and URL elicitation, holds a question with its
// request verbatim, and relays an answer once; a repeat returns it, another
// answer conflicts, and a control for another attempt is stale.
func TestQuestionRoundTrip(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-q-1", "fake:ask")
	h := e.waitQuestions(1)
	if s := h.Questions[0]; s.QuestionID != "que_1" || s.Mode != "form" || s.Summary != "Which color?" || s.RequestBytes == 0 {
		t.Fatalf("hello = %+v", s)
	}
	caps, _ := os.ReadFile(filepath.Join(e.agent, "client_capabilities.json"))
	if !strings.Contains(string(caps), `"elicitation":{"form":{},"url":{}}`) {
		t.Fatalf("capabilities = %s", caps)
	}
	if q := e.question("que_1"); q.State != "pending" || !strings.Contains(string(q.Request), `"question_0"`) {
		t.Fatalf("question = %+v", q)
	}
	stale := host.AnswerParams{Control: ctl("task-1", "att-2"), QuestionID: "que_1", Action: "accept", Content: json.RawMessage(`{"question_0":"red"}`)}
	if _, err := e.call2(host.MethodAnswer, stale); err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("stale answer = %v", err)
	}
	p := host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "accept", Content: json.RawMessage(`{"question_0":"red"}`)}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if got := e.answers(); len(got) != 1 || got[0] != `{"action":"accept","content":{"question_0":"red"}}` {
		t.Fatalf("adapter got %v", got)
	}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatalf("repeat = %v", err)
	}
	p.Action, p.Content = "decline", nil
	if _, err := e.call2(host.MethodAnswer, p); err == nil || !strings.Contains(err.Error(), "answered") {
		t.Fatalf("second answer = %v", err)
	}
	if a := e.last(host.RecQuestionAnswered); a["by"] != "link" || a["action"] != "accept" {
		t.Fatalf("answer record = %v", a)
	}
}

// Cancel answers a pending question cancel, and the turn ends cancelled.
func TestCancelWithPendingQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-cq-1", "fake:ask")
	e.waitQuestions(1)
	if _, err := e.call2(host.MethodCancel, ctl("task-1", "att-1")); err != nil {
		t.Fatal(err)
	}
	if v := e.phase(host.PhaseCancelled); v.StopReason != "cancelled" {
		t.Fatalf("turn = %+v", v)
	}
	if a := e.last(host.RecQuestionAnswered); a["by"] != "cancel" || a["action"] != "cancel" {
		t.Fatalf("answer record = %v", a)
	}
	if got := e.answers(); len(got) != 1 || got[0] != `{"action":"cancel"}` {
		t.Fatalf("adapter got %v", got)
	}
}

// A question pending when the host dies is lost after the restart, never
// answered.
func TestQuestionLostOnHostRestart(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-ql-1", "fake:ask")
	e.waitQuestions(1)
	e.killHost()
	e.start()
	settled(e)
	if q := e.question("que_1"); q.State != "lost" {
		t.Fatalf("question = %+v", q)
	}
	if e.count(host.RecQuestionAnswered) != 0 {
		t.Fatalf("a lost question was answered:\n%s", e.dump())
	}
}

// The adapter withdraws a question at once (codex-acp with no
// autoResolutionMs): the journal says the adapter withdrew it, and the host
// answers the JSON-RPC error the Claude SDK waits for.
func TestQuestionWithdrawnByAdapter(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-qw-1", "fake:ask-withdraw=0")
	e.phase(host.PhaseEnded)
	w := e.last(host.RecQuestionWithdrawn)
	if w["by"] != host.ByAdapter || !strings.Contains(w["reason"].(string), "adapter withdrew") {
		t.Fatalf("withdrawal = %v", w)
	}
	if got := e.answers(); len(got) != 1 || got[0] != "error_-32800" {
		t.Fatalf("adapter got %v", got)
	}
}

// A turn's end never answers a question: a request-scoped form and a URL
// question both stay pending after it and are answered later against
// their own attempt.
func TestTurnEndNeverAnswersAQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-qe-1", "fake:ask-abandon")
	e.phase(host.PhaseEnded)
	if q := e.question("que_1"); q.State != "pending" || len(e.answers()) != 0 {
		t.Fatalf("form after the turn end = %+v, adapter got %v", q, e.answers())
	}

	e.mustPrompt("task-1", "att-2", "nonce-qe-2", "fake:ask-url")
	e.phase(host.PhaseEnded)
	if q := e.question("que_2"); q.State != "pending" || q.Mode != "url" {
		t.Fatalf("url question = %+v", q)
	}
	if q := e.question("que_1"); q.State != "pending" {
		t.Fatalf("the next turn's end answered the form: %+v", q)
	}
	p := host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "decline"}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatal(err)
	}
	e.eventually("form answer", func() bool { return len(e.answers()) == 1 })
	if got := e.answers(); got[0] != `{"action":"decline"}` {
		t.Fatalf("adapter got %v", got)
	}
	p = host.AnswerParams{Control: ctl("task-1", "att-2"), QuestionID: "que_2", Action: "accept"}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatal(err)
	}
	e.eventually("completed", func() bool { return e.count(host.RecQuestionCompleted) == 1 })
	if q := e.question("que_2"); q.State != "completed" || q.Action != "accept" {
		t.Fatalf("url question = %+v", q)
	}
	if e.count(host.RecQuestionWithdrawn) != 0 {
		t.Fatalf("a question was withdrawn:\n%s", e.dump())
	}
}

// The cancel of a task reaches a question of its ended turn as a cancel
// answer by "cancel"; a repeat returns it, an answer after it conflicts.
func TestTaskCancelAnswersAnEndedTurnsQuestion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-qc-1", "fake:ask-abandon")
	e.phase(host.PhaseEnded)
	p := host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "cancel"}
	for range 2 {
		if _, err := e.call2(host.MethodAnswer, p); err != nil {
			t.Fatal(err)
		}
	}
	if a := e.last(host.RecQuestionAnswered); a["by"] != "cancel" || a["action"] != "cancel" {
		t.Fatalf("answer record = %v", a)
	}
	e.eventually("cancel answer", func() bool { return len(e.answers()) == 1 })
	p.Action = "decline"
	if _, err := e.call2(host.MethodAnswer, p); err == nil {
		t.Fatal("an answer after the cancel was taken")
	}
}

// A retry with a different secret value is a different answer, not a
// repeat.
func TestChangedSecretConflicts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-qx-1", "fake:ask-secret")
	e.waitQuestions(1)
	p := host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "accept", Content: json.RawMessage(`{"token":"first","note":"plain"}`)}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatalf("repeat = %v", err)
	}
	p.Content = json.RawMessage(`{"token":"different","note":"plain"}`)
	if _, err := e.call2(host.MethodAnswer, p); err == nil || !strings.Contains(err.Error(), "answered") {
		t.Fatalf("changed secret = %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(e.dir, host.JournalFile)); strings.Contains(string(b), "first") {
		t.Fatal("the journal holds the secret")
	}
}

// A form outside the ACP rules, or over the bound, is recorded as refused
// with its reason and answered invalid params; nothing is held. The test
// waits for the answers the adapter got, not for the turn's end: that also
// covers the turn end's process listing (a ps start, up to psTimeout under
// load), which this rule does not concern.
func TestQuestionRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-qr-1", "fake:ask-refused")
	e.eventually("two answers", func() bool { return len(e.answers()) == 2 })
	if got := e.answers(); got[0] != "error_-32602" || got[1] != "error_-32602" {
		t.Fatalf("adapter got %v", got)
	}
	if n := e.count(host.RecQuestionRefused); n != 2 {
		t.Fatalf("refusals = %d:\n%s", n, e.dump())
	}
	if q := e.question("que_1"); q.State != "refused" || !strings.Contains(q.Reason, "nested object") {
		t.Fatalf("nested = %+v", q)
	}
	if q := e.question("que_2"); q.State != "refused" || !strings.Contains(q.Reason, "bound") || len(q.Message) > 1024 {
		t.Fatalf("big = %+v", q)
	}
	if h, _ := e.hello(); len(h.Questions) != 0 {
		t.Fatalf("a refused question is held: %+v", h.Questions)
	}
}

// A secret field's value reaches the adapter and nothing else: not the
// journal, the host log or the view.
func TestSecretNeverJournaled(t *testing.T) {
	t.Parallel()
	// The mark's key in any case hides the value.
	for _, key := range []string{"isSecret", "IsSecret", "ISSECRET"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			secretNeverJournaled(t, key)
		})
	}
}

func secretNeverJournaled(t *testing.T, key string) {
	e := newEnv(t, nil)
	e.start("FAKE_ACP_SECRET_KEY=" + key)
	e.mustPrompt("task-1", "att-1", "nonce-qs-1", "fake:ask-secret")
	e.waitQuestions(1)
	p := host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "accept",
		Content: json.RawMessage(`{"token":"s3cr3t-value","note":"plain"}`)}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if got := e.answers(); len(got) != 1 || !strings.Contains(got[0], "s3cr3t-value") {
		t.Fatalf("adapter got %v", got)
	}
	for _, f := range []string{host.JournalFile, "host.log"} {
		if b, _ := os.ReadFile(filepath.Join(e.dir, f)); strings.Contains(string(b), "s3cr3t-value") {
			t.Fatalf("%s holds the secret", f)
		}
	}
	q := e.question("que_1")
	if !strings.Contains(string(q.Content), redact.Mark) || !strings.Contains(string(q.Content), "plain") {
		t.Fatalf("view = %s", q.Content)
	}
	// The same answer again is a repeat, not a conflict.
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatalf("repeat = %v", err)
	}
}

// A question and a permission request wait together; each is answered on
// its own.
func TestQuestionBesideApproval(t *testing.T) {
	t.Parallel()
	e := newEnv(t, nil)
	e.start()
	e.mustPrompt("task-1", "att-1", "nonce-qa-1", "fake:ask-permit")
	e.eventually("both", func() bool { h, _ := e.hello(); return len(h.Questions) == 1 && len(h.Approvals) == 1 })
	if _, err := e.call2(host.MethodDecide, host.DecideParams{Control: ctl("task-1", "att-1"), ApprovalID: "apr_1", OptionID: "allow"}); err != nil {
		t.Fatal(err)
	}
	if h, _ := e.hello(); len(h.Questions) != 1 {
		t.Fatalf("the decision touched the question: %+v", h.Questions)
	}
	p := host.AnswerParams{Control: ctl("task-1", "att-1"), QuestionID: "que_1", Action: "decline"}
	if _, err := e.call2(host.MethodAnswer, p); err != nil {
		t.Fatal(err)
	}
	e.phase(host.PhaseEnded)
	if got := e.answers(); len(got) != 1 || got[0] != `{"action":"decline"}` {
		t.Fatalf("adapter got %v", got)
	}
}
