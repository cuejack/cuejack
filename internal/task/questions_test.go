package task

import (
	"encoding/json"
	"strings"
	"testing"
)

func (f *fixture) ask(ses string, a *Attempt, kind string, o ObservedQuestion) {
	f.observe(ses, Observation{Kind: kind, Turn: f.turnOf(a), Question: &o})
}

// A question waits like an approval: one row per host question, a notice
// to the originator, input-required(question) until an answer; only the
// owner answers after escalation, and answers are immutable.
func TestQuestionRoundTrip(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	form := ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?", Request: raw(map[string]any{"mode": "form"})}
	f.ask(ses, a, ObsQuestion, form)
	f.ask(ses, a, ObsQuestion, form) // replayed journal record
	f.state(task.ID, InputRequired+"/"+ReasonQuestion)
	n := f.notices()
	if kinds(n) != "question " || n[0].QuestionID == "" {
		t.Fatalf("notices = %s %+v", kinds(n), n)
	}
	q, err := f.s.Question(f.ctx, "orig", n[0].QuestionID)
	if err != nil || q.State != "pending" || q.Message != "Which color?" || !strings.Contains(string(q.Request), "form") {
		t.Fatalf("question = %+v %v", q, err)
	}
	answer := func(in Answer) (Question, error) { in.ID = q.ID; return f.s.AnswerQuestion(f.ctx, in) }
	_, err = answer(Answer{Originator: "other", Action: "decline", Reason: "no"})
	must(t, err, ErrNotFound)
	_, err = answer(Answer{Originator: "orig", Action: "maybe", Reason: "no"})
	must(t, err, ErrInvalid)
	if _, err := answer(Answer{Originator: "orig", Escalate: true, Reason: "the owner knows"}); err != nil {
		t.Fatal(err)
	}
	if got, err := answer(Answer{Originator: "orig", Escalate: true}); err != nil || got.EscalationReason != "the owner knows" {
		t.Fatal("escalated again without the reason", got.EscalationReason, err)
	}
	if waiting, _ := f.s.WaitingQuestions(f.ctx, "orig", []string{task.ID}); len(waiting) != 0 {
		t.Fatalf("an escalated question is offered to the agent: %v", waiting)
	}
	_, err = answer(Answer{Originator: "orig", Action: "decline", Reason: "no"})
	must(t, err, ErrDenied)
	content := json.RawMessage(`{"question_0":"red"}`)
	got, err := answer(Answer{Owner: true, Action: "accept", Content: content, Reason: "red it is"})
	if err != nil || got.Action != "accept" || got.AnsweredBy != "owner" {
		t.Fatalf("owner answer = %+v %v", got, err)
	}
	if _, err := answer(Answer{Owner: true, Action: "accept", Content: json.RawMessage(`{ "question_0": "red" }`), Reason: "red it is"}); err != nil {
		t.Fatal("repeated answer", err)
	}
	// A repeat may leave its reason out; another reason is another answer.
	if got, err := answer(Answer{Owner: true, Action: "accept", Content: content}); err != nil || got.Reason != "red it is" {
		t.Fatal("repeated without the reason", got.Reason, err)
	}
	_, err = answer(Answer{Owner: true, Action: "accept", Content: content, Reason: "other"})
	must(t, err, ErrConflict)
	_, err = answer(Answer{Owner: true, Action: "decline", Reason: "changed my mind"})
	must(t, err, ErrConflict)
	f.state(task.ID, Working)
	c, _ := f.s.Controls(f.ctx, ses)
	if len(c.Answers) != 1 || c.Answers[0].HostID != "que_1" || string(c.Answers[0].Content) != string(content) {
		t.Fatalf("controls = %+v", c.Answers)
	}
	f.ask(ses, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "accept", By: "link"})
	if c, _ := f.s.Controls(f.ctx, ses); len(c.Answers) != 0 {
		t.Fatal("an answer the host holds is relayed again")
	}
	if q, _ := f.s.Question(f.ctx, "", q.ID); q.State != "answered" || q.Outcome != "accept" || q.OutcomeBy != "link" {
		t.Fatalf("question = %+v", q)
	}
}

// Approval first: a task with both waits shows approval, then question
// once the approval is decided, then working.
func TestWaitPrecedence(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Q"})
	f.state(task.ID, InputRequired+"/"+ReasonQuestion)
	f.observe(ses, Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1",
		ToolCall: raw(map[string]string{"toolCallId": "c1"}), Options: raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})}})
	f.state(task.ID, InputRequired+"/"+ReasonApproval)
	f.observe(ses, Observation{Kind: ObsApprovalDecided, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: "apr_1", Outcome: "selected", OptionID: "allow", By: "link"}})
	f.state(task.ID, InputRequired+"/"+ReasonQuestion)
	f.ask(ses, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "cancel", By: "cancel"})
	f.state(task.ID, Working)
}

// A secret value is kept only until the host holds the answer; views
// carry the redacted content.
func TestSecretScrubbedAfterRelay(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Token?", Secret: []string{"token"}})
	n := f.notices()
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: n[0].QuestionID, Originator: "orig", Action: "accept",
		Content: json.RawMessage(`{"token":"[secret]"}`), Secret: json.RawMessage(`{"token":"s3cr3t"}`), Reason: "the user gave it"}); err != nil {
		t.Fatal(err)
	}
	q, _ := f.s.Question(f.ctx, "", n[0].QuestionID)
	if strings.Contains(string(q.Content), "s3cr3t") || len(q.Secret) != 0 || q.SecretFields[0] != "token" {
		t.Fatalf("view = %+v", q)
	}
	c, _ := f.s.Controls(f.ctx, ses)
	if len(c.Answers) != 1 || string(c.Answers[0].Secret) != `{"token":"s3cr3t"}` {
		t.Fatalf("controls = %+v", c.Answers)
	}
	if err := f.s.MarkAnswerRelayed(f.ctx, n[0].QuestionID); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM questions WHERE secret IS NOT NULL OR instr(COALESCE(content,''),'s3cr3t')>0`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("secret kept: %d %v", left, err)
	}
}

// A refused question and one the adapter withdrew are noticed with what
// happened; neither leaves the task waiting.
func TestQuestionEndsAreNoticed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestionRefused, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Nested?", Refusal: `field "addr" is a nested object`})
	f.state(task.ID, Working)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_2", Mode: "form", Message: "Q"})
	f.ask(ses, a, ObsQuestionWithdrawn, ObservedQuestion{HostID: "que_2", By: "adapter", Reason: "the executor's adapter withdrew the question", AfterMillis: 3})
	f.state(task.ID, Working)
	n := f.notices()
	if kinds(n) != "question question " {
		t.Fatalf("notices = %s", kinds(n))
	}
	if !strings.Contains(n[0].Detail, "refused") || !strings.Contains(n[0].Detail, "nested object") {
		t.Fatalf("refusal notice = %q", n[0].Detail)
	}
	if !strings.Contains(n[1].Detail, "adapter withdrew this question after 3 ms") {
		t.Fatalf("withdrawal notice = %q", n[1].Detail)
	}
	if q, _ := f.s.Question(f.ctx, "", n[0].QuestionID); q.State != "refused" {
		t.Fatalf("refused = %+v", q)
	}
}

// Only the owner accepts a URL question; an agent may decline it.
func TestURLQuestionAcceptIsOwnerOnly(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "url", Message: "Sign in", URL: "https://example.invalid/"})
	n := f.notices()
	if !strings.Contains(n[0].Detail, "open a link") {
		t.Fatalf("notice = %q", n[0].Detail)
	}
	_, err := f.s.AnswerQuestion(f.ctx, Answer{ID: n[0].QuestionID, Originator: "orig", Action: "accept", Reason: "go"})
	must(t, err, ErrOwnerOnlyURL)
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: n[0].QuestionID, Originator: "orig", Action: "decline", Reason: "not now"}); err != nil {
		t.Fatal(err)
	}
}

// A refused question with a mode the ledger does not know is kept with its
// refusal and never stops the import.
func TestRefusedUnknownModeImports(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestionRefused, ObservedQuestion{HostID: "que_1", Mode: "bogus", Message: "Q", Refusal: `mode "bogus" is not form or url`})
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_2", Mode: "form", Message: "next"})
	qs, _, err := f.s.Questions(f.ctx, "", 0, true)
	if err != nil || len(qs) != 2 || qs[0].State != "refused" || qs[0].Mode != "" || !strings.Contains(qs[0].Refusal, "bogus") {
		t.Fatalf("questions = %+v %v", qs, err)
	}
}

// A retry with a different secret value is a different answer.
func TestChangedSecretAnswerConflicts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Token?", Secret: []string{"token"}})
	in := Answer{ID: f.notices()[0].QuestionID, Originator: "orig", Action: "accept", Content: json.RawMessage(`{"token":"[secret]"}`),
		Secret: json.RawMessage(`{"token":"first"}`), Reason: "the user gave it"}
	if _, err := f.s.AnswerQuestion(f.ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AnswerQuestion(f.ctx, in); err != nil {
		t.Fatalf("repeat = %v", err)
	}
	in.Secret = json.RawMessage(`{"token":"different"}`)
	_, err := f.s.AnswerQuestion(f.ctx, in)
	must(t, err, ErrConflict)
	var leaked int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM questions WHERE instr(COALESCE(answer_digest,''),'first')>0`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("digest holds the value: %d %v", leaked, err)
	}
}

// A URL question the executor completes before an answer settles like any
// end: its notice goes, the task stops waiting, and the end is noticed.
func TestCompletedPendingQuestionSettles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "url", Message: "Sign in", URL: "https://example.invalid/"})
	f.state(task.ID, InputRequired+"/"+ReasonQuestion)
	f.ask(ses, a, ObsQuestionCompleted, ObservedQuestion{HostID: "que_1"})
	f.state(task.ID, Working)
	n := f.notices()
	if len(n) != 1 || !strings.Contains(n[0].Detail, "link flow of this question finished") {
		t.Fatalf("notices = %+v", n)
	}
}

// The task's cancel answers its questions cancel, those of ended turns too,
// and one that comes after the cancel at once.
func TestTaskCancelAnswersItsQuestions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Q"})
	f.idle(ses, a)
	if _, err := f.s.Cancel(f.ctx, CancelRequest{Originator: "orig", TaskID: task.ID, Reason: "not needed"}); err != nil {
		t.Fatal(err)
	}
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_2", Mode: "url", Message: "Late", URL: "https://example.invalid/", OutsideTurn: true})
	c, _ := f.s.Controls(f.ctx, ses)
	if len(c.Answers) != 2 || c.Answers[0].Action != "cancel" || c.Answers[0].AnsweredBy != "cancel" || c.Answers[1].Action != "cancel" {
		t.Fatalf("answers = %+v", c.Answers)
	}
	if strings.Contains(kinds(f.notices()), "question") {
		t.Fatalf("a canceled question still asks: %s", kinds(f.notices()))
	}
}

// The final close of a session settles its pending questions lost, clears
// their secrets and notices them; an answer after it is refused.
func TestSessionCloseSettlesQuestions(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.report(ses, a, "succeeded", false)
	f.idle(ses, a)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Token?", Secret: []string{"token"}, OutsideTurn: true})
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_2", Mode: "form", Message: "Other?", Secret: []string{"token"}, OutsideTurn: true})
	qs, _, _ := f.s.Questions(f.ctx, "orig", 0, false)
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: qs[1].ID, Originator: "orig", Action: "accept", Content: json.RawMessage(`{"token":"[secret]"}`),
		Secret: json.RawMessage(`{"token":"never-relayed"}`), Reason: "given"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CloseContext(f.ctx, "orig", task.ContextID); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.AnswerQuestion(f.ctx, Answer{ID: qs[0].ID, Originator: "orig", Action: "decline", Reason: "late"})
	must(t, err, ErrSessionClosed)
	if err := f.s.MarkClosed(f.ctx, ses); err != nil {
		t.Fatal(err)
	}
	var pending, secrets int
	if err := f.s.db.QueryRow(`SELECT count(*) FILTER (WHERE state='pending'), count(*) FILTER (WHERE secret IS NOT NULL) FROM questions`).Scan(&pending, &secrets); err != nil ||
		pending != 0 || secrets != 0 {
		t.Fatalf("after close: %d pending, %d secrets, %v", pending, secrets, err)
	}
	var unanswered, unrelayed int
	for _, n := range f.notices() {
		switch {
		case n.Kind == NoticeQuestion && strings.Contains(n.Detail, "session closed before an answer"):
			unanswered++
		case n.Kind == NoticeQuestion && strings.Contains(n.Detail, "before its host acknowledged your answer; whether the executor got it is not known"):
			unrelayed++
		}
	}
	if unanswered != 1 || unrelayed != 1 {
		t.Fatalf("notices = %+v", f.notices())
	}
}

func TestSecureDeleteOnEveryConnection(t *testing.T) {
	t.Parallel()
	path := freshPath(t)
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var on int
		if err := s.db.QueryRow(`PRAGMA secure_delete`).Scan(&on); err != nil || on != 1 {
			t.Fatalf("secure_delete = %d %v", on, err)
		}
		s.Close()
	}
}

// A close after the host acknowledged an answer says only that: not that
// the executor never got it.
func TestCloseNoticeSaysWhatTheEvidenceShows(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Q", OutsideTurn: true})
	qs, _, _ := f.s.Questions(f.ctx, "orig", 0, false)
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: qs[0].ID, Originator: "orig", Action: "decline", Reason: "given"}); err != nil {
		t.Fatal(err)
	}
	if err := f.s.MarkAnswerRelayed(f.ctx, qs[0].ID); err != nil {
		t.Fatal(err)
	}
	f.report(ses, a, "succeeded", false)
	f.idle(ses, a)
	if _, err := f.s.CloseContext(f.ctx, "orig", task.ContextID); err != nil {
		t.Fatal(err)
	}
	if err := f.s.MarkClosed(f.ctx, ses); err != nil {
		t.Fatal(err)
	}
	var said bool
	for _, n := range f.notices() {
		if strings.Contains(n.Detail, "never got") {
			t.Fatalf("notice asserts non-delivery: %s", n.Detail)
		}
		said = said || strings.Contains(n.Detail, "after its host acknowledged your answer; its delivery to the executor is not confirmed")
	}
	if !said {
		t.Fatalf("notices = %+v", f.notices())
	}
}

// A pending question keeps its session wanted after its task completed, so
// a dead host is recovered and the loss imported.
func TestSessionWantedWhileAQuestionWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Q", OutsideTurn: true})
	f.report(ses, a, "succeeded", false)
	f.idle(ses, a)
	if wanted, err := f.s.SessionWanted(f.ctx, ses); err != nil || !wanted {
		t.Fatalf("wanted = %v %v", wanted, err)
	}
	f.ask(ses, a, ObsQuestionLost, ObservedQuestion{HostID: "que_1", Reason: "host restarted"})
	if wanted, err := f.s.SessionWanted(f.ctx, ses); err != nil || wanted {
		t.Fatalf("wanted after the loss = %v %v", wanted, err)
	}
}

// Two integer secrets that float64 makes one are different answers.
func TestNumericSecretAnswerConflicts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Secret: []string{"token"}})
	qs, _, _ := f.s.Questions(f.ctx, "orig", 0, false)
	in := Answer{ID: qs[0].ID, Originator: "orig", Action: "accept", Content: json.RawMessage(`{"token":"[secret]"}`),
		Secret: json.RawMessage(`{"token":9007199254740992}`), Reason: "given"}
	if _, err := f.s.AnswerQuestion(f.ctx, in); err != nil {
		t.Fatal(err)
	}
	in.Secret = json.RawMessage(`{"token":9007199254740993}`)
	_, err := f.s.AnswerQuestion(f.ctx, in)
	must(t, err, ErrConflict)
}

// An accept recorded but never relayed, then lost with its host: relayed
// stays false (no acknowledgement happened), the secret goes, the loss is
// noticed as not delivered, and the session no longer wants its host.
func TestUnrelayedAnswerLossIsNoticed(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Secret: []string{"token"}, OutsideTurn: true})
	f.report(ses, a, "succeeded", false)
	f.idle(ses, a)
	qs, _, _ := f.s.Questions(f.ctx, "orig", 0, false)
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: qs[0].ID, Originator: "orig", Action: "accept", Content: json.RawMessage(`{"token":"[secret]"}`),
		Secret: json.RawMessage(`{"token":"UNRELAYED"}`), Reason: "given"}); err != nil {
		t.Fatal(err)
	}
	f.ask(ses, a, ObsQuestionLost, ObservedQuestion{HostID: "que_1", Reason: "host restarted"})
	q, err := f.s.Question(f.ctx, "orig", qs[0].ID)
	if err != nil || q.State != "lost" || q.Relayed {
		t.Fatalf("question = %+v %v", q, err)
	}
	var secrets int
	if err := f.s.db.QueryRow(`SELECT count(*) FROM questions WHERE secret IS NOT NULL`).Scan(&secrets); err != nil || secrets != 0 {
		t.Fatalf("secrets = %d %v", secrets, err)
	}
	var noticed bool
	for _, n := range f.notices() {
		noticed = noticed || (n.QuestionID == q.ID && strings.Contains(n.Detail, "Your answer was not delivered"))
	}
	if !noticed {
		t.Fatalf("notices = %+v", f.notices())
	}
	if wanted, _ := f.s.SessionWanted(f.ctx, ses); wanted {
		t.Fatal("a lost question still wants its host")
	}
}

// The host's own answer record is what marks an answer relayed.
func TestRelayedOnlyFromTheHostsAnswer(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	task := f.delegate("k1", "work")
	ses := f.session(task)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form"})
	qs, _, _ := f.s.Questions(f.ctx, "orig", 0, false)
	if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: qs[0].ID, Originator: "orig", Action: "decline", Reason: "no"}); err != nil {
		t.Fatal(err)
	}
	f.ask(ses, a, ObsQuestionAnswered, ObservedQuestion{HostID: "que_1", Action: "decline", By: "link"})
	if q, _ := f.s.Question(f.ctx, "orig", qs[0].ID); !q.Relayed || q.State != "answered" {
		t.Fatalf("question = %+v", q)
	}
}

// A withdrawal notice says how long the adapter waited, also for an answer
// recorded before relay, beside the non-delivery.
func TestWithdrawalNoticeSaysHowLong(t *testing.T) {
	t.Parallel()
	for _, recorded := range []bool{false, true} {
		t.Run(map[bool]string{false: "unanswered", true: "recorded-before-relay"}[recorded], func(t *testing.T) {
			f := newFixture(t)
			task := f.delegate("k1", "work")
			ses := f.session(task)
			a := f.start(ses)
			f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form"})
			qs, _, _ := f.s.Questions(f.ctx, "orig", 0, false)
			if recorded {
				if _, err := f.s.AnswerQuestion(f.ctx, Answer{ID: qs[0].ID, Originator: "orig", Action: "decline", Reason: "no"}); err != nil {
					t.Fatal(err)
				}
			}
			f.ask(ses, a, ObsQuestionWithdrawn, ObservedQuestion{HostID: "que_1", By: "adapter", AfterMillis: 1200})
			var detail string
			for _, n := range f.notices() {
				if n.QuestionID == qs[0].ID {
					detail = n.Detail
				}
			}
			if q, _ := f.s.Question(f.ctx, "orig", qs[0].ID); q.WaitedMillis != 1200 || !strings.Contains(detail, "after 1.2 s") ||
				(recorded && !strings.Contains(detail, "Your answer was not delivered")) {
				t.Fatalf("question = %+v, notice = %q", q, detail)
			}
		})
	}
}

func TestQuestionNoticeSummary(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Codex needs your input to continue.",
		Summary: "Codex needs your input to continue. Which database? Choices: SQLite, Postgres.", Request: raw(map[string]any{"mode": "form"})})
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_2", Mode: "form", Message: "Which color?", Request: raw(map[string]any{"mode": "form"})})
	n := f.notices()
	if len(n) != 2 || n[0].Summary != "Codex needs your input to continue. Which database? Choices: SQLite, Postgres." || n[1].Summary != "Which color?" {
		t.Fatalf("summaries = %+v", n)
	}
	q, err := f.s.Question(f.ctx, "orig", n[0].QuestionID)
	if err != nil || q.Message != "Codex needs your input to continue." {
		t.Fatal("the message stays verbatim", q.Message, err)
	}
}
