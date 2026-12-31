package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

func TestAskDigestAndWire(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead"})
	tk := delegate(t, svc, "pull:lead", "asker")
	ses := started(t, store, tk)
	ses.add(task.Observation{Kind: task.ObsSend, AttemptID: ses.att, Send: &task.ObservedSend{SendID: "q1", Text: "A or B?", Ask: true, At: task.Stamp(time.Now())}})
	read, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:lead"})
	if err != nil || len(read.Notices) != 1 || read.Notices[0].Message == nil || read.Notices[0].Message.Metadata.AskTask != tk.ID {
		t.Fatalf("wire: %+v %v", read, err)
	}
	ns, err := store.Notices(ctx, "pull:lead", nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := delivery.Tools(nil).Text(task.Digest{Notices: ns}); !strings.Contains(text, "Ask: the executor needs an answer or an action from you.") {
		t.Fatal(text)
	}
	asked := func() string {
		t.Helper()
		d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "pull:lead"})
		if err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(st)
		if d.AskedAt != "" && !strings.Contains(string(body), `"askedAt":"`+d.AskedAt+`"`) {
			t.Fatalf("status lacks askedAt %s: %s", d.AskedAt, body)
		}
		if d.AskedAt == "" && strings.Contains(string(body), `"askedAt"`) {
			t.Fatalf("status keeps an answered ask: %s", body)
		}
		return d.AskedAt
	}
	if asked() == "" {
		t.Fatal("the ask is not open")
	}
	if _, err := svc.Message(ctx, Agent, tk.ID, MessageRequest{Originator: "pull:lead", Text: "B", Key: "answer"}); err != nil {
		t.Fatal(err)
	}
	if at := asked(); at != "" {
		t.Fatal("answered ask still open", at)
	}
}

// The originator's task and task list carry ages at the read, from the
// ledger's times and the service clock: of a working task's newest activity
// line, of its open ask, and of the approval and question that wait for it;
// the owner's read has none.
func TestTaskViewsCarryAges(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"lead": "lead"})
	tk := delegate(t, svc, "pull:lead", "ages")
	ses := started(t, store, tk)
	// An activity line three hours old, by its recorded time.
	old := task.Observation{Kind: task.ObsActivity, AttemptID: ses.att, Turn: ses.turn, Line: "tool: build", At: task.Stamp(time.Now().Add(-3 * time.Hour))}
	if err := store.Import(ctx, ses.id, ses.cursor, ses.cursor+1, []task.Observation{old}); err != nil {
		t.Fatal(err)
	}
	ses.cursor++
	ses.add(task.Observation{Kind: task.ObsSend, AttemptID: ses.att, Send: &task.ObservedSend{SendID: "q1", Text: "A or B?", Ask: true, At: task.Stamp(time.Now())}})
	svc.SetClock(func() time.Time { return time.Now().Add(time.Hour) })
	read := func() (Task, Task) {
		t.Helper()
		d, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "pull:lead"})
		if err != nil {
			t.Fatal(err)
		}
		page, err := svc.Tasks(ctx, Agent, TasksQuery{Originator: "pull:lead"})
		if err != nil || len(page.Tasks) != 1 {
			t.Fatalf("%+v %v", page, err)
		}
		return d.Task, page.Tasks[0]
	}
	d, l := read()
	for _, v := range []Task{d, l} {
		if v.State != task.Working || v.LastActivityAgo != "4h ago" || v.AskedAgo != "1h ago" || v.ApprovalAgo != "" || v.QuestionAgo != "" {
			t.Fatalf("working: %q %q %q %q %q", v.State, v.LastActivityAgo, v.AskedAgo, v.ApprovalAgo, v.QuestionAgo)
		}
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"}})
	ses.add(task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}},
		task.Observation{Kind: task.ObsQuestion, Question: &task.ObservedQuestion{HostID: "q", Mode: "form", Message: "Which?"}})
	d, l = read()
	for _, v := range []Task{d, l} {
		// An input-required task's age is its wait's.
		if v.State != task.InputRequired || v.LastActivityAgo != "" || v.AskedAgo != "1h ago" || v.ApprovalAgo != "1h ago" || v.QuestionAgo != "1h ago" {
			t.Fatalf("waiting: %q %q %q %q %q", v.State, v.LastActivityAgo, v.AskedAgo, v.ApprovalAgo, v.QuestionAgo)
		}
	}
	// A waiting approval past the first task.MaxWaiting, read by its id, has
	// its age: whether it waits is its own state, not its place in a list.
	for i := range task.MaxWaiting {
		ses.add(task.Observation{Kind: task.ObsApproval, Approval: &task.ObservedApproval{HostID: fmt.Sprint("apr_more_", i), Options: options}})
	}
	all, err := svc.Approvals(ctx, Agent, "pull:lead", "", false)
	if err != nil || len(all.Approvals) != task.MaxWaiting+1 {
		t.Fatalf("approvals: %d %v", len(all.Approvals), err)
	}
	last := all.Approvals[len(all.Approvals)-1].ID
	far, err := svc.Task(ctx, Agent, tk.ID, TaskQuery{Originator: "pull:lead", ApprovalID: last})
	if err != nil || far.ApprovalID != last || far.OtherApprovalsOmitted == 0 || far.ApprovalAgo != "1h ago" {
		t.Fatalf("approval %s past the list: %q omitted=%d %v", last, far.ApprovalAgo, far.OtherApprovalsOmitted, err)
	}
	owner, err := svc.Task(ctx, Owner, tk.ID, TaskQuery{})
	if err != nil || owner.AskedAt == "" || owner.AskedAgo != "" || owner.ApprovalAgo != "" || owner.QuestionAgo != "" {
		t.Fatalf("owner: %+v %v", owner.Task, err)
	}
}
