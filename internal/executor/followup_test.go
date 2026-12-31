package executor_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func (e *env) goReport() {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.agent, "go"), nil, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// reportsLogged waits until the fake agent logged n task_done results: it
// logs a result after the bridge answers, which may be after the import.
func (e *env) reportsLogged(n int) []string {
	e.t.Helper()
	e.eventually(fmt.Sprintf("%d reports logged", n), func() bool { return len(e.reports()) >= n && e.reports()[0] != "" })
	return e.reports()
}

func (e *env) reports() []string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "reports.log"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func countRecords(dir, typ string) int {
	n := 0
	for _, r := range records(dir) {
		if r.Type == typ {
			n++
		}
	}
	return n
}

// A followUp that waits while the turn runs is shown to the executor in
// place of its first task_done, which is not recorded; the second is, and
// the message counts as sent with that attempt, never dropped.
func TestFollowUpShownBeforeTheReport(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report-on-go")
	e.running(tk, 1)
	m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Text: "Also update the CHANGELOG.", Delivery: task.DeliveryQueue})
	dir := e.hostDir(tk)
	if err != nil || m.Delivery != task.DeliveryQueue || !strings.HasPrefix(m.DeliveryNote, "Held for the running turn") ||
		countRecords(dir, host.RecFollowUpHeld) != 1 {
		t.Fatalf("receipt = %+v %v\n%s", m, err, e.dump(dir))
	}
	e.goReport()
	d := e.wait(tk, "completed", state(task.Completed))
	r := e.reportsLogged(2)
	if len(r) != 2 || !strings.Contains(r[0], "Not recorded: a message waits for this task. Read it, handle it, then call task_done again.") ||
		!strings.Contains(r[0], "Also update the CHANGELOG.") || !strings.Contains(r[0], m.ID) || !strings.Contains(r[1], "Report recorded") {
		t.Fatalf("reports = %q\n%s", r, e.dump(dir))
	}
	if d.Report == nil || d.Report.Summary != "fake report after the message" || len(d.Attempts) != 1 {
		t.Fatalf("task = %+v", d)
	}
	got, err := e.store.MessageByID(e.ctx, m.ID)
	if err != nil || got.State != "sent" || got.AttemptID != d.Attempts[0].ID || !strings.HasPrefix(got.DeliveryNote, "Shown to the executor") {
		t.Fatalf("message = %+v %v", got, err)
	}
	if n := e.noticesOf(tk, task.NoticeDropped); len(n) != 0 {
		t.Fatalf("dropped notices = %+v", n)
	}
}

// With no followUp waiting, the first task_done is recorded.
func TestReportWithoutFollowUp(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report-on-go")
	e.running(tk, 1)
	e.goReport()
	e.wait(tk, "completed", state(task.Completed))
	if r := e.reportsLogged(1); len(r) != 1 || !strings.Contains(r[0], "Report recorded") {
		t.Fatalf("reports = %q", r)
	}
	if n := countRecords(e.hostDir(tk), host.RecFollowUpShown); n != 0 {
		t.Fatalf("%d followup_shown records", n)
	}
}

// pausedService is a service over store with the followUp hand-over and
// no driver: what reaches the host is the admission's hand-over alone.
func (e *env) pausedService(store *task.Store) *service.Service {
	svc := service.New(store, host.ProfilesConfig(plugins, []host.Profile{e.prof}), nil)
	svc.SetFollowUpHolder(executor.NewHolder(store, e.root))
	return svc
}

// A followUp admitted after the turn reported is not held: its receipt
// says so, and it is dropped with the task's end and its sender told.
func TestFollowUpAfterTheReportIsDropped(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report-on-go")
	e.running(tk, 1)
	e.shutdown() // the host journals the report; the ledger does not see it yet
	e.goReport()
	e.eventually("report journaled", func() bool { r := e.reports(); return strings.Contains(r[len(r)-1], "Report recorded") })
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.pausedService(store).Message(e.ctx, service.Agent, tk.ID,
		service.MessageRequest{Originator: "orig", Text: "too late", Delivery: task.DeliveryQueue})
	store.Close()
	if err != nil || !strings.HasPrefix(m.DeliveryNote, "Not held: the running turn reported before the message reached it.") {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	e.daemon()
	e.wait(tk, "completed", state(task.Completed))
	if got, err := e.store.MessageByID(e.ctx, m.ID); err != nil || got.State != "dropped" {
		t.Fatalf("message = %+v %v", got, err)
	}
	if n := e.noticesOf(tk, task.NoticeDropped); len(n) != 1 {
		t.Fatalf("dropped notices = %+v", e.notices())
	}
	if len(e.reports()) != 1 || countRecords(e.hostDir(tk), host.RecFollowUpHeld) != 0 {
		t.Fatalf("reports = %q", e.reports())
	}
}

// The hand-over at admission orders a followUp before any later report,
// with no driver step between: admitted while the driver is paused, then
// the executor reports, the report is refused with the message.
func TestFollowUpHeldBeforeItsReceipt(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report-on-go")
	e.running(tk, 1)
	e.shutdown()
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.pausedService(store).Message(e.ctx, service.Agent, tk.ID,
		service.MessageRequest{Originator: "orig", Text: "must be read before reporting", Delivery: task.DeliveryQueue})
	store.Close()
	if err != nil || !strings.HasPrefix(m.DeliveryNote, "Held for the running turn") {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	e.goReport()
	r := e.reportsLogged(2)
	e.daemon()
	d := e.wait(tk, "completed", state(task.Completed))
	if !strings.Contains(r[0], "must be read before reporting") || !strings.Contains(r[1], "Report recorded") {
		t.Fatalf("reports = %q", r)
	}
	if got, err := e.store.MessageByID(e.ctx, m.ID); err != nil || got.State != "sent" || got.AttemptID != d.Attempts[0].ID {
		t.Fatalf("message = %+v %v", got, err)
	}
}

// A host the hand-over cannot reach does not hold the followUp: the
// receipt says it is queued and may be dropped, and it is when the
// executor reports first.
func TestFollowUpHostUnreachable(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report-on-go")
	e.running(tk, 1)
	dir := e.hostDir(tk)
	e.shutdown()
	// The host keeps serving the socket it opened; its path is gone.
	sock := filepath.Join(dir, host.SocketFile)
	if err := os.Rename(sock, sock+".away"); err != nil {
		t.Fatal(err)
	}
	store, err := task.Open(filepath.Join(e.root, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := e.pausedService(store).Message(e.ctx, service.Agent, tk.ID,
		service.MessageRequest{Originator: "orig", Text: "not handed over", Delivery: task.DeliveryQueue})
	store.Close()
	if err := os.Rename(sock+".away", sock); err != nil {
		t.Fatal(err)
	}
	if err != nil || !strings.HasPrefix(m.DeliveryNote, "Cuejack could not confirm that the executor's host holds the message") ||
		!strings.Contains(m.DeliveryNote, "dropped") {
		t.Fatalf("receipt = %+v %v", m, err)
	}
	e.goReport()
	if r := e.reportsLogged(1); !strings.Contains(r[0], "Report recorded") {
		t.Fatalf("reports = %q", r)
	}
	e.daemon()
	e.wait(tk, "completed", state(task.Completed))
	if got, err := e.store.MessageByID(e.ctx, m.ID); err != nil || got.State != "dropped" || len(e.noticesOf(tk, task.NoticeDropped)) != 1 {
		t.Fatalf("message = %+v %v", got, err)
	}
}

// Many large followUps are shown in batches that fit the link, each shown
// once: messages of 256 KiB reach the executor over several refused reports
// before the report is recorded. A refusal holds 1 MiB of texts, three of
// these; four are the fewest that need a second batch.
func TestFollowUpsShownInBatches(t *testing.T) {
	e := newEnv(t)
	tk := e.delegate("fake:report-on-go")
	e.running(tk, 1)
	const n = 4
	var ids []string
	for i := range n {
		m, err := e.svc.Message(e.ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Key: fmt.Sprintf("big-%d", i),
			Text: fmt.Sprintf("%02d:", i) + strings.Repeat("x", 256<<10-3), Delivery: task.DeliveryQueue})
		if err != nil || !strings.HasPrefix(m.DeliveryNote, "Held") {
			t.Fatalf("message %d: %+v %v", i, m.DeliveryNote, err)
		}
		ids = append(ids, m.ID)
	}
	e.goReport()
	d := e.wait(tk, "completed", state(task.Completed))
	dir := e.hostDir(tk)
	batches := countRecords(dir, host.RecFollowUpShown)
	r := e.reportsLogged(batches + 1)
	if batches < 2 || len(r) != batches+1 || !strings.Contains(r[batches], "Report recorded") || d.Report.Summary != "fake report after the message" {
		t.Fatalf("%d batches, %d replies, last %.200q", batches, len(r), r[len(r)-1])
	}
	seen := 0
	for _, line := range r[:batches] {
		if !strings.Contains(line, "Not recorded:") || len(line) > 4<<20 {
			t.Fatalf("refusal of %d bytes: %.200q", len(line), line)
		}
		seen += strings.Count(line, "Message from the originator")
	}
	if seen != n {
		t.Fatalf("%d messages shown, want %d once each", seen, n)
	}
	for _, id := range ids {
		if m, err := e.store.MessageByID(e.ctx, id); err != nil || m.State != "sent" {
			t.Fatalf("message %s = %s %v", id, m.State, err)
		}
	}
}

// executorOf is the executor handle of a context.
func (e *env) executorOf(contextID string) string {
	e.t.Helper()
	list, _, err := e.store.Agents(e.ctx, false)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, a := range list {
		if a.Kind == task.KindExecutor && a.NativeKey == contextID {
			return a.Handle
		}
	}
	e.t.Fatal("no executor for", contextID)
	return ""
}

// A sibling's send queued to a running turn that cannot be steered goes
// through the same hand-over as an originator's followUp: the recipient's
// first task_done is refused with it, and the message counts as sent, never
// dropped at the task's end.
func TestSiblingSendHeldBeforeTheReport(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=none")
	b := e.delegate("fake:report-on-go")
	e.running(b, 1)
	hb := e.executorOf(b.ContextID)
	a := e.delegate("fake:send=" + hb + " fake:report")
	sender := e.wait(a, "completed", state(task.Completed))
	ha := e.executorOf(a.ContextID)
	dir := e.hostDir(b)
	e.eventually("the sibling's message held", func() bool { return countRecords(dir, host.RecFollowUpHeld) == 1 })
	// The sender's fake agent logs its report after the import: wait for
	// it, so the recipient's two results are the next lines.
	e.reportsLogged(1)
	e.goReport()
	d := e.wait(b, "completed", state(task.Completed))
	r := e.reportsLogged(3)[1:]
	body, _ := json.Marshal("Message from sibling executor " + ha + " (not from the originator):\n~~~\nhello from " + sender.Attempts[0].ID + "\n~~~\nThread thr_")
	if len(r) != 2 || !strings.Contains(r[0], "Not recorded: a message waits for this task. Read it, handle it, then call task_done again.") ||
		!strings.Contains(r[0], strings.Trim(string(body), `"`)) || !strings.Contains(r[1], "Report recorded") {
		t.Fatalf("reports = %q\n%s", r, e.dump(dir))
	}
	if len(d.Messages) != 1 || d.Messages[0].State != "sent" || d.Messages[0].Sender != ha || !strings.HasPrefix(d.Messages[0].DeliveryNote, "Shown to the executor") {
		t.Fatalf("messages = %+v", d.Messages)
	}
	if n := e.noticesOf(a, task.NoticeSibling); len(n) != 0 {
		t.Fatalf("sibling notices = %+v", n)
	}
}

// A refused send reaches the sending task as a message from Cuejack, held
// like any queued message: the sender's report is refused with it. The
// originator gets no sibling notice; the task's record keeps the refusal.
func TestRefusedSendReachesTheSender(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=none")
	a := e.delegate("fake:send=nobody-000000 fake:report-on-go")
	e.running(a, 1)
	dir := e.hostDir(a)
	e.eventually("the refusal held", func() bool { return countRecords(dir, host.RecFollowUpHeld) == 1 })
	e.goReport()
	d := e.wait(a, "completed", state(task.Completed))
	r := e.reportsLogged(2)
	if len(r) != 2 || !strings.Contains(r[0], "Message from Cuejack") ||
		!strings.Contains(r[0], "Cuejack did not deliver your message to nobody-000000: no agent has this handle") ||
		!strings.Contains(r[0], "Its text begins: hello from "+d.Attempts[0].ID) || !strings.Contains(r[1], "Report recorded") {
		t.Fatalf("reports = %q\n%s", r, e.dump(dir))
	}
	if len(d.Messages) != 1 || !d.Messages[0].FromCuejack || d.Messages[0].Sender != "" || d.Messages[0].State != "sent" {
		t.Fatalf("messages = %+v", d.Messages)
	}
	if n := e.noticesOf(a, task.NoticeSibling); len(n) != 0 {
		t.Fatalf("sibling notices = %+v", n)
	}
}
