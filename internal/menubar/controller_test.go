package menubar

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
)

type fakeUI struct {
	confirmed                                          bool
	confirmations, opens, permissions, quits, handoffs int
	body, opened, guided                               string
	closed                                             bool
	sheet                                              Sheet
}

func (u *fakeUI) IsOpen() bool { return !u.closed }

func (u *fakeUI) Ask(s Sheet) bool {
	u.sheet = s
	u.body = s.Title + "\n" + s.Text
	for _, f := range s.Facts {
		u.body += "\n" + f.Name + ": " + f.Value
	}
	u.body += "\n" + s.Record + "\n[" + s.Act + "]"
	u.confirmations++
	return u.confirmed
}
func (u *fakeUI) OpenURL(link string) bool {
	u.opens++
	u.opened = link
	return true
}
func (u *fakeUI) Guide(grant string)    { u.guided = grant }
func (u *fakeUI) RequestNotifications() { u.permissions++ }
func (u *fakeUI) Quit()                 { u.quits++ }
func (u *fakeUI) Handoff()              { u.handoffs++ }

// An install shows what it writes and asks; a start and a restart keep every
// session and act at once.
func TestInstallAsksAndStartActsAtOnce(t *testing.T) {
	var calls []string
	c := Controller{InstallPlan: func(context.Context) (string, error) { return "Run: cuejack service install", nil },
		Service: func(_ context.Context, v string) error { calls = append(calls, v); return nil }}
	ui := &fakeUI{}
	do := func(raw string) error { return c.Handle(t.Context(), []byte(raw), ui) }
	if err := do(`{"action":"service-install"}`); err != nil || len(calls) != 0 || ui.confirmations != 1 || !strings.Contains(ui.body, "Run: cuejack service install") {
		t.Fatal("an install without its question", err, calls, ui.body)
	}
	for _, v := range []string{"start", "restart"} {
		if err := do(`{"action":"service-` + v + `"}`); err != nil {
			t.Fatal(err)
		}
	}
	ui.confirmed = true
	if err := do(`{"action":"service-install"}`); err != nil || !slices.Equal(calls, []string{"start", "restart", "install"}) || ui.confirmations != 2 {
		t.Fatal(err, calls, ui.confirmations)
	}
	if err := do(`{"action":"service-start","path":"/tmp"}`); err == nil || len(calls) != 3 {
		t.Fatal("unexpected args", calls)
	}
}

// The fake is bound to the owner socket, never TCP or the user's state.
func ownerClient(t *testing.T, handler http.HandlerFunc) *local.Client {
	t.Helper()
	c, _ := ownerSocket(t, handler)
	return c
}

// ownerSocket is ownerClient with the server's listener.
func ownerSocket(t *testing.T, handler http.HandlerFunc) (*local.Client, *net.UnixListener) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cj-mb-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	owner := filepath.Join(dir, "owner")
	if err := os.Mkdir(owner, 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(owner, "owner.sock"))
	if err != nil {
		t.Fatal(err)
	}
	// A daemon of this build: its answers name this wire version.
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, wire.Text)
		handler(w, r)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	c := local.NewClient(dir, service.Owner)
	t.Cleanup(c.Close)
	return c, listener.(*net.UnixListener)
}
func TestOwnerActionsUseCurrentRouteEvidence(t *testing.T) {
	var posts atomic.Int64
	generation := int64(3)
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == "POST" {
			switch r.URL.Path {
			case "/v1/approvals/apr_x/decide":
				var in service.DecideRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Originator != "" || in.Option != "once" {
					t.Errorf("approval payload: %+v %v", in, err)
				}
			case "/v1/questions/q_x/answer":
				var in service.AnswerRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Originator != "" || in.Decline {
					t.Errorf("answer payload: %+v %v", in, err)
				}
			case "/v1/tasks/task_x/cancel":
				var in service.CancelRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Generation == nil || *in.Generation != 3 || in.AttemptID != "att_x" {
					t.Errorf("stop payload: %+v %v", in, err)
				}
			case "/v1/tasks/task_x/resolve":
				var in service.ResolveRequest
				if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Generation == nil || *in.Generation != 3 || !in.ConfirmStopped || in.Reason != "stopped" {
					t.Errorf("resolution payload: %+v %v", in, err)
				}
			default:
				t.Errorf("unexpected write: %s", r.URL.Path)
			}
			posts.Add(1)
			json.NewEncoder(w).Encode(service.Task{})
			return
		}
		switch r.URL.Path {
		case "/v1/approvals/apr_x":
			json.NewEncoder(w).Encode(service.Approval{ID: "apr_x", State: "pending", Options: json.RawMessage(`[{"optionId":"once","kind":"allow_once"}]`), Request: json.RawMessage(`{"command":"rm example"}`)})
		case "/v1/questions/q_x":
			json.NewEncoder(w).Encode(service.Question{ID: "q_x", Mode: "url", URL: "https://example.com"})
		case "/v1/tasks/task_x":
			json.NewEncoder(w).Encode(service.TaskDetail{Task: service.Task{ID: "task_x", State: "input-required", Reason: "owner-resolution", Generation: generation, AttemptID: "att_x"}, Attempts: []service.Attempt{{ID: "att_x", Phase: task.PhaseUncertain}}})
		case "/v1/tasks/task_x/now":
			json.NewEncoder(w).Encode([]service.StatusLine{})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	if err := c.Handle(context.Background(), []byte(`{"action":"task","id":"task_x"}`), ui); err != nil {
		t.Fatal(err)
	}
	if detail := c.Model.Detail.(TaskPage); detail.State != "pending · uncertain" || detail.RawState != "input-required" {
		t.Fatal("detail must use delivery words", detail.State)
	}
	raw := []byte(`{"action":"approve","id":"apr_x","option":"once"}`)
	if err := c.Handle(context.Background(), raw, ui); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ui.body, "rm example") {
		t.Fatal("full request was not shown", ui.body)
	}
	if posts.Load() != 0 {
		t.Fatal("unconfirmed approval")
	}
	ui.confirmed = true
	if err := c.Handle(context.Background(), raw, ui); err != nil {
		t.Fatal(err)
	}
	if err := c.Handle(context.Background(), []byte(`{"action":"question-accept","id":"q_x"}`), ui); err != nil {
		t.Fatal(err)
	}
	if ui.opens != 1 || posts.Load() != 2 {
		t.Fatal(posts.Load(), ui.opens)
	}
	stale := []byte(`{"action":"resolve","id":"task_x","generation":2,"reason":"stopped"}`)
	if err := c.Handle(context.Background(), stale, ui); err == nil {
		t.Fatal("stale generation")
	}
	if posts.Load() != 2 {
		t.Fatal("stale resolution reached owner route")
	}
	fresh := []byte(`{"action":"resolve","id":"task_x","generation":3,"reason":"stopped","confirmStopped":true}`)
	if err := c.Handle(context.Background(), fresh, ui); err != nil {
		t.Fatal(err)
	}
	if posts.Load() != 3 {
		t.Fatal(posts.Load())
	}
	// Stop reads the task again, refuses a changed generation, and cancels
	// only after the owner confirms.
	if err := c.Handle(context.Background(), []byte(`{"action":"task-stop","id":"task_x","generation":2}`), ui); err == nil || posts.Load() != 3 {
		t.Fatal("a stale stop", err, posts.Load())
	}
	ui.confirmed = false
	if err := c.Handle(context.Background(), []byte(`{"action":"task-stop","id":"task_x","generation":3}`), ui); err != nil || posts.Load() != 3 {
		t.Fatal("an unconfirmed stop", err, posts.Load())
	}
	ui.confirmed = true
	if err := c.Handle(context.Background(), []byte(`{"action":"task-stop","id":"task_x","generation":3}`), ui); err != nil || posts.Load() != 4 {
		t.Fatal("a confirmed stop", err, posts.Load())
	}
}

func TestFailedSnapshotDoesNotEstablishNotificationBaseline(t *testing.T) {
	var stage atomic.Int64
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/status":
			if stage.Load() == 0 {
				w.WriteHeader(500)
				w.Write([]byte(`{"error":{"code":"INTERNAL","message":"read failed"}}`))
				return
			}
			s := fixture()
			if stage.Load() == 2 {
				s.Approvals[1].ID = "apr_new"
			}
			json.NewEncoder(w).Encode(s)
		case "/v1/health":
			json.NewEncoder(w).Encode(map[string]string{"api": "1"})
		case "/v1/tasks":
			json.NewEncoder(w).Encode(service.TaskPage{})
		case "/v1/originators":
			json.NewEncoder(w).Encode(service.RegistrationPage{})
		case "/v1/agents":
			json.NewEncoder(w).Encode(service.AgentList{})
		case "/v1/settings":
			json.NewEncoder(w).Encode(service.Settings{})
		case "/v1/setup":
			json.NewEncoder(w).Encode(service.Setup{})
		case "/v1/grants":
			json.NewEncoder(w).Encode(service.GrantList{})
		case "/v1/devices":
			json.NewEncoder(w).Encode(service.DeviceList{Devices: []service.Device{}})
		case "/v1/machines":
			json.NewEncoder(w).Encode(service.MachineList{})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}), Plugins: plugins}

	// The MCP configuration section is fixed: every poll keeps it.
	c.Model.MCP = MCPSection{Note: "note"}
	if m, n := c.Poll(context.Background(), false); len(n) != 0 || m.MCP.Note != "note" {
		t.Fatal(n, m.MCP)
	}
	stage.Store(1)
	if m, n := c.Poll(context.Background(), false); len(n) != 0 || m.MCP.Note != "note" {
		t.Fatal("first valid snapshot must be quiet", n, m.MCP)
	}
	stage.Store(2)
	if _, n := c.Poll(context.Background(), false); len(n) != 1 {
		t.Fatal("new owner item", n)
	}
}

func TestSlowDaemonIsNotOffline(t *testing.T) {
	defer func(s, h time.Duration) { statusTimeout, healthTimeout = s, h }(statusTimeout, healthTimeout)
	statusTimeout, healthTimeout = 200*time.Millisecond, 200*time.Millisecond
	stall := func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	bodyStall := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("{"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	for _, test := range []struct {
		name   string
		status http.HandlerFunc
		// outage ends the listener during the status read: "" keeps it,
		// "missing" removes the socket, "refused" leaves one that refuses.
		outage string
		online bool
		want   string
	}{
		{"no headers", stall, "", true, FaultSlow},
		{"body stalls", bodyStall, "", true, FaultSlow},
		{"socket missing", stall, "missing", false, ""},
		{"connection refused", stall, "refused", false, ""},
	} {
		var l *net.UnixListener
		var c Controller
		c.Client, l = ownerSocket(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/status":
				if test.outage != "" {
					l.SetUnlinkOnClose(true)
					l.Close()
				}
				if test.outage == "refused" {
					if err := testenv.RefusedSocket(l.Addr().String()); err != nil {
						t.Error(err)
					}
				}
				test.status(w, r)
			case "/v1/health":
				bodyStall(w, r)
			default:
				http.NotFound(w, r)
			}
		})
		c.policy.Connection(true, false)
		// The parent context stays live: only the poll's own bounds end reads.
		m, n := c.Poll(context.Background(), false)
		retries := m.Stale
		if m.Online != test.online || (len(n) == 0) != test.online || m.ReadFault != test.want || !retries {
			t.Fatalf("%s: online %v, notifications %v, fault %q", test.name, m.Online, n, m.ReadFault)
		}
	}
}

// A daemon of another build answers every read with a document of its own
// shape; nothing of it is read or published.
func TestDaemonOfAnotherBuild(t *testing.T) {
	for v, want := range map[string]string{"": FaultOlderDaemon, "1": FaultOlderDaemon, strconv.Itoa(wire.Version + 1): FaultNewerDaemon} {
		var c Controller
		c.Client = ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
			if v == "" {
				w.Header().Del(wire.Header)
			} else {
				w.Header().Set(wire.Header, v)
			}
			// A delegated work of an older build: no hours.notes.
			w.Write([]byte(`{"revision":"r","epoch":"e","repositories":[],"delegation":{"hours":{}}}`))
		})
		c.policy.Connection(true, false)
		m, _ := c.Poll(context.Background(), false)
		if !m.Online || m.ReadFault != want || m.StatusRead {
			t.Fatalf("wire %q: online %v, fault %q, read %v", v, m.Online, m.ReadFault, m.StatusRead)
		}
	}
}

// A hide and its undo are one call each, with the page's handles, and ask nothing.
func TestHideIsOneCall(t *testing.T) {
	var got []string
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(b)))
		w.Write([]byte("{}"))
	}), Plugins: plugins}
	ui := &fakeUI{}
	for _, action := range []string{"hide", "unhide"} {
		if err := c.Handle(t.Context(), []byte(`{"action":"`+action+`","ids":["a","b"]}`), ui); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{`POST /v1/agents/hide {"agents":["a","b"]}`, `POST /v1/agents/hide {"agents":["a","b"],"undo":true}`}; !slices.Equal(got, want) || ui.confirmations != 0 {
		t.Fatal(got, ui.confirmations)
	}
	for _, bad := range []string{`{"action":"hide"}`, `{"action":"hide","ids":[]}`, `{"action":"unhide","ids":["../x"]}`, `{"action":"hide","ids":["a"],"id":"a"}`, `{"action":"forget","id":"a"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
}

// A press in the open popover counts though the popover closes while a poll
// still reads; another control still needs it open.
func TestHideCountsAfterAClose(t *testing.T) {
	for action, wrote := range map[string]bool{`{"action":"hide","ids":["a"]}`: true, `{"action":"unhide","ids":["a"]}`: true, `{"action":"agent-remove","id":"a"}`: false} {
		held, release, writes := make(chan struct{}), make(chan struct{}), make(chan string, 1)
		var once sync.Once
		c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/v1/status" {
				once.Do(func() { close(held); <-release })
				return false
			}
			if r.Method != "POST" {
				return false
			}
			writes <- r.URL.Path
			w.Write([]byte("{}"))
			return true
		})
		var open atomic.Bool
		open.Store(true)
		w := StartWorker(t.Context(), c, NewUIQueue(t.Context(), open.Load))
		go func() { <-held; open.Store(w.Submit([]byte(action)) != nil); close(release) }()
		for u := range w.Updates {
			if u.Error != nil || len(writes) > 0 {
				if (len(writes) > 0) != wrote || (u.Error == nil) != wrote {
					t.Fatal(action, u.Error, len(writes))
				}
				break
			}
		}
	}
}

func TestServiceStatusControlsRefreshAndErrorsStayUnknown(t *testing.T) {
	current := JobState{Installed: true, Current: true, Running: true}
	c := pollingController(t, nil)
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		return ServiceSnapshot{Summary: "both jobs current", Daemon: current, MenuBar: current}, nil
	}
	m, _ := c.Poll(context.Background(), true)
	if m.Service != "both jobs current" || m.ServiceControls == nil || m.ServiceControls.Install || m.ServiceControls.Start {
		t.Fatalf("current: %+v", m)
	}
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		return ServiceSnapshot{Summary: "daemon stopped", Daemon: JobState{Installed: true, Current: true}, MenuBar: current}, nil
	}
	m, _ = c.Poll(context.Background(), true)
	if m.ServiceControls == nil || m.ServiceControls.Install || !m.ServiceControls.Start {
		t.Fatalf("stopped: %+v", m)
	}
	// A failed read keeps the last summary, says it was not read, and never
	// carries its error text.
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		return ServiceSnapshot{}, errors.New("probe-service-private-error")
	}
	m, _ = c.Poll(context.Background(), true)
	raw, _ := json.Marshal(m)
	if m.ServiceControls != nil || m.Service != "daemon stopped" || !slices.Contains(m.Unread, PartService) || strings.Contains(string(raw), "probe-service-private-error") {
		t.Fatalf("failed read: controls %+v service %q unread %v", m.ServiceControls, m.Service, m.Unread)
	}
}

// A closed popover's polls leave out only the service manager, whose read starts
// children; they read it with a daemon that does not answer, after one, and
// again after a failed read.
func TestClosedPollsLeaveOutOnlyTheServiceManager(t *testing.T) {
	down, broken, services := false, false, 0
	grants, devices := []service.RemoteGrant{{ID: "g1", Risky: "never"}}, []service.Device{{ID: "dev_1", Name: "iPhone"}}
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case down:
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/v1/grants":
			json.NewEncoder(w).Encode(service.GrantList{Grants: grants})
		case r.URL.Path == "/v1/devices":
			json.NewEncoder(w).Encode(service.DeviceList{Devices: devices})
		default:
			return false
		}
		return true
	})
	c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
		if services++; broken {
			return ServiceSnapshot{}, errors.New("no answer")
		}
		return ServiceSnapshot{Summary: "both jobs"}, nil
	}
	poll := func(what string, open bool, want int) Model {
		t.Helper()
		services = 0
		m, _ := c.Poll(t.Context(), open)
		if services != want || m.Service != "both jobs" {
			t.Errorf("%s: the service manager was read %d times, want %d: %q", what, services, want, m.Service)
		}
		return m
	}
	poll("the first poll", false, 1)
	poll("closed", false, 0)
	grants[0].Risky, devices = "ask", nil
	if m := poll("closed, others changed", false, 0); m.Grants[0].Risky != "ask" || len(m.Devices) != 0 || m.ServiceControls == nil {
		t.Errorf("a closed poll kept old values: %+v %+v", m.Grants, m.Devices)
	}
	poll("open", true, 1)
	down = true
	poll("no daemon", false, 1)
	poll("still none", false, 1)
	down = false
	poll("it is back", false, 1)
	poll("closed again", false, 0)
	broken = true
	poll("open, a failed read", true, 1)
	broken = false
	poll("closed after it", false, 1)
	poll("and again", false, 0)
}

// The page asks for its tokens as the popover opens. The poll of that action
// reads the service manager, once: a slow one holds the owner's next action no
// longer than that.
func TestOpeningReadsTheServiceManagerOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const slow = 2 * time.Second
		over := &overHandler{handler: func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("{}")) }}
		c := &Controller{Client: local.NewClientOver(over, "", service.Owner), Plugins: plugins}
		reads, summary := 0, "both jobs"
		c.ServiceStatus = func(context.Context) (ServiceSnapshot, error) {
			reads++
			time.Sleep(slow)
			return ServiceSnapshot{Summary: summary}, nil
		}
		var open atomic.Bool
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := StartWorker(ctx, c, NewUIQueue(ctx, open.Load))
		var last Model
		go func() {
			for {
				select {
				case u := <-w.Updates:
					last = u.Model
				case <-ctx.Done():
					return
				}
			}
		}()
		time.Sleep(slow + 6*time.Second) // the first poll and a closed one
		synctest.Wait()
		if reads != 1 {
			t.Fatalf("closed: %d reads", reads)
		}
		summary = "daemon stopped"
		open.Store(true)
		at := time.Now()
		if err := w.Submit([]byte(`{"action":"tokens","period":"7d","by":"model","seq":1}`)); err != nil {
			t.Fatal(err)
		}
		for w.Busy() {
			time.Sleep(10 * time.Millisecond)
		}
		synctest.Wait()
		if took := time.Since(at); reads != 2 || took > slow+10*time.Millisecond || last.Service != summary {
			t.Errorf("the opening took %v with %d reads: %q", took, reads-1, last.Service)
		}
	})
}

func TestDirectAddressFromTheSettings(t *testing.T) {
	if got := DirectAddress(service.Settings{OwnerWebPort: 8765, OwnerWebHosts: []string{"localhost:8765", "mac.example.ts.net", "other.example"}}); got != "mac.example.ts.net" {
		t.Fatal(got)
	}
	for _, off := range []service.Settings{{OwnerWebHosts: []string{"mac.example.ts.net"}}, {OwnerWebPort: 8765}, {OwnerWebPort: 8765, OwnerWebHosts: []string{"127.0.0.1"}}} {
		if got := DirectAddress(off); got != "" {
			t.Fatal(got)
		}
	}
}

func TestRelayKeyConfirmation(t *testing.T) {
	var writes atomic.Int64
	key := strings.Repeat("ab", 32)
	waiting := []service.RelayKeyRequest{{ID: "rk_1", DeviceID: "dev_1", Name: "phone", Key: key, Fingerprint: "0123456789abcdef"}}
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/relay-keys":
			json.NewEncoder(w).Encode(waiting)
		case "/v1/relay-keys/rk_1/confirm":
			var in struct{ Key string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Key != key {
				t.Error("wrong confirmation", in)
			}
			writes.Add(1)
			json.NewEncoder(w).Encode(waiting[0])
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	raw := []byte(`{"action":"relay-key","id":"rk_1","key":"` + key + `"}`)
	if err := c.Handle(t.Context(), raw, ui); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"Is this key from “phone”?", "dev_1", "0123456789abcdef", "until you revoke", "[Confirm key]"} {
		if !strings.Contains(ui.body, word) {
			t.Fatal("confirmation omitted", word, ui.body)
		}
	}
	if writes.Load() != 0 {
		t.Fatal("wrote before confirmation")
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), raw, ui); err != nil || writes.Load() != 1 {
		t.Fatal(err, writes.Load())
	}
	other := []byte(`{"action":"relay-key","id":"rk_1","key":"` + strings.Repeat("cd", 32) + `"}`)
	if err := c.Handle(t.Context(), other, ui); err == nil || writes.Load() != 1 {
		t.Fatal("a key that is not waiting was confirmed", err)
	}
	for _, bad := range []string{`{"action":"relay-key","id":"rk_1"}`, `{"action":"relay-key","id":"rk_1","key":"` + strings.Repeat("AB", 32) + `"}`,
		`{"action":"relay-key","id":"../x","key":"` + key + `"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
}

func TestPairingFromMenuBar(t *testing.T) {
	expires := time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339Nano)
	var names []string
	away := true
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if away {
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]any{"message": "The relay does not answer. No code was made.", "code": service.Unavailable})
			return
		}
		if r.URL.Path != "/v1/devices" || r.Method != "POST" {
			t.Error("unexpected route", r.Method, r.URL.Path)
			return
		}
		var in service.EnrollRequest
		json.NewDecoder(r.Body).Decode(&in)
		names = append(names, in.Name)
		json.NewEncoder(w).Encode(service.Enrollment{Name: in.Name, Code: "ABCDE-FGHIJ", ExpiresAt: expires, Pairing: "cjp2.eyJjIjoiQUJDREUifQ", Relay: "relay.example.dev"})
	}), Plugins: plugins}

	ui := &fakeUI{}
	// No code without a route: the row says why, and Retry asks again.
	if err := c.Handle(t.Context(), []byte(`{"action":"enroll"}`), ui); err != nil || c.Model.Pairing != nil || c.Model.PairingError != "The relay does not answer. No code was made." {
		t.Fatalf("a relay that does not answer: %v, %+v, %q", err, c.Model.Pairing, c.Model.PairingError)
	}
	away = false
	if err := c.Handle(t.Context(), []byte(`{"action":"enroll"}`), ui); err != nil || c.Model.PairingError != "" {
		t.Fatal(err, c.Model.PairingError)
	}
	p := c.Model.Pairing
	if len(names) != 1 || names[0] != "" || p == nil || p.Code != "ABCDE-FGHIJ" || p.Text != "cjp2.eyJjIjoiQUJDREUifQ" || p.Relay != "relay.example.dev" || len(p.QR) != 25 || len(p.QR[0]) != 25 {
		t.Fatalf("pairing view = %+v (names %v)", p, names)
	}
	if c.livePairing(time.Now()) != p || c.livePairing(time.Now().Add(11*time.Minute)) != nil || c.pairing != nil {
		t.Fatal("the view must stay until its code expires, then go")
	}
	c.pairing = p
	if err := c.Handle(t.Context(), []byte(`{"action":"pairing-done"}`), ui); err != nil || c.Model.Pairing != nil || c.livePairing(time.Now()) != nil {
		t.Fatal("done keeps the view", err)
	}
	for _, bad := range []string{`{"action":"enroll","name":"phone"}`, `{"action":"pairing-done","name":"x"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
	// A text too long for a QR code is shown without one.
	if v := NewPairingView(service.Enrollment{Pairing: strings.Repeat("x", 3000)}); v.QR != nil || v.Text == "" {
		t.Fatal("an oversized text drew a QR code")
	}
}

func TestRevokeFromMenuBar(t *testing.T) {
	var revokes atomic.Int64
	list := service.DeviceList{Devices: []service.Device{{ID: "dev_12345678", Name: "Robin's iPhone", CreatedAt: "2026-10-28T10:00:00Z"},
		{ID: "dev_revoked1", Name: "old", RevokedAt: "2026-10-01T00:00:00Z"}}}
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/devices" && r.Method == "GET":
			json.NewEncoder(w).Encode(list)
		case r.URL.Path == "/v1/devices/dev_12345678/revoke" && r.Method == "POST":
			revokes.Add(1)
			json.NewEncoder(w).Encode(list.Devices[0])
		default:
			t.Error("unexpected route", r.Method, r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	revoke := []byte(`{"action":"device-revoke","id":"dev_12345678"}`)
	if err := c.Handle(t.Context(), revoke, ui); err != nil || revokes.Load() != 0 || !strings.Contains(ui.body, "Revoke “Robin's iPhone”?") || !strings.Contains(ui.body, "It was paired on Oct 28, 2026 at ") {
		t.Fatalf("declined: %v %d %q", err, revokes.Load(), ui.body)
	}
	ui.confirmed = true
	if err := c.Handle(t.Context(), revoke, ui); err != nil || revokes.Load() != 1 {
		t.Fatalf("confirmed: %v %d", err, revokes.Load())
	}
	for _, gone := range []string{`{"action":"device-revoke","id":"dev_revoked1"}`, `{"action":"device-revoke","id":"dev_unknown1"}`} {
		if err := c.Handle(t.Context(), []byte(gone), ui); err == nil || revokes.Load() != 1 {
			t.Fatal("a device no longer paired was revoked", gone, err)
		}
	}
	for _, bad := range []string{`{"action":"device-revoke"}`, `{"action":"device-revoke","id":"../x"}`, `{"action":"device-revoke","id":"dev_1","name":"x"}`} {
		if _, err := DecodeAction([]byte(bad)); err == nil {
			t.Fatal("invalid action accepted", bad)
		}
	}
}

func (c *Controller) Poll(parent context.Context, open bool) (Model, []Notification) {
	return c.pollVisible(parent, func() bool { return open }, func() bool { return false })
}

func TestRemoveConnectedAgentAndUndo(t *testing.T) {
	var paths []string
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/agents/forget":
			var in service.ForgetAgentRequest
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Agent != "dot-generic-aaaaaa" || in.Reason != "" || in.Scope != service.ScopeMachine {
				t.Error("wrong remove request", in)
			}
			json.NewEncoder(w).Encode(service.AgentView{Handle: in.Agent, Status: "connected", Hidden: true})
		case "/v1/agents/unhide":
			var in service.AgentRequest
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Agent != "dot-generic-aaaaaa" {
				t.Error("wrong unhide request", in)
			}
			json.NewEncoder(w).Encode(service.AgentView{Handle: in.Agent, Status: "connected"})
		default:
			t.Error("unexpected route", r.URL.Path)
		}
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"agent-remove","id":"dot-generic-aaaaaa"}`, `{"action":"agent-unhide","id":"dot-generic-aaaaaa"}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(raw, err)
		}
	}
	if ui.confirmations != 0 || len(paths) != 2 || paths[0] != "/v1/agents/forget" || paths[1] != "/v1/agents/unhide" {
		t.Fatal(ui.confirmations, paths)
	}
	for _, raw := range []string{`{"action":"agent-remove"}`, `{"action":"agent-unhide","id":"a b"}`, `{"action":"agent-remove","id":"x","reason":"r"}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestStoppedHistoryReadsWithoutNativeActions(t *testing.T) {
	var before []string
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/agents/stopped/conversation" {
			t.Error(r.Method, r.URL.Path)
		}
		before = append(before, r.URL.Query().Get("before"))
		_ = json.NewEncoder(w).Encode(service.Conversation{Handle: "stopped", Kind: "session", Items: []service.ConversationItem{{ID: "old", Kind: "agent", Text: "Kept history"}}})
	}), Plugins: plugins}

	ui := &fakeUI{}
	for _, raw := range []string{`{"action":"conversation","id":"stopped"}`, `{"action":"conversation","id":"stopped","text":"pold+/="}`} {
		if err := c.Handle(t.Context(), []byte(raw), ui); err != nil {
			t.Fatal(err)
		}
		if c.Model.Conversation == nil || c.Model.Conversation.Items[0].Text != "Kept history" {
			t.Fatal(c.Model.Conversation)
		}
	}
	if len(before) != 2 || before[1] != "pold+/=" || ui.opens != 0 || ui.confirmations != 0 {
		t.Fatal(before, ui)
	}
}

// Settings keeps all paired devices, independently of the 24-hour home
// notice. A failed list is not an empty list; keys never reach the page.
func TestPairedDevicesSettings(t *testing.T) {
	failed := false
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/devices" {
			if failed {
				http.Error(w, "device list unavailable", 503)
				return
			}
			json.NewEncoder(w).Encode(service.DeviceList{Devices: []service.Device{
				{ID: "old", Name: "Old phone", CreatedAt: "2026-01-01T00:00:00Z", RelayKey: "not for the page"},
				{ID: "gone", Name: "Revoked", RevokedAt: "2026-10-31T00:00:00Z"},
			}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	m, _ := c.pollVisible(t.Context(), func() bool { return true }, func() bool { return false })
	if len(m.Devices) != 1 || m.Devices[0].ID != "old" || m.Devices[0].CreatedAt != "2026-01-01T00:00:00Z" || len(m.Unread) != 0 {
		t.Fatalf("devices: %+v %v", m.Devices, m.Unread)
	}
	raw, _ := json.Marshal(m.Devices)
	if strings.Contains(string(raw), "not for the page") {
		t.Fatal("channel identity leaked to presentation")
	}
	failed = true
	m, _ = c.pollVisible(t.Context(), func() bool { return true }, func() bool { return false })
	// A failed list keeps the last rows and says it was not read, never an
	// empty list.
	if !slices.Equal(m.Unread, []string{PartDevices}) || len(m.Devices) != 1 {
		t.Fatalf("failed device list: %+v %v", m.Devices, m.Unread)
	}
}

func TestListReadKeepsSnapshot(t *testing.T) {
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Write([]byte(`{}`))
			return
		}
		http.Error(w, "fixture failure", http.StatusServiceUnavailable)
	}), Plugins: plugins}

	c.Model = Shape(plugins, service.Status{Repositories: []service.StatusRepository{{Repository: "/repo/.git", Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/repo", Agents: []service.StatusAgent{{Handle: "retained", Status: "idle"}}}}}}})
	c.Model.LastRead = "2026-11-01T01:00:00Z"
	m, _ := c.Poll(t.Context(), true)
	if !m.Stale || m.Reading || m.StatusRead || m.LastRead != "2026-11-01T01:00:00Z" || len(m.Presentation.Repositories) != 1 || m.Presentation.Repositories[0].Workspaces[0].Agents[0].Handle != "retained" {
		t.Fatal(m)
	}
}

// A routine poll over a good snapshot publishes no reading form, so the page
// does not flash a spinner every 5 s; an explicit Retry (the refresh action)
// does.
func TestRoutinePollShowsNoReading(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	c.Model = Shape(plugins, service.Status{})
	w := StartWorker(ctx, c, &fakeUI{})
	next := func() Update { return <-w.Updates }
	if u := next(); u.Model.Reading || !u.Model.StatusRead {
		t.Fatal("a routine poll over a good snapshot showed a reading form", u.Model.Reading)
	}
	if err := w.Submit([]byte(`{"action":"refresh"}`)); err != nil {
		t.Fatal(err)
	}
	if u := next(); u.Model.Reading {
		t.Fatal("the action result is not a reading form")
	}
	if u := next(); !u.Model.Reading {
		t.Fatal("an explicit Retry shows no reading form")
	}
	if u := next(); u.Model.Reading || !u.Model.StatusRead {
		t.Fatal("the Retry read did not finish", u.Model)
	}
}

func TestActionBusyLastsUntilItsPoll(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var hold atomic.Bool
	held, release := make(chan struct{}, 1), make(chan struct{})
	c := &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" && hold.Load() {
			held <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	c.Model = Shape(plugins, service.Status{})
	w := StartWorker(ctx, c, &fakeUI{})
	next := func() Update { return <-w.Updates }
	next() // the first poll's list
	hold.Store(true)
	if err := w.Submit([]byte(`{"action":"dismiss"}`)); err != nil {
		t.Fatal(err)
	}
	if u := next(); !u.Busy {
		t.Fatal("the action's own update ended its busy state before its poll")
	}
	<-held
	if !w.Busy() {
		t.Fatal("the worker is not busy while the action's poll reads")
	}
	idle := func() {
		for w.Busy() {
			time.Sleep(time.Millisecond)
		}
	}
	close(release)
	if u := next(); u.Busy || !u.Model.StatusRead {
		t.Fatal("the poll's list did not end the busy state", u.Busy)
	}
	idle()
	// A failed action has no poll: its update is not busy.
	hold.Store(false)
	if err := w.Submit([]byte(`{"action":"service-start"}`)); err != nil {
		t.Fatal(err)
	}
	if u := next(); u.Error == nil || u.Busy {
		t.Fatal("a failed action stayed busy", u.Error, u.Busy)
	}
	idle()
}

// A click that waits behind a running poll runs after the poll's current
// read.
func TestWaitingClickSkipsTheRestOfThePoll(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var mu sync.Mutex
	var paths []string
	// The first status read is held until the click waits. The action's
	// poll may start as soon as the skipped poll's update is taken; the
	// test waits for its status read to arrive (second), and that read is
	// recorded only after the test has read the paths (snapped). A status
	// read is recorded after its wait; other reads at once.
	held, release := make(chan struct{}, 1), make(chan struct{})
	second, snapped := make(chan struct{}), make(chan struct{})
	var statusReads atomic.Int32
	record := func(path string) {
		mu.Lock()
		paths = append(paths, path)
		mu.Unlock()
	}
	c := &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			wait := snapped
			switch statusReads.Add(1) {
			case 1:
				held <- struct{}{}
				wait = release
			case 2:
				close(second)
			}
			select {
			case <-wait:
			case <-r.Context().Done():
				return
			}
		}
		record(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/settings" {
			json.NewEncoder(w).Encode(service.Settings{Revision: 9})
			return
		}
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	c.Model = Shape(plugins, service.Status{})
	c.Model.Settings, c.Model.SettingsRead, c.Model.Unread = service.Settings{Revision: 5}, true, []string{PartSettings}
	w := StartWorker(ctx, c, &fakeUI{})
	next := func() Update { return <-w.Updates }
	<-held
	if err := w.Submit([]byte(`{"action":"dismiss"}`)); err != nil {
		t.Fatal(err)
	}
	close(release)
	u := next()
	if !u.Model.StatusRead || u.Model.Settings.Revision != 5 || !slices.Contains(u.Model.Unread, PartSettings) {
		t.Fatal("a skipped part did not keep its last view and mark", u.Model.Settings.Revision, u.Model.Unread)
	}
	<-second
	mu.Lock()
	skipped := slices.Clone(paths)
	mu.Unlock()
	close(snapped)
	if !slices.Equal(skipped, []string{"/v1/status"}) {
		t.Fatal("the poll read on while a click waited", skipped)
	}
	next() // the action's own update
	u = next()
	if u.Busy || u.Model.Settings.Revision != 9 || slices.Contains(u.Model.Unread, PartSettings) {
		t.Fatal("the action's poll did not read the parts", u.Model.Settings.Revision, u.Model.Unread)
	}
}

func TestListReadingPublishesBeforeIO(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	c := &Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	// The last read failed: the snapshot is stale, so the poll shows its
	// reading form.
	c.Model = Shape(plugins, service.Status{Repositories: []service.StatusRepository{{Repository: "/repo/.git", Workspaces: []service.StatusWorkspace{{Kind: "local", Path: "/repo", Agents: []service.StatusAgent{{Handle: "kept", Status: "idle"}}}}}}})
	c.Model.StatusRead, c.Model.Stale = false, true
	w := StartWorker(ctx, c, &fakeUI{})
	u := <-w.Updates
	if !u.Model.Reading || u.Model.Presentation.Repositories[0].Workspaces[0].Agents[0].Handle != "kept" {
		t.Fatal(u)
	}
	<-started
	close(release)
	u = <-w.Updates
	if u.Model.Reading || !u.Model.StatusRead || !u.Model.Online || u.Model.LastRead == "" {
		t.Fatal(u)
	}
}

func TestFailedSettingsReadKeepsLastGoodSettings(t *testing.T) {
	var good atomic.Bool
	c := Controller{Client: ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/settings" && !good.Load() {
			w.WriteHeader(500)
			w.Write([]byte(`{"error":{"code":"INTERNAL","message":"read failed"}}`))
			return
		}
		if r.URL.Path == "/v1/settings" {
			json.NewEncoder(w).Encode(service.Settings{Revision: 5, NestedDelegation: true})
			return
		}
		w.Write([]byte(`{}`))
	}), Plugins: plugins}

	m, _ := c.Poll(t.Context(), false)
	if m.SettingsRead || m.Settings.Revision != 0 || !m.Online || !slices.Contains(m.Unread, PartSettings) {
		t.Fatalf("no good read yet: %+v", m)
	}
	webSettings(t, m, "settings-unread")
	good.Store(true)
	if m, _ = c.Poll(t.Context(), false); !m.SettingsRead || m.Settings.Revision != 5 || !m.Settings.NestedDelegation {
		t.Fatalf("good read: %+v", m.Settings)
	}
	webSettings(t, m, "settings-read")
	good.Store(false)
	m, _ = c.Poll(t.Context(), false)
	if !m.SettingsRead || m.Settings.Revision != 5 || !m.Settings.NestedDelegation || !slices.Contains(m.Unread, PartSettings) {
		t.Fatalf("a failed read lost the last good settings: %+v %v", m.Settings, m.Unread)
	}
}

func webSettings(t *testing.T, m Model, test string) {
	t.Helper()
	node := webNode(t)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := nodeCommand(node, "web/review-regressions.cjs", path, test).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// An action is admitted until its follow-up list is published. With the
// one-slot Updates channel full (the page has not taken the action's update),
// the poll's list cannot go out, and the worker stays busy, so no second
// action is accepted early.
func TestActionAdmissionEndsWithItsPublishedList(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	read := make(chan struct{}, 8)
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/v1/agents" {
			read <- struct{}{}
		}
		return false
	})
	c.Model = Shape(plugins, service.Status{}) // a good snapshot: no reading form
	w := StartWorker(ctx, c, &fakeUI{})
	<-w.Updates // the first poll's list
	<-read
	if err := w.Submit([]byte(`{"action":"dismiss"}`)); err != nil {
		t.Fatal(err)
	}
	<-read // the follow-up poll read its last part
	// The list now waits for the full channel.
	for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if !w.Busy() {
			t.Fatal("busy ended before the follow-up list was published")
		}
	}
	if err := w.Submit([]byte(`{"action":"dismiss"}`)); err == nil {
		t.Fatal("a second action was accepted before the list was out")
	}
	if u := <-w.Updates; !u.Busy {
		t.Fatal("the action's update is not busy")
	}
	if u := <-w.Updates; u.Busy {
		t.Fatal("the follow-up list is busy")
	}
	for w.Busy() {
		time.Sleep(time.Millisecond)
	}
}

// A worker that ends while it publishes an action's update (shutdown) leaves
// no busy state behind.
func TestWorkerExitEndsActionBusy(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	read := make(chan struct{}, 8)
	c := pollingController(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/v1/agents" {
			read <- struct{}{}
		}
		return false
	})
	c.Model = Shape(plugins, service.Status{}) // a good snapshot: no reading form
	w := StartWorker(ctx, c, &fakeUI{})
	<-read // the first list now fills the channel, untaken
	if err := w.Submit([]byte(`{"action":"dismiss"}`)); err != nil {
		t.Fatal(err)
	}
	cancel()
	for w.Busy() {
		time.Sleep(time.Millisecond)
	}
}

func TestServiceControlsFromJobState(t *testing.T) {
	current := JobState{Installed: true, Current: true, Running: true}
	for _, tc := range []struct {
		name           string
		daemon, menu   JobState
		install, start bool
	}{
		{"both current running", current, current, false, false},
		{"both missing", JobState{}, JobState{}, true, false},
		{"menu missing", current, JobState{}, true, false},
		{"daemon missing", JobState{}, current, true, false},
		{"daemon outdated", JobState{Installed: true, Running: true}, current, true, false},
		{"menu outdated", current, JobState{Installed: true, Running: true}, true, false},
		{"daemon stopped", JobState{Installed: true, Current: true}, current, false, true},
		{"menu stopped", current, JobState{Installed: true, Current: true}, false, false},
		{"outdated stopped", JobState{Installed: true}, current, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (ServiceSnapshot{Daemon: tc.daemon, MenuBar: tc.menu}).Controls()
			if got.Install != tc.install || got.Start != tc.start {
				t.Fatalf("%+v", got)
			}
		})
	}
}
