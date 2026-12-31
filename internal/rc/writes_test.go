package rc_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// rigProfile runs no process: the tests import journal records by hand.
var rigProfile = host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
	Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}}

// work delegates a task and starts its first attempt, as the executor
// driver would.
func (r *rig) work(key string) (service.Task, string, *task.Attempt) {
	r.t.Helper()
	ctx := context.Background()
	tk, err := r.svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "orig", Key: key, Profile: "fake", Brief: "fixture brief",
		Cwd: r.t.TempDir(), Worktree: new(bool)})
	if err != nil {
		r.t.Fatal(err)
	}
	c, err := r.st.Context(ctx, tk.ContextID)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.st.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		r.t.Fatal(err)
	}
	a, err := r.st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		r.t.Fatal(a, err)
	}
	r.observe(c.SessionID, task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1})
	return tk, c.SessionID, a
}

// observe imports host journal records for a session.
func (r *rig) observe(session string, obs ...task.Observation) {
	r.t.Helper()
	from := r.journal[session]
	if err := r.st.Import(context.Background(), session, from, from+int64(len(obs)), obs); err != nil {
		r.t.Fatal(err)
	}
	r.journal[session] = from + int64(len(obs))
}

func (r *rig) deviceID(name string) string {
	r.t.Helper()
	list, err := r.svc.Devices(context.Background(), service.Owner)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, d := range list.Devices {
		if d.Name == name {
			return d.ID
		}
	}
	r.t.Fatal("no device", name)
	return ""
}

// column reads one ledger value; NULL is "<null>".
func (r *rig) column(query string, args ...any) string {
	r.t.Helper()
	var v sql.NullString
	if err := r.db.QueryRow(query, args...).Scan(&v); err != nil {
		r.t.Fatal(query, err)
	}
	if !v.Valid {
		return "<null>"
	}
	return v.String
}

func (r *rig) count(query string, args ...any) int {
	r.t.Helper()
	var n int
	if err := r.db.QueryRow(query, args...).Scan(&n); err != nil {
		r.t.Fatal(query, err)
	}
	return n
}

var approvalOptions = json.RawMessage(`[{"optionId":"allow","kind":"allow_once"},{"optionId":"always","kind":"allow_always"},` +
	`{"optionId":"reject","kind":"reject_once"},{"optionId":"plain"}]`)

func TestDecideFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	phone := r.deviceID("phone")
	_, ses, _ := r.work("k1")
	r.observe(ses,
		task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: approvalOptions,
			Request: json.RawMessage(`{"toolCall":{"title":"rm -rf build"}}`)}},
		task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_2", Options: approvalOptions}},
		task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_3", Options: approvalOptions}})
	id := func(host string) string { return r.column(`SELECT id FROM approvals WHERE host_id=?`, host) }
	first, second, third := id("apr_1"), id("apr_2"), id("apr_3")

	// The status lists them; a single read carries the request.
	var v struct {
		Approvals []service.StatusApproval `json:"approvals"`
	}
	if err := json.Unmarshal([]byte(p.expect("status", "status.read", ``, 200)), &v); err != nil || len(v.Approvals) != 3 {
		t.Fatalf("status approvals = %+v %v", v.Approvals, err)
	}
	if body := p.expect("read", "approval.read", `{"id":"`+first+`"}`, 200); !strings.Contains(body, "rm -rf build") {
		t.Fatalf("the request is not shown: %s", body)
	}

	decide := func(name, id, option string, want int) string {
		t.Helper()
		return p.expect(name, "approval.decide", `{"id":"`+id+`","option":"`+option+`"}`, want)
	}
	pending := func() {
		t.Helper()
		if got := r.column(`SELECT COALESCE(decision,'')||'/'||state FROM approvals WHERE id=?`, first); got != "/pending" {
			t.Fatalf("a refused decision changed the approval: %s", got)
		}
	}
	// Refused before any effect: persistent or unknown-kind options, a
	// field of no decision.
	decide("persistent option", first, "always", 403)
	decide("option of no known kind", first, "plain", 403)
	p.expect("unknown field", "approval.decide", `{"id":"`+first+`","option":"allow","reason":"x"}`, 400)
	pending()

	var got service.Approval
	if err := json.Unmarshal([]byte(decide("decide", first, "allow", 200)), &got); err != nil || got.Decision != "allow" ||
		got.DecidedBy != "owner" || got.DeviceID != phone {
		t.Fatalf("decision = %+v %v", got, err)
	}
	// The reply was lost: the device reads it again, and a repeat of the
	// same decision returns it without a second effect.
	p.expect("re-read", "approval.read", `{"id":"`+first+`"}`, 200)
	decide("exact repeat", first, "allow", 200)
	if n := r.count(`SELECT count(*) FROM events WHERE kind='approval.decided' AND detail LIKE ?`, first+"%"); n != 1 {
		t.Fatalf("decision events = %d", n)
	}
	decide("another option", first, "reject", 409)
	if got := r.column(`SELECT decision||'/'||decided_by||'/'||device_id FROM approvals WHERE id=?`, first); got != "allow/owner/"+phone {
		t.Fatalf("recorded = %s", got)
	}

	// Withdrawn by the executor: no longer pending, so a conflict.
	r.observe(ses, task.Observation{Kind: task.ObsApprovalWithdrawn, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_2"}})
	decide("withdrawn", second, "allow", 409)
	if got := r.column(`SELECT COALESCE(decision,'') FROM approvals WHERE id=?`, second); got != "" {
		t.Fatalf("a withdrawn approval took a decision: %s", got)
	}

	// The Mac decides without a device; the owner there may pick a
	// persistent option.
	if _, err := r.svc.Decide(context.Background(), service.Owner, third, service.DecideRequest{Option: "always", Reason: "on the Mac"}); err != nil {
		t.Fatal(err)
	}
	if got := r.column(`SELECT device_id FROM approvals WHERE id=?`, third); got != "<null>" {
		t.Fatalf("a local decision names a device: %s", got)
	}
	decide("unknown approval", "apr_unknown", "allow", 404)
}

var formRequest = json.RawMessage(`{"mode":"form","message":"Which color?","requestedSchema":{"type":"object",` +
	`"properties":{"color":{"type":"string"}},"required":["color"]}}`)

func TestAnswerFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	phone := r.deviceID("phone")
	_, ses, _ := r.work("k1")
	r.observe(ses,
		task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?",
			Request: formRequest}},
		task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_2", Mode: "url", Message: "Sign in",
			URL: "https://example.com/login", Request: json.RawMessage(`{"mode":"url"}`)}})
	form := r.column(`SELECT id FROM questions WHERE host_id='que_1'`)
	url := r.column(`SELECT id FROM questions WHERE host_id='que_2'`)
	answer := func(name, id, fields string, want int) string {
		t.Helper()
		args := `{"id":"` + id + `"`
		if fields != "" {
			args += "," + fields
		}
		return p.expect(name, "question.answer", args+"}", want)
	}

	if body := p.expect("read form", "question.read", `{"id":"`+form+`"}`, 200); !strings.Contains(body, `"name":"color"`) {
		t.Fatalf("the form is not shown: %s", body)
	}
	p.expect("read url", "question.read", `{"id":"`+url+`"}`, 200)
	answer("accept url", url, "", 403)
	// By position: the read has the controls, a refusal names the position.
	if body := p.expect("controls", "question.read", `{"id":"`+form+`"}`, 200); !strings.Contains(body, `"controls":[{"kind":"text","required":true}]`) {
		t.Fatalf("no controls: %s", body)
	}
	if body := answer("no input", form, `"inputs":[]`, 400); !strings.Contains(body, `"field":{"position":0,"name":"color","problem":"give a value"}`) {
		t.Fatalf("the refusal names no field: %s", body)
	}
	answer("no position", form, `"inputs":[{"text":"red"}]`, 400)
	answer("two answers", form, `"inputs":[{"at":0,"text":"red"}],"content":{"color":"red"}`, 400)
	answer("decline url", url, `"decline":true`, 403)
	if got := r.column(`SELECT COALESCE(action,'')||'/'||state FROM questions WHERE id=?`, url); got != "/pending" {
		t.Fatalf("a URL question took a device's answer: %s", got)
	}
	answer("content that fits no field", form, `"content":{"size":3}`, 400)

	var got service.Question
	if err := json.Unmarshal([]byte(answer("answer", form, `"content":{"color":"red"}`, 200)), &got); err != nil ||
		got.Action != "accept" || got.AnsweredBy != "owner" || got.DeviceID != phone {
		t.Fatalf("answer = %+v %v", got, err)
	}
	answer("exact repeat", form, `"content":{"color":"red"}`, 200)
	answer("another answer", form, `"content":{"color":"blue"}`, 409)
	answer("a decline after", form, `"decline":true`, 409)
	if n := r.count(`SELECT count(*) FROM events WHERE kind='question.answered' AND detail LIKE ?`, form+"%"); n != 1 {
		t.Fatalf("answer events = %d", n)
	}
	if got := r.column(`SELECT answered_by||'/'||device_id FROM questions WHERE id=?`, form); got != "owner/"+phone {
		t.Fatalf("recorded = %s", got)
	}
}

func TestCancelFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	phone := r.deviceID("phone")
	tk, ses, a := r.work("k1")
	r.observe(ses, task.Observation{Kind: task.ObsActivity, Turn: 1, Line: "editing main.go"})

	var view struct {
		rcTask
		Brief    *string `json:"brief"`
		Messages any     `json:"messages"`
	}
	if err := json.Unmarshal([]byte(p.expect("read", "task.read", `{"id":"`+tk.ID+`"}`, 200)), &view); err != nil {
		t.Fatal(err)
	}
	if view.AttemptID != a.ID || view.Generation != 0 || view.State != "working" || len(view.Activity) != 1 || view.Brief != nil || view.Messages != nil {
		t.Fatalf("task view = %+v", view)
	}

	cancel := func(name, fields string, want int) string {
		t.Helper()
		args := `{"id":"` + tk.ID + `"`
		if fields != "" {
			args += "," + fields
		}
		return p.expect(name, "task.cancel", args+"}", want)
	}
	unchanged := func() {
		t.Helper()
		if got := r.column(`SELECT cancel_requested||'/'||state FROM tasks WHERE id=?`, tk.ID); got != "0/working" {
			t.Fatalf("a refused cancel changed the task: %s", got)
		}
		if n := r.count(`SELECT count(*) FROM events WHERE task_id=? AND kind LIKE 'task.cancel%'`, tk.ID); n != 0 {
			t.Fatalf("a refused cancel left %d events", n)
		}
	}
	if body := cancel("earlier attempt", `"attemptId":"","generation":0`, 409); !strings.Contains(body, "The task moved on.") {
		t.Fatalf("conflict = %s", body)
	}
	cancel("later generation", `"attemptId":"`+a.ID+`","generation":1`, 409)
	cancel("no fence", "", 400)
	cancel("close is not reachable", `"attemptId":"`+a.ID+`","generation":0,"close":true`, 400)
	unchanged()

	var got rcTask
	for i := 0; i < 2; i++ {
		if err := json.Unmarshal([]byte(cancel("cancel", `"attemptId":"`+a.ID+`","generation":0`, 200)), &got); err != nil ||
			!got.CancelRequested || got.State != "working" {
			t.Fatalf("cancel %d = %+v %v", i, got, err)
		}
	}
	if got := r.column(`SELECT group_concat(COALESCE(device_id,'<null>')) FROM events WHERE task_id=? AND kind='task.cancel.requested'`, tk.ID); got != phone {
		t.Fatalf("cancel events = %s", got)
	}

	// A cancel on the Mac names no device.
	other, _, _ := r.work("k2")
	if _, err := r.svc.Cancel(context.Background(), service.Owner, other.ID, service.CancelRequest{Reason: "on the Mac"}); err != nil {
		t.Fatal(err)
	}
	if got := r.column(`SELECT COALESCE(device_id,'<null>') FROM events WHERE task_id=? AND kind='task.cancel.requested'`, other.ID); got != "<null>" {
		t.Fatalf("a local cancel names a device: %s", got)
	}
	p.expect("unknown task", "task.read", `{"id":"task_unknown"}`, 404)
}

type rcTask struct {
	TaskID          string   `json:"taskId"`
	State           string   `json:"state"`
	CancelRequested bool     `json:"cancelRequested"`
	AttemptID       string   `json:"attemptId"`
	Generation      int64    `json:"generation"`
	Activity        []string `json:"activity"`
}

// The device id is attribution set in process, never from a request: a
// body naming it on the owner socket's types sets nothing, and a call's
// args that name it are refused (boundary 7).
func TestDeviceIDIsNotARequestField(t *testing.T) {
	t.Parallel()
	body := []byte(`{"option":"allow","reason":"x","DeviceID":"dev_x","deviceId":"dev_x","deviceID":"dev_x"}`)
	var d service.DecideRequest
	var a service.AnswerRequest
	var c service.CancelRequest
	for _, v := range []any{&d, &a, &c} {
		_ = json.Unmarshal(body, v)
	}
	if d.DeviceID != "" || a.DeviceID != "" || c.DeviceID != "" {
		t.Fatalf("a request set the device: %q %q %q", d.DeviceID, a.DeviceID, c.DeviceID)
	}
	r := newRig(t)
	p, _ := r.device("phone")
	for _, op := range []string{"approval.decide", "question.answer", "task.cancel", "task.accept", "agent.input", "agent.stop"} {
		p.expect(op, op, `{"id":"x","handle":"x","deviceId":"dev_x"}`, 400)
	}
}

func TestPersistentOptionRefusedOnRepeat(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	_, ses, _ := r.work("k1")
	r.observe(ses, task.Observation{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: approvalOptions}})
	id := r.column(`SELECT id FROM approvals WHERE host_id='apr_1'`)
	if _, err := r.svc.Decide(context.Background(), service.Owner, id, service.DecideRequest{Option: "always", Reason: "Decided on a paired device."}); err != nil {
		t.Fatal(err)
	}
	p.expect("persistent repeat", "approval.decide", `{"id":"`+id+`","option":"always"}`, 403)
	if got := r.column(`SELECT decision||'/'||COALESCE(device_id,'<null>') FROM approvals WHERE id=?`, id); got != "always/<null>" {
		t.Fatalf("recorded = %s", got)
	}
	// The Mac's own repeat still returns its decision.
	if _, err := r.svc.Decide(context.Background(), service.Owner, id, service.DecideRequest{Option: "always", Reason: "Decided on a paired device."}); err != nil {
		t.Fatal(err)
	}
}

func TestAnswerRepeatAfterClose(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	phone := r.deviceID("phone")
	tk, ses, a := r.work("k1")
	r.observe(ses, task.Observation{Kind: task.ObsQuestion, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Mode: "form", Message: "Which color?",
		Request: formRequest}})
	id := r.column(`SELECT id FROM questions WHERE host_id='que_1'`)
	answer := func(name, color string, want int) string {
		t.Helper()
		return p.expect(name, "question.answer", `{"id":"`+id+`","content":{"color":"`+color+`"}}`, want)
	}
	answer("answer", "red", 200)
	// The reply is lost; the host takes the answer, the task completes and
	// the owner closes its context.
	r.observe(ses,
		task.Observation{Kind: task.ObsQuestionAnswered, Turn: 1, Question: &task.ObservedQuestion{HostID: "que_1", Action: "accept", By: "link"}},
		task.Observation{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		task.Observation{Kind: task.ObsTurnEnd, Turn: 1, StopReason: "end_turn"})
	if _, err := r.svc.Close(context.Background(), service.Owner, tk.ContextID, service.OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := r.st.MarkClosed(context.Background(), ses); err != nil {
		t.Fatal(err)
	}
	var got service.Question
	if err := json.Unmarshal([]byte(answer("exact repeat", "red", 200)), &got); err != nil || got.Action != "accept" || got.DeviceID != phone {
		t.Fatalf("repeat = %+v %v", got, err)
	}
	answer("another answer", "blue", 409)
	// One answer from the device; the host's own record is apart.
	if n := r.count(`SELECT count(*) FROM events WHERE kind='question.answered' AND detail=?`, id+" accept"); n != 1 {
		t.Fatalf("answer events = %d", n)
	}
}

func TestInputFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	o, _ := r.device("tablet")
	phone := r.deviceID("phone")
	ses, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	r.work("k1")
	executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
	send := func(dev *peer, name, handle, fields string, want int) string {
		t.Helper()
		return dev.expect(name, "agent.input", `{"handle":"`+handle+`",`+fields+`}`, want)
	}
	inputs := func() int { return r.count(`SELECT COUNT(*) FROM owner_inputs`) }

	send(p, "device in the args", ses.Handle, `"text":"hi","key":"k1","deviceId":"dev_x"`, 400)
	if body := send(p, "text over the limit", ses.Handle, `"text":"`+strings.Repeat("a", 16385)+`","key":"k1"`, 400); !strings.Contains(body, "16 KiB") {
		t.Fatal(body)
	}
	send(p, "no key", ses.Handle, `"text":"hi"`, 400)
	if body := send(p, "executor", executor, `"text":"hi","key":"k1"`, 400); !strings.Contains(body, "view-only") {
		t.Fatal(body)
	}
	send(p, "unknown handle", "nobody", `"text":"hi","key":"k1"`, 404)
	if n := inputs(); n != 0 {
		t.Fatalf("a refused request recorded %d inputs", n)
	}

	// The longest text fits the args bound even when every byte is escaped.
	send(p, "longest text", ses.Handle, `"text":"`+strings.Repeat(`\\`, 16384)+`","key":"k0"`, 200)

	// The rig has no harness plugin: the input is refused with the reason,
	// and the repeat returns that same input.
	var first, again service.InputView
	if err := json.Unmarshal([]byte(send(p, "send", ses.Handle, `"text":"hello","key":"k1"`, 200)), &first); err != nil {
		t.Fatal(err)
	}
	if first.State != task.InputRefused || first.Reason == "" || first.DeviceID != phone || first.Deduplicated {
		t.Fatalf("first = %+v", first)
	}
	if err := json.Unmarshal([]byte(send(p, "repeat", ses.Handle, `"text":"hello","key":"k1"`, 200)), &again); err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || !again.Deduplicated || again.State != first.State {
		t.Fatalf("repeat = %+v, first %+v", again, first)
	}
	send(p, "same key, other text", ses.Handle, `"text":"hello!","key":"k1"`, 409)
	send(o, "same key, other device", ses.Handle, `"text":"hello","key":"k1"`, 409)
	if n := inputs(); n != 2 {
		t.Fatalf("inputs = %d, want 2", n)
	}
	if got := r.column(`SELECT device_id FROM owner_inputs WHERE id=?`, first.ID); got != phone {
		t.Fatalf("device = %s, want %s", got, phone)
	}
}

func TestInputsLookupFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	ses, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	var sent service.InputView
	if err := json.Unmarshal([]byte(p.expect("send", "agent.input", `{"handle":"`+ses.Handle+`","text":"hello","key":"k1"}`, 200)), &sent); err != nil {
		t.Fatal(err)
	}
	var out service.InputsView
	body := p.expect("lookup", "agent.inputs", `{"handle":"`+ses.Handle+`","keys":["k1","k2"]}`, 200)
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Keys) != 2 || !out.Keys[0].Recorded || !out.Keys[0].Open || out.Keys[0].Input == nil || out.Keys[0].Input.ID != sent.ID ||
		out.Keys[0].Input.State != sent.State || out.Keys[0].Input.Text != "" || out.Keys[1].Recorded || out.Keys[1].Input != nil || out.Epoch == "" {
		t.Fatalf("lookup = %s", body)
	}
	if len(out.Inputs) != 1 || out.Inputs[0].ID != sent.ID || out.Inputs[0].Text != "hello" {
		t.Fatalf("open list = %s", body)
	}
	p.expect("no keys", "agent.inputs", `{"handle":"`+ses.Handle+`"}`, 200)
	p.expect("too many keys", "agent.inputs", `{"handle":"`+ses.Handle+`","keys":["`+strings.Repeat(`a","`, 16)+`b"]}`, 400)
	p.expect("an unknown field", "agent.inputs", `{"handle":"`+ses.Handle+`","text":"hello","key":"k9"}`, 400)
	p.expect("unknown handle", "agent.inputs", `{"handle":"nobody","keys":["k1"]}`, 404)
	if n := r.count(`SELECT COUNT(*) FROM owner_inputs`); n != 1 {
		t.Fatalf("lookups recorded inputs: %d", n)
	}
}

func TestStopFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	o, _ := r.device("tablet")
	phone := r.deviceID("phone")
	ses, err := r.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	r.work("k1")
	executor := r.column(`SELECT handle FROM agents WHERE kind='executor'`)
	send := func(dev *peer, name, handle, fields string, want int) string {
		t.Helper()
		return dev.expect(name, "agent.stop", `{"handle":"`+handle+`",`+fields+`}`, want)
	}
	stops := func() int { return r.count(`SELECT COUNT(*) FROM owner_stops`) }

	send(p, "device in the args", ses.Handle, `"turnId":"t1","key":"k1","deviceId":"dev_x"`, 400)
	send(p, "no key", ses.Handle, `"turnId":"t1"`, 400)
	send(p, "no turn", ses.Handle, `"key":"k1"`, 400)
	if body := send(p, "executor", executor, `"turnId":"t1","key":"k1"`, 400); !strings.Contains(body, "Cancel the task instead") {
		t.Fatal(body)
	}
	send(p, "unknown handle", "nobody", `"turnId":"t1","key":"k1"`, 404)
	if n := stops(); n != 0 {
		t.Fatalf("a refused request recorded %d stops", n)
	}

	// The rig has no harness plugin: the stop is refused with the reason,
	// and the repeat returns that same stop.
	var first, again service.StopView
	if err := json.Unmarshal([]byte(send(p, "stop", ses.Handle, `"turnId":"t1","key":"k1"`, 200)), &first); err != nil {
		t.Fatal(err)
	}
	if first.State != task.StopRefused || first.Reason == "" || first.DeviceID != phone || first.TurnID != "t1" {
		t.Fatalf("first = %+v", first)
	}
	if err := json.Unmarshal([]byte(send(p, "repeat", ses.Handle, `"turnId":"t1","key":"k1"`, 200)), &again); err != nil {
		t.Fatal(err)
	}
	if again.ID != first.ID || !again.Deduplicated || again.State != first.State {
		t.Fatalf("repeat = %+v, first %+v", again, first)
	}
	send(p, "same key, other turn", ses.Handle, `"turnId":"t2","key":"k1"`, 409)
	send(o, "same key, other device", ses.Handle, `"turnId":"t1","key":"k1"`, 409)
	if n := stops(); n != 1 {
		t.Fatalf("stops = %d, want 1", n)
	}
}

// The phone's Accept is fenced as its cancel: a stale attempt or
// generation and a missing fence are refused and change nothing; a task
// without a report is a conflict; an accept and its exact repeat return
// the accepted task.
func TestAcceptFromPage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	tk, ses, a := r.work("k1")
	accept := func(name, fields string, want int) string {
		t.Helper()
		args := `{"id":"` + tk.ID + `"`
		if fields != "" {
			args += "," + fields
		}
		return p.expect(name, "task.accept", args+"}", want)
	}
	accept("no report yet", `"attemptId":"`+a.ID+`","generation":0`, 409)
	r.observe(ses, task.Observation{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		task.Observation{Kind: task.ObsTurnEnd, Turn: 1})
	if body := accept("earlier attempt", `"attemptId":"att_old","generation":0`, 409); !strings.Contains(body, "The task moved on.") {
		t.Fatalf("stale attempt = %s", body)
	}
	accept("later generation", `"attemptId":"`+a.ID+`","generation":1`, 409)
	accept("no fence", "", 400)
	accept("unknown field", `"attemptId":"`+a.ID+`","generation":0,"close":true`, 400)
	if got := r.column(`SELECT COALESCE(accepted_at,'') FROM results WHERE task_id=?`, tk.ID); got != "" {
		t.Fatalf("a refused accept accepted: %s", got)
	}
	var got rcTask
	for i := 0; i < 2; i++ {
		if err := json.Unmarshal([]byte(accept("accept", `"attemptId":"`+a.ID+`","generation":0`, 200)), &got); err != nil || got.TaskID != tk.ID {
			t.Fatalf("accept %d = %+v %v", i, got, err)
		}
	}
	if got := r.column(`SELECT COALESCE(accepted_at,'') FROM results WHERE task_id=?`, tk.ID); got == "" {
		t.Fatal("the accept left the result unaccepted")
	}
}

// A swarm parent's accept: its attempt id is empty, so an absent, null or
// repeated attemptId or generation must not reach it as that fence. Each
// is refused before the call and leaves the publication open; the
// explicit empty attempt id and generation 0 accept, and the exact repeat
// returns the same task.
func TestAcceptSwarmParentFromPage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t)
	p, _ := r.device("phone")
	tk, _, err := r.st.DelegateSwarm(ctx, task.SwarmIn{Delegate: task.Delegate{Originator: "orig", Key: "sw", Brief: "Build", Cwd: t.TempDir()},
		Finalizer: "lead", Members: []task.MemberIn{{Name: "lead", Profile: "fake"}, {Name: "other", Profile: "fake"}}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.st.Context(ctx, tk.Swarm.Members[0].ContextID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	a, err := r.st.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	r.observe(c.SessionID, task.Observation{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		task.Observation{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}},
		task.Observation{Kind: task.ObsTurnEnd, Turn: 1})
	open := func(name string) {
		t.Helper()
		got, err := r.st.Get(ctx, tk.ID)
		if err != nil || got.Swarm == nil || got.Swarm.Publication == nil {
			t.Fatalf("%s: parent %+v %v", name, got.Swarm, err)
		}
		if got.Swarm.Publication.AcceptedAt != "" {
			t.Fatalf("%s accepted the parent", name)
		}
	}
	base := `{"id":"` + tk.ID + `",`
	for _, c := range []struct {
		name, fields string
		want         int
	}{
		{"missing attemptId", `"generation":0`, 400},
		{"null attemptId", `"attemptId":null,"generation":0`, 400},
		{"missing generation", `"attemptId":""`, 400},
		{"null generation", `"attemptId":"","generation":null`, 400},
		{"repeated fields", `"attemptId":"stale","attemptId":"","generation":1,"generation":0`, 400},
		{"repeated attemptId", `"attemptId":"","attemptId":"","generation":0`, 400},
		{"repeated in another case", `"attemptId":"stale","AttemptID":"","generation":0`, 400},
		{"stale attempt", `"attemptId":"stale","generation":0`, 409},
		{"later generation", `"attemptId":"","generation":1`, 409},
	} {
		p.expect(c.name, "task.accept", base+c.fields+"}", c.want)
		open(c.name)
	}
	first := p.expect("accept", "task.accept", base+`"attemptId":"","generation":0}`, 200)
	if again := p.expect("repeat", "task.accept", base+`"attemptId":"","generation":0}`, 200); again != first {
		t.Fatalf("the repeat changed: %s, then %s", first, again)
	}
	got, err := r.st.Get(ctx, tk.ID)
	if err != nil || got.Swarm.Publication.AcceptedAt == "" {
		t.Fatalf("not accepted: %+v %v", got.Swarm, err)
	}
}
