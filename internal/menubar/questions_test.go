package menubar

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// questionDaemon is a fake owner socket with a status and questions; reads
// counts the reads of each question.
type questionDaemon struct {
	sync.Mutex // the handler outlives a call whose reply is lost
	status     service.Status
	questions  map[string]service.Question
	fails      bool
	reads      map[string]int
	answer     func(http.ResponseWriter, service.AnswerRequest)
	answers    []service.AnswerRequest
}

func (d *questionDaemon) serve(w http.ResponseWriter, r *http.Request) bool {
	d.Lock()
	defer d.Unlock()
	if r.URL.Path == "/v1/status" {
		json.NewEncoder(w).Encode(d.status)
		return true
	}
	if r.URL.Path == "/v1/devices" {
		json.NewEncoder(w).Encode(service.DeviceList{Devices: []service.Device{{ID: "dev_1", Name: "iPhone"}}})
		return true
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/v1/questions/")
	if !ok {
		return false
	}
	if r.Method == "POST" {
		var in service.AnswerRequest
		json.NewDecoder(r.Body).Decode(&in)
		d.answers = append(d.answers, in)
		d.answer(w, in)
		return true
	}
	d.reads[id]++
	q, known := d.questions[id]
	if d.fails || !known {
		w.WriteHeader(http.StatusInternalServerError)
		return true
	}
	json.NewEncoder(w).Encode(q)
	return true
}

func open() bool   { return true }
func closed() bool { return false }

func (d *questionDaemon) wait(ids ...string) {
	d.Lock()
	defer d.Unlock()
	d.status.Questions = nil
	for _, id := range ids {
		d.status.Questions = append(d.status.Questions, service.StatusQuestion{ID: id, TaskID: "t_" + id, Mode: "form", Summary: "sum " + id, Escalated: !strings.HasPrefix(id, "caller")})
	}
}

func newQuestionDaemon() *questionDaemon {
	d := &questionDaemon{questions: map[string]service.Question{}, reads: map[string]int{}}
	for _, id := range []string{"a", "b", "caller"} {
		d.questions[id] = service.Question{ID: id, State: "pending", Mode: "form", Message: "Which " + id + "?",
			Controls: []acp.Control{{Kind: acp.ControlText}, {Kind: acp.ControlSecret, Label: "Key"}}}
	}
	return d
}

// questionOf is a question's card in m, or an empty one.
func questionOf(m Model, id string) QuestionCard {
	for _, q := range m.Questions {
		if q.ID == id {
			return q
		}
	}
	return QuestionCard{}
}

func (d *questionDaemon) refuse(e service.Error) {
	d.Lock()
	defer d.Unlock()
	d.answer = func(w http.ResponseWriter, _ service.AnswerRequest) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(e)
	}
}

// drop ends the connection with no reply: the write may have landed.
func drop(w http.ResponseWriter, _ service.AnswerRequest) {
	if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
		conn.Close()
	}
}

func taken(w http.ResponseWriter, in service.AnswerRequest) {
	json.NewEncoder(w).Encode(service.Question{Action: "accept", AnsweredBy: "owner", Reason: in.Reason})
}

// A form is read once, a failed read again at the next poll, and one that
// is not for this page is answered with the CLI.
func TestQuestionFormsAreReadOnce(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	poll := func() Model { m, _ := c.pollVisible(t.Context(), open, closed); return m }
	d.wait("a")
	d.fails = true
	if m := poll(); questionOf(m, "a").State != QuestionUnread || len(m.Needs) != 1 || m.Needs[0].Mode != "form" || m.NeedCount != 1 || m.Icon != "needs-you" {
		t.Fatalf("a failed read: %+v %+v", m.Needs, m.Questions)
	}
	d.fails = false
	for range 3 {
		if q := questionOf(poll(), "a"); q.State != QuestionOpen || q.Message != "Which a?" || len(q.Controls) != 2 || !q.Owner || q.Commands != nil {
			t.Fatalf("form = %+v", q)
		}
	}
	if d.reads["a"] != 2 {
		t.Fatalf("read %d times", d.reads["a"])
	}
	// Too large, and a form that controls cannot show, go one way.
	big, odd := d.questions["b"], d.questions["b"]
	big.Message, odd.Controls = strings.Repeat("x", maxForm), nil
	d.questions["big"], d.questions["odd"] = big, odd
	d.wait("a", "big", "odd")
	poll()
	m := poll()
	for _, id := range []string{"big", "odd"} {
		if q := questionOf(m, id); q.State != QuestionOpen || q.Controls != nil || len(q.Commands) != 2 || d.reads[id] != 1 || len(q.Message) > 100 {
			t.Fatalf("%s: %+v, %d reads", id, q, d.reads[id])
		}
	}
	// All forms together are bounded too.
	var ids []string
	for i := range 12 {
		id := fmt.Sprintf("n%d", i)
		q := d.questions["a"]
		q.Controls = []acp.Control{{Kind: acp.ControlText, Description: strings.Repeat("x", maxForm-1024)}}
		d.questions[id] = q
		ids = append(ids, id)
	}
	d.wait(ids...)
	if m := poll(); questionOf(m, "n11").Commands == nil || questionOf(m, "n0").Controls == nil {
		t.Fatal("the bound of all forms")
	} else if b, _ := json.Marshal(m.Questions); len(b) > maxCards {
		t.Fatalf("%d bytes of forms", len(b))
	}
	// A waiting click skips the read; the card shows that it reads.
	c = pollingController(t, d.serve)
	d.wait("a")
	s := d.status
	c.readQuestions(t.Context(), &pollSkip{waiting: open}, &s)
	c.showQuestions(&m)
	if q := questionOf(m, "a"); q.State != QuestionLoading {
		t.Fatalf("read behind a click: %+v", q)
	}
}

// Mode decides what a question is, also with a stray URL.
func TestQuestionModeDecides(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	d.wait("a")
	d.status.Questions[0].URL = "https://example.com"
	m, _ := c.pollVisible(t.Context(), open, closed)
	if m.Needs[0].URL != "" || questionOf(m, "a").State != QuestionOpen {
		t.Fatalf("%+v %+v", m.Needs, m.Questions)
	}
}

// The card of a question its caller decides opens on demand, with the task
// page left in the same action, and counts nowhere. A second one leaves the
// first as it is.
func TestOpenedCallerQuestion(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	poll := func() Model { m, _ := c.pollVisible(t.Context(), open, closed); return m }
	do := func(id string, value bool) {
		t.Helper()
		if err := c.Handle(t.Context(), fmt.Appendf(nil, `{"action":"question-open","id":%q,"value":%t}`, id, value), &fakeUI{}); err != nil {
			t.Fatal(err)
		}
	}
	d.questions["caller2"] = d.questions["caller"]
	d.wait("caller", "caller2")
	if m := poll(); len(m.Questions) != 0 || d.reads["caller"] != 0 {
		t.Fatalf("opened by itself: %+v", m.Questions)
	}
	c.selectedTask, c.Model.Detail = "t_1", TaskPage{}
	do("caller", true)
	if c.selectedTask != "" || c.Model.Detail != nil || questionOf(c.Model, "caller").State != QuestionLoading {
		t.Fatalf("the open: %q %+v", c.selectedTask, c.Model.Questions)
	}
	if m := poll(); questionOf(m, "caller").State != QuestionOpen || questionOf(m, "caller").Owner || m.NeedCount != 0 || m.Icon == "needs-you" {
		t.Fatalf("opened = %+v, count %d, icon %s", m.Questions, m.NeedCount, m.Icon)
	}
	do("caller2", true)
	if m := poll(); len(m.Questions) != 2 {
		t.Fatalf("the second: %+v", m.Questions)
	}
	do("caller2", false)
	if m := poll(); len(m.Questions) != 1 {
		t.Fatalf("closed: %+v", m.Questions)
	}
	// Escalated meanwhile, it is a need, with the same card; it does not close.
	d.status.Questions[0].Escalated = true
	poll()
	do("caller", false)
	if m := poll(); len(m.Questions) != 1 || !questionOf(m, "caller").Owner || len(m.Needs) != 1 {
		t.Fatalf("escalated: %+v %+v", m.Questions, m.Needs)
	}
	if err := c.Handle(t.Context(), []byte(`{"action":"question-open","id":"none","value":true}`), &fakeUI{}); err == nil {
		t.Fatal("opened a question that does not wait")
	}
}

// reportedAndMember is a task that reported and a swarm's member; a question
// of each waits.
func reportedAndMember(owner bool) service.Status {
	wait := map[bool]string{true: service.WaitOwner, false: service.WaitCaller}[owner]
	needs := map[bool]int{true: 1}[owner]
	reported := service.StatusTask{TaskID: "t_b", Title: "Reported", State: task.Completed}
	member := service.StatusTask{TaskID: "t_a", Title: "Member", State: task.InputRequired, Reason: task.ReasonQuestion, Swarm: "parent"}
	exec := func(handle string, t service.StatusTask) service.StatusAgent {
		return service.StatusAgent{Handle: handle, Kind: task.KindExecutor, Tasks: []service.StatusTask{t}}
	}
	return service.Status{Repositories: []service.StatusRepository{{Repository: "/r/.git", Workspaces: []service.StatusWorkspace{{
		Kind: service.WorkspaceWorktree, ID: "w", Path: "/w", Chain: []service.StatusLink{{TaskID: "t_b", State: task.Completed}, {TaskID: "parent", State: task.Working}},
		Agents: []service.StatusAgent{exec("claude-impl-000026", reported), exec("claude-impl-000127", member)},
		Swarms: []service.StatusSwarm{{TaskID: "parent", State: task.Working, SwarmRoster: service.SwarmRoster{Needs: needs,
			Members: []service.SwarmMember{{Name: "m", TaskID: "t_a", Handle: "claude-impl-000127", State: task.InputRequired, Reason: task.ReasonQuestion, Wait: wait}}}}}}}}}}
}

// A row, its card, the count and the icon say one thing of a question, also
// after its task's report: the owner's is gold and has a card; the caller's is
// blue, has Answer and counts nowhere. An answer from here ends all of it at
// once, though the list is older.
func TestRowsAgreeWithTheQuestionsCards(t *testing.T) {
	for _, owner := range []bool{true, false} {
		d := newQuestionDaemon()
		d.status = reportedAndMember(owner)
		c := pollingController(t, d.serve)
		d.wait("a", "b")
		for i := range d.status.Questions {
			d.status.Questions[i].Escalated = owner
		}
		at := func(state string, asked, needs int) {
			t.Helper()
			m, _ := c.pollVisible(t.Context(), open, closed)
			w := m.Presentation.Repositories[0].Workspaces[0]
			rows := append(slices.Clone(w.Card.Rows), w.SwarmRows...)
			if len(rows) != 2 || m.NeedCount != needs || len(m.Needs) != needs || w.Card.Needs != needs || (m.Icon == "needs-you") != (needs > 0) || w.Swarms[0].Needs != needs/2 {
				t.Fatalf("owner %t: %d rows, count %d, needs %+v, branch %d, icon %s, swarm %d; want %d", owner, len(rows), m.NeedCount, m.Needs, w.Card.Needs, m.Icon, w.Swarms[0].Needs, needs)
			}
			if got := w.Swarms[0].Members[0].Card.State; got != state && state != "" || state == "" && (got == ownerview.CardNeeds || got == ownerview.CardCaller) {
				t.Fatalf("owner %t: the member's card %q, want %q", owner, got, state)
			}
			for _, r := range rows {
				if r.NeedsOwner() != (needs > 0) || (r.Need != nil && r.Need.ID != "") != (asked > 0) || r.Need != nil && r.Need.Kind != "question" || r.Kind == ownerview.RowUnknown || r.Card != nil && state != "" && r.Card.State != state {
					t.Fatalf("owner %t: row %+v, card %+v", owner, r, r.Card)
				}
			}
			if asked > 0 && needs > 0 != questionOf(m, "b").Owner {
				t.Fatalf("owner %t: cards %+v", owner, m.Questions)
			}
		}
		if !owner {
			at(ownerview.CardCaller, 2, 0)
			continue
		}
		at(ownerview.CardNeeds, 2, 2)
		d.answer = taken
		for _, id := range []string{"a", "b"} {
			if err := c.Handle(t.Context(), []byte(`{"action":"question-decline","id":"`+id+`"}`), &fakeUI{}); err != nil {
				t.Fatal(err)
			}
		}
		at("", 0, 0)
	}
}

// A question that left the list says how it ended, when that is read.
func TestEndedQuestionWords(t *testing.T) {
	for want, q := range map[string]service.Question{
		"Answered on iPhone.":                                 {State: "answered", Action: "accept", AnsweredBy: "owner", DeviceID: "dev_1"},
		"Declined on a paired device.":                        {State: "pending", Action: "decline", AnsweredBy: "owner", DeviceID: "dev_2"},
		"Answered on this Mac.":                               {State: "answered", Action: "accept", AnsweredBy: "owner"},
		"Answered by its caller.":                             {State: "answered", Action: "accept", AnsweredBy: "agent"},
		"The task was canceled.":                              {State: "answered", Action: "cancel"},
		"The agent withdrew the question.":                    {State: "withdrawn"},
		"The session closed. It can no longer get an answer.": {State: "lost"},
	} {
		d := newQuestionDaemon()
		c := pollingController(t, d.serve)
		poll := func() QuestionCard { m, _ := c.pollVisible(t.Context(), open, closed); return questionOf(m, "a") }
		d.wait("a")
		poll()
		d.wait()
		// Not listed and not read is no end, nor is one that still waits.
		if got := poll(); got.State != QuestionOpen {
			t.Fatalf("a question that waits: %+v", got)
		}
		d.fails = true
		if got := poll(); got.State != QuestionUnread || got.Controls == nil {
			t.Fatalf("an unread end: %+v", got)
		}
		d.fails, d.questions["a"] = false, q
		if poll(); len(c.Model.Questions) != 1 {
			t.Fatal("the end is not kept")
		}
		reads := d.reads["a"]
		if got := poll(); got.State != QuestionEnded || got.Words != want || got.Message != "sum a" || d.reads["a"] != reads {
			t.Errorf("ended = %+v, want %q; %d reads, then %d", got, want, reads, d.reads["a"])
		}
		if err := c.Handle(t.Context(), []byte(`{"action":"question-open","id":"a","value":false}`), &fakeUI{}); err != nil || len(c.Model.Questions) != 0 {
			t.Fatalf("done: %v %+v", err, c.Model.Questions)
		}
	}
}

// An answer goes out as the owner's, without a dialog, and shows that it is
// sending. A refusal and a lost reply open the question again; a recorded
// answer is the last one until the list has the question no more.
func TestFormAnswerOutcomes(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	ui := &fakeUI{}
	var while string
	c.show = func() { while = questionOf(c.Model, "a").State }
	poll := func() QuestionCard { m, _ := c.pollVisible(t.Context(), open, closed); return questionOf(m, "a") }
	d.wait("a")
	poll()
	send := func(raw string) QuestionCard {
		t.Helper()
		while = ""
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil || while != QuestionSending {
			t.Fatal(err, while)
		}
		return questionOf(c.Model, "a")
	}
	const answer = `{"action":"question-answer","id":"a","inputs":[{"at":0,"text":"hunter2"}]}`
	d.refuse(service.Error{Code: service.InvalidArgument, Message: "words", Field: &service.FieldRefusal{Position: 1, Name: "n", Problem: "give at most 5"}})
	if q := send(answer); q.State != QuestionOpen || q.Refused == nil || *q.Refused.At != 1 || q.Refused.Message != "give at most 5" || q.Outcomes != 1 {
		t.Fatalf("a refused field: %+v", q)
	}
	d.refuse(service.Error{Code: service.Conflict, Message: "the session is closed"})
	if q := send(answer); q.State != QuestionOpen || q.Refused.At != nil || q.Refused.Message != "the session is closed" || q.Outcomes != 2 {
		t.Fatalf("a conflict: %+v", q)
	}
	d.refuse(service.Error{Code: service.Internal, Message: "internal service error"})
	if q := send(answer); q.State != QuestionUnconfirmed || q.Refused != nil {
		t.Fatalf("an internal error: %+v", q)
	}
	d.answer = drop
	if q := send(answer); q.State != QuestionUnconfirmed {
		t.Fatalf("no reply: %+v", q)
	}
	// Whether it still waits cannot be read, then can: it is as before.
	d.fails = true
	d.wait()
	if q := poll(); q.State != QuestionUnread {
		t.Fatalf("unread: %+v", q)
	}
	d.fails = false
	d.wait("a")
	if q := poll(); q.State != QuestionUnconfirmed {
		t.Fatalf("read again: %+v", q)
	}
	d.answer = taken
	if q := send(answer); q.State != QuestionSent {
		t.Fatalf("the repeat: %+v", q)
	}
	last, repeat := d.answers[len(d.answers)-2], d.answers[len(d.answers)-1]
	if a, b := fmt.Sprint(*last.Inputs[0].Text, last.Reason), fmt.Sprint(*repeat.Inputs[0].Text, repeat.Reason); a != b {
		t.Fatalf("the repeat is another answer: %s %s", a, b)
	}
	if b, _ := json.Marshal(c.Model); strings.Contains(string(b), "hunter2") {
		t.Fatal("the model carries a value of the answer")
	}
	// A list from before the write changes nothing, and asks for nothing.
	sent := len(d.answers)
	if q := poll(); q.State != QuestionSent || len(c.Model.Needs) != 0 || c.Model.NeedCount != 0 {
		t.Fatalf("an old list: %+v, needs %+v", q, c.Model.Needs)
	}
	for _, raw := range []string{answer, `{"action":"question-decline","id":"a"}`, `{"action":"question-accept","id":"a"}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err == nil || len(d.answers) != sent {
			t.Fatalf("%s after a recorded answer: %v", raw, err)
		}
	}
	d.wait()
	if q := poll(); q.ID != "" {
		t.Fatalf("a sent question stays: %+v", q)
	}
	d.wait("b")
	poll()
	if err := c.Handle(t.Context(), []byte(`{"action":"question-decline","id":"b"}`), ui); err != nil || !d.answers[sent].Decline || !questionOf(c.Model, "b").Declined {
		t.Fatalf("a decline: %v %+v", err, c.Model.Questions)
	}
	if ui.confirmations != 0 || ui.opens != 0 {
		t.Fatal("a form answer asked again", ui)
	}
}

// The same answer was recorded from elsewhere before the press: whatever the
// daemon replies, this press did not send it.
func TestSameAnswerFromElsewhereIsNotSent(t *testing.T) {
	phone := service.Question{ID: "a", State: "pending", Mode: "form", Action: "accept", AnsweredBy: "owner", DeviceID: "dev_1", Reason: "Answered on a paired device.",
		Answered: []acp.Answered{{Text: "x"}, {Label: "Key", Text: "[secret]"}}}
	cli := phone
	cli.DeviceID, cli.Reason = "", "Owner"
	for _, tc := range []struct {
		record   service.Question
		conflict bool
		words    string
	}{{phone, false, "Answered on iPhone."}, {cli, false, "Answered on this Mac."}, {phone, true, "Answered on iPhone."}} {
		d := newQuestionDaemon()
		c := pollingController(t, d.serve)
		d.wait("a")
		c.pollVisible(t.Context(), open, closed)
		d.questions["a"] = tc.record
		d.answer = func(w http.ResponseWriter, _ service.AnswerRequest) { json.NewEncoder(w).Encode(tc.record) }
		if tc.conflict {
			d.refuse(service.Error{Code: service.Conflict, Message: "the question already has a different answer"})
		}
		if err := c.Handle(t.Context(), []byte(`{"action":"question-answer","id":"a","inputs":[{"at":0,"text":"x"}]}`), &fakeUI{}); err != nil {
			t.Fatal(err)
		}
		if q := questionOf(c.Model, "a"); q.State == QuestionSent || q.Outcomes != 1 || !tc.conflict && q.State != QuestionEnded {
			t.Fatalf("after the press: %+v", q)
		}
		if !tc.conflict { // an older list still has it
			c.pollVisible(t.Context(), open, closed)
		}
		d.wait()
		m, _ := c.pollVisible(t.Context(), open, closed)
		if q := questionOf(m, "a"); q.State != QuestionEnded || q.Words != tc.words || !slices.Equal(q.Answered, tc.record.Answered) || q.Outcomes != 1 || m.NeedCount != 0 {
			t.Fatalf("ended: %+v", q)
		}
	}
}

// An answer that the closed window drops leaves the question open.
func TestClosedWindowDropsAnAnswer(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	d.wait("a")
	c.pollVisible(t.Context(), open, closed)
	if err := c.Handle(t.Context(), []byte(`{"action":"question-answer","id":"a","inputs":[]}`), &fakeUI{closed: true}); err == nil {
		t.Fatal("answered behind a closed window")
	}
	if q := questionOf(c.Model, "a"); q.State != QuestionOpen || len(d.answers) != 0 {
		t.Fatalf("%+v", q)
	}
}

func TestQuestionActionsAreChecked(t *testing.T) {
	t.Parallel()
	big := `"` + strings.Repeat("x", maxMessage) + `"`
	for _, raw := range []string{
		`{"action":"question-answer","id":"a"}`,
		`{"action":"question-answer","id":"a","inputs":null}`,
		`{"action":"question-answer","id":"a","inputs":{}}`,
		`{"action":"question-answer","id":"a","inputs":[{"name":"x"}]}`,
		`{"action":"question-answer","id":"a","inputs":[{"at":0,"text":` + big + `}]}`,
		`{"action":"question-answer","id":"../a","inputs":[]}`,
		`{"action":"question-open","id":"a"}`,
		`{"action":"question-open","id":"a","value":true,"inputs":[]}`,
		`{"action":"question-decline","id":"a","value":true}`,
	} {
		if _, err := DecodeAction([]byte(raw)); err == nil {
			t.Errorf("accepted %.80s", raw)
		} else if strings.Contains(err.Error(), "xxx") {
			t.Errorf("the refusal quotes the answer: %.200s", err)
		}
	}
	if a, err := DecodeAction([]byte(`{"action":"question-answer","id":"a","inputs":[]}`)); err != nil || a.Inputs == nil {
		t.Fatal(a, err)
	}
}

// Any number of questions wait, listed or not, and all cards keep the bound
// as they are encoded.
func TestWaitingQuestionsAreNeverDropped(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	var ids []string
	for i := range 2 * maxEnded {
		id := fmt.Sprintf("w%d", i)
		ids = append(ids, id)
		q := d.questions["a"]
		q.Message = strings.Repeat("<", 9000)
		d.questions[id] = q
	}
	for _, list := range [][]string{ids, nil, nil} {
		d.wait(list...)
		m, _ := c.pollVisible(t.Context(), open, closed)
		whole := 0
		for _, q := range m.Questions {
			if q.State != QuestionOpen || (q.Controls == nil) != (q.Commands != nil) {
				t.Fatalf("%+v", q)
			}
			if q.Controls != nil {
				whole++
			}
		}
		if b, _ := json.Marshal(m.Questions); len(b) > maxCards || len(m.Questions) != len(ids) || whole == 0 || whole == len(ids) {
			t.Fatalf("%d bytes, %d questions, %d whole", len(b), len(m.Questions), whole)
		}
	}
}

// A question read as answered or ended is no more asked, whatever an older
// list says: not at its first read, not after a restart, not as a need.
func TestDetailWinsOverAnOlderList(t *testing.T) {
	for name, end := range map[string]service.Question{
		"answered":  {State: "pending", Action: "accept", AnsweredBy: "owner", DeviceID: "dev_1"},
		"withdrawn": {State: "withdrawn"},
	} {
		d := newQuestionDaemon()
		c := pollingController(t, d.serve)
		d.wait("a", "b")
		d.questions["a"] = end
		for range 2 {
			m, _ := c.pollVisible(t.Context(), open, closed)
			if questionOf(m, "a").State != QuestionEnded || len(m.Needs) != 1 || m.NeedCount != 1 || len(m.Status.Questions) != 1 {
				t.Fatalf("%s: %+v, needs %+v", name, m.Questions, m.Needs)
			}
		}
		if err := c.Handle(t.Context(), []byte(`{"action":"question-answer","id":"a","inputs":[]}`), &fakeUI{}); err == nil || len(d.answers) != 0 {
			t.Fatalf("%s: answered again: %v", name, err)
		}
		// One whose read failed at first is the same.
		d.fails = true
		c = pollingController(t, d.serve)
		c.pollVisible(t.Context(), open, closed)
		d.fails = false
		if m, _ := c.pollVisible(t.Context(), open, closed); questionOf(m, "a").State != QuestionEnded {
			t.Fatalf("%s after a failed read: %+v", name, m.Questions)
		}
	}
}

// Questions that ended are bounded: the oldest end goes first.
func TestEndedQuestionsAreBounded(t *testing.T) {
	d := newQuestionDaemon()
	c := pollingController(t, d.serve)
	var ids []string
	for i := range maxEnded + 3 {
		id := fmt.Sprintf("e%d", i)
		ids = append(ids, id)
		d.questions[id] = d.questions["a"]
	}
	d.wait(ids...)
	c.pollVisible(t.Context(), open, closed)
	for _, id := range ids[1:] {
		d.questions[id] = service.Question{State: "lost"}
	}
	d.wait()
	m, _ := c.pollVisible(t.Context(), open, closed)
	if len(m.Questions) != maxEnded+1 || questionOf(m, "e0").State != QuestionOpen || questionOf(m, "e2").ID != "" || questionOf(m, "e3").ID == "" || questionOf(m, ids[len(ids)-1]).Words == "" {
		t.Fatalf("%d questions: %+v", len(m.Questions), m.Questions)
	}
}

// In any order of refresh, open, close, answer, lost reply, end and failed
// read: no answer leaves after one was recorded, a question that waits never
// shows as ended, and every state is one the page knows.
func TestQuestionLifeInAnyOrder(t *testing.T) {
	for seed := range uint64(60) {
		// The handler can run on after a lost reply: it has its own source, and
		// the daemon's facts are read under its lock.
		r, reply := rand.New(rand.NewPCG(seed, 1)), rand.New(rand.NewPCG(seed, 2))
		d := newQuestionDaemon()
		recorded, after := map[string]bool{}, 0
		d.answer = func(w http.ResponseWriter, in service.AnswerRequest) {
			id := *in.Inputs[0].Text
			q := d.questions[id]
			if recorded[id] {
				after++
			}
			switch lost := reply.IntN(3) == 0; {
			case q.State != "pending":
				w.WriteHeader(http.StatusConflict)
				json.NewEncoder(w).Encode(service.Error{Code: service.Conflict, Message: "ended"})
			case reply.IntN(4) == 0:
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(service.Error{Code: service.InvalidArgument, Message: "no", Field: &service.FieldRefusal{Problem: "no"}})
			default:
				q.Action, q.AnsweredBy = "accept", "owner"
				d.questions[id] = q
				if lost {
					drop(w, in) // recorded, and the page does not know: the repeat is allowed
					return
				}
				recorded[id] = true
				taken(w, in)
			}
		}
		c := pollingController(t, d.serve)
		ids := []string{"a", "b", "caller"}
		d.wait(ids...)
		var trace []string
		for range 40 {
			id, ui := ids[r.IntN(len(ids))], &fakeUI{closed: r.IntN(5) == 0}
			act := func(raw string) { _ = c.Handle(context.Background(), []byte(raw), ui) }
			step := r.IntN(8)
			trace = append(trace, fmt.Sprint(step, id))
			switch step {
			case 0, 1:
				fails, fresh := r.IntN(3) == 0, r.IntN(3) > 0
				d.Lock()
				d.fails = fails
				var waits []string
				for _, id := range ids {
					if q := d.questions[id]; q.State == "pending" && q.Action == "" {
						waits = append(waits, id)
					}
				}
				d.Unlock()
				// The list has what waits, or is from before the last write.
				if fresh {
					d.wait(waits...)
				}
				c.pollVisible(context.Background(), open, closed)
			case 7: // a restart forgets everything here
				if r.IntN(4) == 0 {
					c = pollingController(t, d.serve)
				}
			case 2, 3:
				act(fmt.Sprintf(`{"action":"question-answer","id":%q,"inputs":[{"at":0,"text":%q}]}`, id, id))
			case 4:
				act(fmt.Sprintf(`{"action":"question-open","id":%q,"value":true}`, id))
			case 5:
				act(fmt.Sprintf(`{"action":"question-open","id":%q,"value":false}`, id))
			case 6:
				withdraw := r.IntN(3) == 0
				d.Lock()
				if q := d.questions[id]; q.Action == "" && withdraw {
					q.State = "withdrawn"
					d.questions[id] = q
				}
				d.Unlock()
			}
			d.Lock()
			for _, q := range c.Model.Questions {
				real := d.questions[q.ID]
				waits := real.State == "pending" && real.Action == ""
				if q.State == QuestionSending || q.State == QuestionEnded && waits || q.State == QuestionSent && !recorded[q.ID] {
					t.Fatalf("seed %d %v: %+v, the daemon has %s %q", seed, trace, q, real.State, real.Action)
				}
			}
			if after > 0 {
				t.Fatalf("seed %d %v: an answer left after a recorded one", seed, trace)
			}
			d.Unlock()
		}
	}
}
