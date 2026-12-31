package menubar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

func TestSwitchesActAtOnceAndClosedActionsDoNot(t *testing.T) {
	var writes atomic.Int64
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" {
			t.Errorf("unexpected method %s", r.Method)
		}
		writes.Add(1)
		json.NewEncoder(w).Encode(service.Settings{})
	}), Plugins: plugins}

	ui := &fakeUI{}
	// A switch is its own way back: none of them asks.
	for _, raw := range []string{`{"action":"keep","value":true,"revision":1}`, `{"action":"nested","value":true,"revision":1}`} {
		if err := c.Handle(context.Background(), []byte(raw), ui); err != nil {
			t.Fatal(err)
		}
	}
	if ui.confirmations != 0 || writes.Load() != 2 {
		t.Fatal("a switch asked, or did not act", ui, writes.Load())
	}
	ui.closed = true
	for _, raw := range []string{`{"action":"keep","value":true,"revision":1}`, `{"action":"notifications"}`, `{"action":"task","id":"task_x"}`, `{"action":"quit"}`, `{"action":"workspace","path":"/tmp/x"}`} {
		if err := c.Handle(context.Background(), []byte(raw), ui); err == nil {
			t.Fatal("closed popover accepted", raw)
		}
	}
	if writes.Load() != 2 || ui.permissions != 0 || ui.quits != 0 {
		t.Fatal("closed effects", ui)
	}
	ui.closed = false
	if err := c.Handle(context.Background(), []byte(`{"action":"notifications"}`), ui); err != nil || ui.permissions != 1 {
		t.Fatal(err, ui)
	}
}

func TestURLReviewShowsControlsAndParsedURL(t *testing.T) {
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unconfirmed URL was answered")
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(service.Question{ID: "q_x", Mode: "url", Message: "Continue safely\x00\u202e", URL: "https://example.com/auth?scope=a%20b"})
	}), Plugins: plugins}

	ui := &fakeUI{}
	if err := c.Handle(context.Background(), []byte(`{"action":"question-accept","id":"q_x"}`), ui); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ui.body, `Continue safely\u0000\u202e`) || ui.sheet.Facts[0] != (Fact{Name: "Link", Value: "https://example.com/auth?scope=a%20b"}) || ui.opens != 0 {
		t.Fatal("URL or controls hidden", ui.body)
	}
}

// Real wire routes; unknown routes fail, with no real daemon or state.
func pollingController(t *testing.T, extra func(http.ResponseWriter, *http.Request) bool) *Controller {
	return &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if extra != nil && extra(w, r) {
			return
		}
		var body any
		switch r.URL.Path {
		case "/v1/status":
			body = service.Status{}
		case "/v1/tasks":
			body = service.TaskPage{}
		case "/v1/originators":
			body = service.RegistrationPage{}
		case "/v1/agents":
			body = service.AgentList{}
		case "/v1/settings":
			body = service.Settings{}
		case "/v1/setup":
			body = service.Setup{}
		case "/v1/grants":
			body = service.GrantList{}
		case "/v1/devices":
			body = service.DeviceList{Devices: []service.Device{}}
		case "/v1/machines":
			body = service.MachineList{}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		json.NewEncoder(w).Encode(body)
	}), Plugins: plugins}

}
func TestPollLivenessAggregatesActualBindings(t *testing.T) {
	for _, tc := range []struct {
		name       string
		agents     []service.AgentView
		originator string
		notify     bool
	}{
		{"live-before-gone", []service.AgentView{{Kind: "session", Harness: "codex", NativeKey: "shared", Originator: "codex:shared", Status: "idle"}, {Kind: "session", Harness: "codex", NativeKey: "shared", Originator: "codex:shared", Status: "gone"}}, "codex:shared", false},
		{"gone-before-live", []service.AgentView{{Kind: "session", Harness: "codex", NativeKey: "shared", Originator: "codex:shared", Status: "gone"}, {Kind: "session", Harness: "codex", NativeKey: "shared", Originator: "codex:shared", Status: "working"}}, "codex:shared", false},
		{"joined-gone", []service.AgentView{{Kind: "joined", Handle: "agt_gone", Harness: "generic", NativeKey: "connection", Status: "gone"}}, "joined:agt_gone", true},
		{"gone-and-unknown", []service.AgentView{{Kind: "session", Harness: "codex", NativeKey: "shared", Originator: "codex:shared", Status: "gone"}, {Kind: "session", Harness: "codex", NativeKey: "shared", Originator: "codex:shared", Status: "unverifiable"}}, "codex:shared", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var completed atomic.Bool
			c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/v1/agents":
					json.NewEncoder(w).Encode(service.AgentList{Agents: tc.agents})
					return true
				case "/v1/tasks":
					row := service.Task{ID: "task_x", Brief: "Result", Originator: tc.originator, State: "working"}
					if completed.Load() {
						row.State = "completed"
						row.Report = &service.Report{Summary: "done"}
					}
					json.NewEncoder(w).Encode(service.TaskPage{Tasks: []service.Task{row}})
					return true
				}
				return false
			})
			c.Poll(context.Background(), false)
			completed.Store(true)
			_, notes := c.Poll(context.Background(), false)
			if (len(notes) > 0) != tc.notify {
				t.Fatal(notes)
			}
		})
	}
}

// The lists behind the notifications are read again only for another status, a
// commit, a failed read or a minute; a change of the status loses no notification.
func TestListsAreReadForAnotherStatus(t *testing.T) {
	var reads atomic.Int32
	var click, clicked atomic.Bool // a click comes after the lists
	status, failed, down := service.Status{Run: "run_1", Revision: "r_1"}, false, ""
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case down:
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		case "/v1/status":
			json.NewEncoder(w).Encode(status)
			return true
		case "/v1/health":
			w.Write([]byte("{}"))
			return true
		case "/v1/agents":
			clicked.Store(click.Load())
		case "/v1/tasks":
			reads.Add(1)
			row := service.Task{ID: "task_x", Brief: "Work", State: "working"}
			if failed {
				row.State = "failed"
			}
			json.NewEncoder(w).Encode(service.TaskPage{Tasks: []service.Task{row}})
			return true
		}
		return false
	})
	poll := func(what string, want int32, notes int) {
		t.Helper()
		before := reads.Load()
		_, got := c.pollVisible(context.Background(), func() bool { return false }, clicked.Load)
		if n := reads.Load() - before; n != want || len(got) != notes {
			t.Fatalf("%s: %d reads of the tasks, %d notifications", what, n, len(got))
		}
	}
	poll("a start", 1, 0)
	poll("the same status", 0, 0)
	status.Commits++ // it failed after the status was read, and the status shows no other thing
	failed = true
	click.Store(true)
	poll("a commit, then a click", 1, 0)
	click.Store(false)
	clicked.Store(false)
	poll("the poll after the click", 1, 1)
	failed = false
	status.Revision = "r_2"
	down = "/v1/agents"
	poll("a list that failed", 1, 0)
	down = ""
	poll("the read after it", 1, 0)
	poll("the same status again", 0, 0)
	status.Run = "run_2"
	poll("another run of the daemon", 1, 0)
	down = "/v1/status"
	poll("a status that failed", 0, 0)
	down = ""
	poll("a reconnect", 1, 0)
	c.observed.at = c.observed.at.Add(-observedFor)
	poll("a minute later", 1, 0)
}
func TestSelectedDetailRefreshesEveryPoll(t *testing.T) {
	var completed atomic.Bool
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/v1/tasks/task_x/now" {
			json.NewEncoder(w).Encode([]service.StatusLine{{At: "2026-11-03T01:00:00Z", Text: "Now line"}})
			return true
		}
		if r.URL.Path != "/v1/tasks/task_x" {
			return false
		}
		d := service.TaskDetail{Task: service.Task{ID: "task_x", State: "working"}, Activity: []string{"before"}}
		if completed.Load() {
			d.State = "completed"
			d.Report = &service.Report{Summary: "new result"}
			d.Activity = []string{"after"}
		}
		json.NewEncoder(w).Encode(d)
		return true
	})
	if err := c.Handle(context.Background(), []byte(`{"action":"task","id":"task_x"}`), &fakeUI{}); err != nil {
		t.Fatal(err)
	}
	completed.Store(true)
	m, _ := c.Poll(context.Background(), true)
	d := m.Detail.(TaskPage)
	if len(d.Now) != 1 || d.Now[0].Text != "Now line" || d.RawState != "completed" {
		t.Fatalf("the page's Now and raw state: %+v", d)
	}
	if d.ID != "task_x" || d.State != "delivered" || d.Report.Summary != "new result" || d.Activity[0] != "after" {
		t.Fatal(d)
	}
	if err := c.Handle(context.Background(), []byte(`{"action":"dismiss"}`), &fakeUI{}); err != nil {
		t.Fatal(err)
	}
	m, _ = c.Poll(context.Background(), true)
	if m.Detail != nil {
		t.Fatal("dismissed selection reappeared")
	}
}
func TestInstallHandoffOnlyAfterSuccess(t *testing.T) {
	for _, success := range []bool{false, true} {
		c := Controller{QuitAfterInstall: true, InstallPlan: func(context.Context) (string, error) { return "install then hand off", nil }, Service: func(context.Context, string) error {
			if !success {
				return errors.New("bootstrap failed")
			}
			return nil
		}}
		ui := &fakeUI{confirmed: true}
		err := c.Handle(context.Background(), []byte(`{"action":"service-install"}`), ui)
		if (err == nil) != success || (ui.handoffs == 1) != success || ui.quits != 0 {
			t.Fatal(success, err, ui.handoffs, ui.quits)
		}
	}
}
func TestWorkerKeepsUIResponsiveDuringBlockedIO(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	c := pollingController(t, nil)
	c.InstallPlan = func(context.Context) (string, error) {
		close(started)
		select {
		case <-release:
			return "start", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	c.Service = func(context.Context, string) error { return nil }
	var open atomic.Bool
	open.Store(true)
	q := NewUIQueue(ctx, open.Load)
	w := StartWorker(ctx, c, q)
	list := func() Update {
		for {
			if u := <-w.Updates; !u.Model.Reading {
				return u
			}
		}
	}
	list() // the first poll's
	if err := w.Submit([]byte(`{"action":"service-install"}`)); err != nil {
		t.Fatal(err)
	}
	<-started
	ui := &fakeScreen{}
	q.RunNext(ui) // main event loop remains free while supervisor is blocked
	ui.Quit()
	if !w.Busy() || ui.quits != 1 {
		t.Fatal("busy/Quit state")
	}
	if err := w.Submit([]byte(`{"action":"notifications"}`)); err == nil {
		t.Fatal("second action admitted while busy")
	}
	close(release)
	for len(ui.sheets) == 0 {
		q.RunNext(ui)
		time.Sleep(time.Millisecond)
	}
	// The question waits for the page, not for the event thread.
	if !w.Busy() || w.Submit([]byte(`{"action":"refresh"}`)) == nil {
		t.Fatal("an action was taken over the question")
	}
	q.Answer(ui.sheets[0].ID, true)
	// The action's own update stays busy until its poll's list.
	if u := <-w.Updates; u.Error != nil || !u.Busy {
		t.Fatal(u)
	}
	if list().Busy {
		t.Fatal("the poll's list is busy")
	}
	// Admission ends right after the list is published.
	for w.Busy() {
		time.Sleep(time.Millisecond)
	}
	open.Store(false)
	if err := w.Submit([]byte(`{"action":"notifications"}`)); err == nil {
		t.Fatal("closed submit")
	}
}

func TestQueuedPermissionRechecksOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var open atomic.Bool
	open.Store(true)
	q := NewUIQueue(ctx, open.Load)
	ui := &fakeScreen{}
	done := make(chan struct{})
	go func() { q.RequestNotifications(); close(done) }()
	open.Store(false)
	ui.closed = true
	for {
		q.RunNext(ui)
		select {
		case <-done:
			if ui.permissions != 0 {
				t.Fatal("closed queued permission caused an effect")
			}
			return
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func TestWorkerCloseDuringPollNotifiesUnseenApproval(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int64
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1/status" {
			return false
		}
		n := reads.Add(1)
		if n == 2 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return true
			}
		}
		s := service.Status{}
		if n >= 2 {
			s.Approvals = []service.StatusApproval{{ID: "apr_unseen", TaskID: "task_x", Summary: "Owner alone decides", Escalated: true}}
		}
		json.NewEncoder(w).Encode(s)
		return true
	})
	var open atomic.Bool
	open.Store(true)
	w := StartWorker(ctx, c, NewUIQueue(ctx, open.Load))
	next := func() Update {
		for {
			if u := <-w.Updates; !u.Model.Reading {
				return u
			}
		}
	}
	if u := next(); len(u.Notifications) != 0 {
		t.Fatal("startup was not quiet")
	}
	// An ordinary page action triggers the second poll without waiting five seconds.
	if err := w.Submit([]byte(`{"action":"dismiss"}`)); err != nil {
		t.Fatal(err)
	}
	next() // action completion precedes its refresh
	<-started
	open.Store(false)
	close(release) // the new approval has never appeared in an open popover
	if u := next(); len(u.Model.Needs) != 1 || len(u.Notifications) != 1 || u.Notifications[0].ID != "approval:apr_unseen" {
		t.Fatal("close during poll suppressed unseen approval", u)
	}
	if u := next(); len(u.Notifications) != 0 || len(u.Model.Needs) != 1 {
		t.Fatal("subsequent closed poll did not deduplicate", u)
	}
}

// A click that comes during the task read stops its next page and the
// originator and agent reads; one that comes during the last observation read
// stops the setup read, and the poll then sends no item notification, though
// the popover is closed.
func TestWaitingClickStopsEachReadAndNotification(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var arm, clicked, failed atomic.Bool
	at := "/v1/tasks"
	handler := func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if arm.Load() && r.URL.Path == at {
			clicked.Store(true)
		}
		if r.URL.Path == "/v1/tasks" {
			page := service.TaskPage{}
			if failed.Load() {
				page.Tasks = []service.Task{{ID: "task_new", Brief: "Build", State: "failed"}}
			}
			if r.URL.Query().Get("cursor") == "" {
				page.NextCursor = "p2"
			}
			json.NewEncoder(w).Encode(page)
			return true
		}
		return false
	}
	c := pollingController(t, handler)
	read := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := slices.Clone(paths)
		paths = nil
		return out
	}
	closed := func() bool { return false }
	c.Poll(t.Context(), false) // the quiet baseline
	read()

	arm.Store(true)
	c.pollVisible(t.Context(), closed, clicked.Load)
	got := read()
	if n := slices.Index(got, "/v1/tasks"); n < 0 || slices.Contains(got[n+1:], "/v1/tasks") ||
		slices.Contains(got, "/v1/originators") || slices.Contains(got, "/v1/agents") {
		t.Fatal("reads started after the click came during the task read", got)
	}

	// The control: with no click, a new failed task notifies.
	arm.Store(false)
	clicked.Store(false)
	ctrl := pollingController(t, handler)
	ctrl.Poll(t.Context(), false)
	failed.Store(true)
	if _, notes := ctrl.Poll(t.Context(), false); len(notes) == 0 {
		t.Fatal("the control sent no notification")
	}
	read()
	c.setupAt = time.Time{}

	at = "/v1/agents"
	arm.Store(true)
	_, notes := c.pollVisible(t.Context(), closed, clicked.Load)
	got = read()
	if len(notes) != 0 || slices.Contains(got, "/v1/setup") {
		t.Fatal("a poll with a skipped part notified or read on", notes, got)
	}
}

// The first model already says if the build has the phone app, also when no daemon
// answers (the public tree is the one where it has none).
func TestFirstFailedPollKnowsThePhoneApp(t *testing.T) {
	c := &Controller{Client: local.NewClient(t.TempDir(), service.Owner)}
	w := StartWorker(t.Context(), c, NewUIQueue(t.Context(), func() bool { return true }))
	for {
		u := <-w.Updates
		if u.Model.NoPhoneApp == service.PhoneApp {
			t.Fatalf("%+v", u.Model)
		}
		if !u.Model.Reading {
			if u.Model.Online {
				t.Fatal("a daemon answered")
			}
			return
		}
	}
}
