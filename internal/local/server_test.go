package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
)

var fakeProfile = host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
	Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}

// handler serves store on one role's routes, without executor sessions.
func handler(s *task.Store, role service.Role) http.Handler {
	plugins, err := harness.NewRegistry(hostedOnly{claude.Plugin{}}, hostedOnly{codex.Plugin{}})
	if err != nil {
		panic(err)
	}
	return newHandler(service.New(s, host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), plugins), role, Environment{}, nil, nil)
}

func openStore(t *testing.T) *task.Store {
	t.Helper()
	dir := t.TempDir()
	freshLedger(t, dir)
	s, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// serveHTTP serves one request of a client of this build: it names this
// wire version, which the owner socket checks.
func serveHTTP(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(wire.Header, wire.Text)
	h.ServeHTTP(w, r)
	return w
}

func TestUnixSocketLifecycleAndOwnership(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-local-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	work := filepath.Join(dir, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	start := func() (context.CancelFunc, chan error) {
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan error, 1)
		ready := testenv.NewReady()
		go func() {
			done <- ServeWithOptions(ctx, dir, ready, Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile})})
		}()
		t.Cleanup(stop)
		ready.Wait(t, done)
		return stop, done
	}
	stop, done := start()
	c := NewClient(dir, service.Agent)
	defer c.Close()
	ctx := t.Context()
	// Already cancelled: a second daemon that took the lock would return
	// at once without an error instead of serving.
	late, cancel := context.WithCancel(ctx)
	cancel()
	if err := ServeWithOptions(late, dir, io.Discard, Options{}); err == nil {
		t.Fatal("second daemon took ownership")
	}
	// The profile is disabled first, so the task is retained without an executor session.
	owner := NewClient(dir, service.Owner)
	defer owner.Close()
	var settings service.Settings
	patch := service.SettingsPatch{Revision: new(int64), Profiles: map[string]bool{"fake": false}}
	var denied *service.Error
	if err := c.Call(ctx, "PATCH", "/v1/settings", patch, &settings); !errors.As(err, &denied) || denied.Code != service.PermissionDenied {
		t.Fatalf("agent socket changed settings: %v", err)
	}
	if err := owner.Call(ctx, "PATCH", "/v1/settings", patch, &settings); err != nil || settings.Revision != 1 {
		t.Fatalf("owner socket: %+v %v", settings, err)
	}
	var delegated service.Task
	if err := c.Call(ctx, "POST", "/v1/delegate", service.DelegateRequest{Originator: "o", Key: "one", Profile: "fake", Brief: "fixture", Cwd: work, Worktree: new(bool)}, &delegated); err != nil {
		t.Fatal(err)
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	stop, done = start()
	defer func() { stop(); <-done }()
	var out service.TaskDetail
	if err := c.Call(ctx, "GET", "/v1/tasks/"+delegated.ID+"?originator=o", nil, &out); err != nil || out.ID != delegated.ID || out.State != task.Submitted {
		t.Fatalf("task after restart: %+v %v", out, err)
	}
	// Each socket sits alone in a private directory, so a sandbox can allow
	// the agent directory without reaching the owner socket.
	agentSocket, ownerSocket := SocketPath(dir, service.Agent), SocketPath(dir, service.Owner)
	if filepath.Dir(agentSocket) == filepath.Dir(ownerSocket) {
		t.Fatal("agent and owner sockets share a directory")
	}
	for _, path := range []string{filepath.Join(dir, "tasks.db"), agentSocket, ownerSocket, filepath.Dir(agentSocket), filepath.Dir(ownerSocket)} {
		st, err := os.Lstat(path)
		if err != nil || st.Mode().Perm()&0077 != 0 {
			t.Fatalf("state permissions for %s: %v", path, err)
		}
	}
}

func TestMalformedRequestsCannotQueueWork(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	h := handler(s, service.Agent)
	valid := `"originator":"o","key":"one","profile":"fake","cwd":"/tmp"`
	for _, body := range []string{
		`{` + valid + `,"brief":"fixture","extra":true}`,
		`{` + valid + `,"brief":"fixture"} {}`,
		`{` + valid + `,"brief":""}`,
		`{"originator":"o","key":"one","profile":"missing","cwd":"/tmp","brief":"b"}`,
		`{"originator":"o","key":"one","profile":"fake","cwd":"/nonexistent-cuejack","brief":"b"}`,
		strings.Repeat("x", 1024*1024+1),
	} {
		if w := serveHTTP(h, "POST", "/v1/delegate", body); w.Code != http.StatusBadRequest {
			t.Fatalf("malformed input returned %d: %s", w.Code, w.Body)
		}
	}
	w := serveHTTP(h, "GET", "/v1/tasks?originator=o&all=true", "")
	var page service.TaskPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Tasks) != 0 {
		t.Fatalf("malformed requests created work: %d %v", len(page.Tasks), err)
	}
}

// Decode errors name JSON fields and kinds, never Go types.
func TestDecodeErrorsNameJSONFields(t *testing.T) {
	t.Parallel()
	h := handler(openStore(t), service.Owner)
	for body, want := range map[string]string{
		`{"generation":"zero","confirmStopped":true,"reason":"r"}`: "field generation must be an integer",
		`{"generation":0,"confirmStopped":"yes","reason":"r"}`:     "field confirmStopped must be true or false",
		`{"generation":0,"reason":7}`:                              "field reason must be a string",
		`[1]`:                                                      "request body must be a JSON object",
		`{"generation":`:                                           "request body is not valid JSON",
		`{"bogus":1}`:                                              `unknown field "bogus"`,
	} {
		w := serveHTTP(h, "POST", "/v1/tasks/task_x/resolve", body)
		var e service.Error
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Code != service.InvalidArgument || e.Message != want {
			t.Fatalf("%s: %d %s, want %q", body, w.Code, w.Body, want)
		}
		if strings.Contains(e.Message, "Go ") || strings.Contains(e.Message, "struct") || strings.Contains(e.Message, "int64") {
			t.Fatalf("%s exposes Go types: %s", body, e.Message)
		}
	}
}

func TestSettingsAPIRevision(t *testing.T) {
	t.Parallel()
	h := handler(openStore(t), service.Owner)
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"revision":0,"keepAwake":"off"}`, 200},
		{`{"revision":0,"keepAwake":"onPower"}`, 409},
		{`{"keepAwake":"onPower"}`, 400},
		{`{"revision":1,"profiles":{"unknown":false}}`, 400},
		{`{"revision":1,"unknown":true}`, 400},
		{`{"revision":1,"remoteMCPPort":80}`, 400},
		{`{"revision":1,"ownerWebMachines":[{"name":"studio","url":"http://studio.ts.net"}]}`, 400},
		{`{"revision":1,"ownerWebMachines":[{"name":"studio","url":"https://studio.ts.net","extra":1}]}`, 400},
		{`{"revision":1,"nestedDelegation":false}`, 200},
		{`{"revision":2,"ownerWebMachines":[{"name":"studio","url":"https://studio.ts.net/"}]}`, 400},
		{`{"revision":2,"executorSleepAfter":-1}`, 400},
		{`{"revision":2,"executorSleepAfter":10081}`, 400},
		{`{"revision":2,"keepAwake":"always"}`, 400},
		{`{"revision":2,"keepAwake":""}`, 400},
	} {
		if w := serveHTTP(h, "PATCH", "/v1/settings", test.body); w.Code != test.status {
			t.Fatalf("%s returned %d, expected %d: %s", test.body, w.Code, test.status, w.Body)
		}
	}
	var settings service.Settings
	if err := json.Unmarshal(serveHTTP(h, "GET", "/v1/settings", "").Body.Bytes(), &settings); err != nil || settings.Revision != 2 || settings.KeepAwake != task.KeepAwakeOff ||
		settings.ExecutorSleepAfter != nil {
		t.Fatalf("settings changed on failed patch: %+v %v", settings, err)
	}
}

// The executor sleep window is absent until the owner sets it
// (10 minutes); 0 turns it off and stays 0, not absent.
func TestExecutorSleepSetting(t *testing.T) {
	t.Parallel()
	if got := (task.Settings{}).SleepAfter(); got != 10 {
		t.Fatalf("default window = %d minutes, want 10", got)
	}
	h := handler(openStore(t), service.Owner)
	for i, body := range []string{`{"revision":0,"executorSleepAfter":0}`, `{"revision":1,"executorSleepAfter":45}`} {
		var s service.Settings
		w := serveHTTP(h, "PATCH", "/v1/settings", body)
		if err := json.Unmarshal(w.Body.Bytes(), &s); w.Code != 200 || err != nil || s.ExecutorSleepAfter == nil || *s.ExecutorSleepAfter != []int{0, 45}[i] {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

// Every owner-only route is reachable on the agent socket but answers
// permission_denied before touching state; the owner socket reaches the
// operation itself.
// The agent API routes kept for `cuejack mcp` processes from before the
// relay are gone: each answers the router's own 404 or 405, as any route
// the daemon does not serve, never a service error.
func TestPreRelayRoutesAreGone(t *testing.T) {
	t.Parallel()
	agent := handler(openStore(t), service.Agent)
	for _, op := range []struct{ method, path string }{
		{"POST", "/v1/notices/claim"}, {"POST", "/v1/originators"},
		{"GET", "/v1/waiters/liveness?originator=me"}, {"POST", "/v1/agents"}, {"POST", "/v1/agents/mcp"},
		{"POST", "/v1/agents/join"}, {"POST", "/v1/agents/bind"}, {"POST", "/v1/agents/leave"},
		{"POST", "/v1/peer/report"}, {"POST", "/v1/peer/decline"}, {"POST", "/v1/messages"},
	} {
		w := serveHTTP(agent, op.method, op.path, `{}`)
		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed || strings.Contains(w.Body.String(), `"code"`) {
			t.Errorf("%s %s = %d %s", op.method, op.path, w.Code, w.Body)
		}
	}
}

func TestAgentSocketRejectsOwnerOnlyOperations(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	agent, owner := handler(s, service.Agent), handler(s, service.Owner)
	for _, op := range []struct{ method, path, body string }{
		{"PATCH", "/v1/settings", `{"revision":0,"keepAwake":"off"}`},
		{"POST", "/v1/tasks/task_x/resolve", `{"generation":0,"confirmStopped":true,"reason":"verified"}`},
		{"GET", "/v1/events", ``},
		{"GET", "/v1/status", ``},
		{"GET", "/v1/setup", ``},
		{"POST", "/v1/agents/forget", `{"agent":"codex-cli-aaaaaa","reason":"Acceptance run ended"}`},
		{"POST", "/v1/agents/hide", `{"agents":["codex-cli-aaaaaa"]}`},
		{"POST", "/v1/grants", `{"name":"probe"}`},
		{"GET", "/v1/grants", ``},
		{"POST", "/v1/grants/grant_x/revoke", `{}`},
		{"POST", "/v1/grants/grant_x/scope", `{"risky":"never"}`},
		{"GET", "/v1/connections", ``},
		{"POST", "/v1/connections/ABC-DEF/decide", `{"approve":true}`},
		{"POST", "/v1/devices", `{"name":"phone"}`},
		{"GET", "/v1/devices", ``},
		{"GET", "/v1/devices/connections", ``},
		{"GET", "/v1/feedback?since=", ``},
		{"POST", "/v1/devices/dev_x/revoke", `{}`},
		{"GET", "/v1/relay-keys", ``},
		{"POST", "/v1/relay-keys/rk_x/confirm", `{"key":"` + strings.Repeat("a", 64) + `"}`},
		{"POST", "/v1/finished", `{"workspaceIds":["wsp_x"]}`},
		{"POST", "/v1/finished/wsp_x/close", `{}`},
		{"POST", "/v1/inputs", `{"to":"claude-cli-aaaaaa","text":"hi","key":"k"}`},
		{"GET", "/v1/inputs/inp_x", ``},
		{"GET", "/v1/machines", ``},
		{"POST", "/v1/machines/invite", `{"name":"mini","projects":["/tmp"]}`},
		{"POST", "/v1/machines", `{"code":"cjm1.x"}`},
		{"POST", "/v1/machines/mini/revoke", `{}`},
		{"POST", "/v1/machines/b/remove", `{}`},
		{"POST", "/v1/machines/release", `{}`},
		{"POST", "/v1/machines/name", `{"machine":"nobody","name":"Mac"}`},
	} {
		w := serveHTTP(agent, op.method, op.path, op.body)
		var e service.Error
		if w.Code != http.StatusForbidden || json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Code != service.PermissionDenied || e.Message == "" {
			t.Fatalf("agent %s %s: %d %s", op.method, op.path, w.Code, w.Body)
		}
		if w := serveHTTP(owner, op.method, op.path, op.body); w.Code == http.StatusForbidden {
			t.Fatalf("owner %s %s: %s", op.method, op.path, w.Body)
		}
	}
	if st, _ := s.Settings(context.Background()); st.Revision != 1 {
		t.Fatal("only the owner's settings change applied", st.Revision)
	}
	// A human decision field does not exist on the wire; it cannot be smuggled in.
	w := serveHTTP(agent, "POST", "/v1/approvals/appr_x/decide", `{"originator":"o","option":"allow","reason":"r","human":true}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"invalid_argument"`) {
		t.Fatalf("human field accepted: %d %s", w.Code, w.Body)
	}
	// The agent socket needs an originator to scope reads.
	if w := serveHTTP(agent, "GET", "/v1/tasks", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("unscoped agent read: %d", w.Code)
	}
	if w := serveHTTP(agent, "GET", "/v1/health", ""); !strings.Contains(w.Body.String(), `"role":"agent"`) {
		t.Fatalf("health: %s", w.Body)
	}
}

// The setup route answers the owner with the setup view's sections.
func TestSetupRoute(t *testing.T) {
	t.Parallel()
	w := serveHTTP(handler(openStore(t), service.Owner), "GET", "/v1/setup", "")
	var st service.Setup
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil || st.Integrations == nil || st.Policy.Profiles == nil ||
		!strings.Contains(w.Body.String(), `"daemon":{`) || !strings.Contains(w.Body.String(), `"policy":{`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// The owner's folder check is the same read with check paths.
	if w := serveHTTP(handler(openStore(t), service.Owner), "GET", "/v1/setup?check=%2FUsers%2Fo%2FDocuments", ""); w.Code != http.StatusOK {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	if w := serveHTTP(handler(openStore(t), service.Agent), "GET", "/v1/setup?check=%2FUsers%2Fo%2FDocuments", ""); w.Code != http.StatusForbidden {
		t.Fatalf("agent check: %d %s", w.Code, w.Body)
	}
}

// The status route reads the owner's snapshot; with since and wait it
// waits for another revision, else returns the same one at the end.
func TestStatusRoute(t *testing.T) {
	t.Parallel()
	owner := handler(openStore(t), service.Owner)
	w := serveHTTP(owner, "GET", "/v1/status", "")
	var st service.Status
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil || st.Revision == "" || st.Repositories == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	start := time.Now()
	w = serveHTTP(owner, "GET", "/v1/status?closed=true&since="+st.Revision+"&wait=300ms", "")
	var same service.Status
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &same) != nil || same.Revision != st.Revision || time.Since(start) < 300*time.Millisecond {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// usage=true adds usage; without a usage reader each
	// provider is not supported. The agent socket never reads it.
	w = serveHTTP(owner, "GET", "/v1/status?usage=true&refresh=true", "")
	var withUsage service.Status
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &withUsage) != nil || len(withUsage.Usage) == 0 || withUsage.Usage[0].Supported || st.Usage != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := serveHTTP(handler(openStore(t), service.Agent), "GET", "/v1/status?usage=true", ""); w.Code != http.StatusForbidden {
		t.Fatalf("agent usage: %d %s", w.Code, w.Body)
	}
	for _, query := range []string{"wait=soon", "wait=31s", "closed=yes", "usage=yes", "refresh=1"} {
		if w := serveHTTP(owner, "GET", "/v1/status?"+query, ""); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body)
		}
	}
}

func TestErrorResponsesCarryCodes(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		err     error
		status  int
		code    service.Code
		message string
	}{
		{&service.Error{Code: service.InvalidArgument, Message: "m"}, 400, service.InvalidArgument, "m"},
		{&service.Error{Code: service.PermissionDenied, Message: "m"}, 403, service.PermissionDenied, "m"},
		{&service.Error{Code: service.NotFound, Message: "m"}, 404, service.NotFound, "m"},
		{&service.Error{Code: service.Conflict, Message: "m"}, 409, service.Conflict, "m"},
		{&service.Error{Code: service.Unavailable, Message: "m"}, 503, service.Unavailable, "m"},
		{&service.Error{Code: service.Internal, Message: "m"}, 500, service.Internal, "m"},
		{errors.New("private detail"), 500, service.Internal, "internal service error"},
	} {
		w := httptest.NewRecorder()
		respond(w, httptest.NewRequest("GET", "/", nil), nil, test.err)
		var e service.Error
		if w.Code != test.status || json.Unmarshal(w.Body.Bytes(), &e) != nil || e.Code != test.code || e.Message != test.message {
			t.Fatalf("%v: %d %s", test.err, w.Code, w.Body)
		}
	}
}

// A request whose context ended and that failed without a typed error
// answers the cancellation, whatever error the ledger gave:
// a statement the context's end interrupted, or a commit after
// database/sql rolled the transaction back, translate to internal.
// A typed error keeps its code. On a live request nothing changes.
func TestEndedRequestAnswersTheCancellation(t *testing.T) {
	t.Parallel()
	ended, stop := context.WithCancel(context.Background())
	stop()
	notFound := &service.Error{Code: service.NotFound, Message: "m"}
	for _, test := range []struct {
		ctx  context.Context
		err  error
		want *service.Error
	}{
		{ended, sql.ErrTxDone, service.ErrCancelled},
		{ended, &service.Error{Code: service.Internal, Message: "internal service error"}, service.ErrCancelled},
		{ended, notFound, notFound},
		{context.Background(), sql.ErrTxDone, &service.Error{Code: service.Internal, Message: "internal service error"}},
	} {
		r := httptest.NewRequestWithContext(test.ctx, "GET", "/", nil)
		for name, answer := range map[string]func(*httptest.ResponseRecorder){
			"socket":     func(w *httptest.ResponseRecorder) { respond(w, r, nil, test.err) },
			"federation": func(w *httptest.ResponseRecorder) { refuseErr(w, r, test.err) },
		} {
			w := httptest.NewRecorder()
			answer(w)
			body := w.Body.String()
			if w.Code != statusOf[test.want.Code] || !strings.Contains(body, string(test.want.Code)) || !strings.Contains(body, test.want.Message) {
				t.Fatalf("%s %v (context %v): %d %s", name, test.err, test.ctx.Err(), w.Code, body)
			}
		}
	}
}

// endsOnRow is a request context that ends once a probe query on a second
// connection to the ledger finds a row: it is live through the transaction
// that writes the row (a second connection sees no uncommitted row) and has
// ended at the next ledger call after that commit. database/sql reads
// Done before each call, so the order is forced without timing.
type endsOnRow struct {
	context.Context
	db    *sql.DB
	probe string
	mu    sync.Mutex
	done  chan struct{}
}

func (c *endsOnRow) Done() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
	default:
		var found bool
		if c.db.QueryRow(c.probe).Scan(&found) == nil && found {
			close(c.done)
		}
	}
	return c.done
}

func (c *endsOnRow) Err() error {
	select {
	case <-c.Done():
		return context.Canceled
	default:
		return nil
	}
}

// A settings change that committed and then lost its next ledger read to the
// request's end answers unavailable with an unknown outcome, never retry
// advice.
func TestCancelledAfterCommitAdvisesNoRetry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	freshLedger(t, dir)
	path := filepath.Join(dir, "tasks.db")
	store, err := task.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	probe, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { probe.Close() })
	h := newHandler(service.New(store, host.ProfilesConfig(plugins, nil), plugins), service.Owner, Environment{}, nil, nil)
	ctx := &endsOnRow{Context: context.Background(), db: probe, done: make(chan struct{}),
		probe: `SELECT EXISTS(SELECT 1 FROM settings WHERE revision=1)`}
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, "PATCH", "/v1/settings", strings.NewReader(`{"revision":0,"keepAwake":"off"}`))
	req.Header.Set(wire.Header, wire.Text)
	h.ServeHTTP(w, req)
	var e service.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || w.Code != 503 || e.Code != service.Unavailable {
		t.Fatalf("cut settings change: %d %s", w.Code, w.Body)
	}
	var n int
	if err := probe.QueryRow(`SELECT revision FROM settings`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the cut change is not committed once: revision %d %v", n, err)
	}
	lower := strings.ToLower(e.Message)
	if strings.Contains(lower, "retry") || !strings.Contains(lower, "outcome is unknown") || !strings.Contains(lower, "read the state") {
		t.Fatalf("the answer to a request cut after its commit must say the outcome is unknown, not retry: %q", e.Message)
	}
}

// Health says where the daemon's environment came from on both sockets,
// and lists the variable names, never values, and the loaded profiles'
// digest on the owner socket only.
func TestHealthShowsTheEnvironment(t *testing.T) {
	t.Parallel()
	svc := service.New(openStore(t), host.ProfilesConfig(plugins, nil), nil)
	env := Environment{Summary: "from /bin/zsh at T, 2 variables", Names: []string{"A", "B"}, Profiles: "sha256:0123456789abcdef"}
	for role, want := range map[service.Role]string{
		service.Agent: `{"api":"v1","environment":"from /bin/zsh at T, 2 variables","role":"agent","status":"ok"}`,
		service.Owner: `{"api":"v1","environment":"from /bin/zsh at T, 2 variables","environmentNames":"A B","profilesDigest":"sha256:0123456789abcdef","role":"owner","status":"ok"}`,
	} {
		if got := strings.TrimSpace(serveHTTP(newHandler(svc, role, env, nil, nil), "GET", "/v1/health", "").Body.String()); got != want {
			t.Fatalf("%v health: %s", role, got)
		}
	}
}

// slowPlugin is a push plugin whose live reads take 2.8 s, or until their
// context ends, once slow is set.
type slowPlugin struct{ slow *atomic.Bool }

func (slowPlugin) Name() string                       { return "slow" }
func (slowPlugin) Kind() harness.Kind                 { return harness.Push }
func (slowPlugin) CheckAddress(json.RawMessage) error { return nil }
func (slowPlugin) Open(context.Context, harness.Target) (harness.Session, error) {
	return nil, errors.New("not in this test")
}
func (p slowPlugin) wait(ctx context.Context) error {
	if !p.slow.Load() {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2800 * time.Millisecond):
		return nil
	}
}
func (p slowPlugin) Observe(ctx context.Context, _ *harness.Pass, targets []harness.Target, _ bool) map[string]harness.Observation {
	if p.wait(ctx) != nil {
		return nil
	}
	out := map[string]harness.Observation{}
	for _, t := range targets {
		out[t.Native] = harness.Observation{Status: task.StatusIdle}
	}
	return out
}
func (p slowPlugin) Enumerate(ctx context.Context, _ *harness.Pass, _ json.RawMessage, _ harness.Daemon) ([]string, error) {
	return nil, p.wait(ctx)
}
func (slowPlugin) Place(address json.RawMessage) string { return string(address) }

var _ harness.Enumerator = slowPlugin{}

// A status read with slow plugin reads ends within its wait and one live
// budget, inside the route's write deadline, over a real HTTP server: the
// snapshot says what it could not read instead of the connection dropping.
// Serial: it asserts an upper elapsed-time bound.
func TestStatusStaysWithinItsDeadline(t *testing.T) {
	s := openStore(t)
	slow := &atomic.Bool{}
	reg, err := harness.NewRegistry(slowPlugin{slow: slow})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(s, host.ProfilesConfig(plugins, []host.Profile{fakeProfile}), reg)
	ctx := context.Background()
	if _, err := svc.RegisterAgent(ctx, service.Agent, service.RegisterAgentRequest{Originator: "slow:t1", Address: json.RawMessage(`{"home":"h"}`)}); err != nil {
		t.Fatal(err)
	}
	slow.Store(true)
	srv := httptest.NewServer(newHandler(svc, service.Owner, Environment{}, nil, nil))
	defer srv.Close()
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	get := func(query string) (service.Status, time.Duration) {
		t.Helper()
		start := time.Now()
		req, _ := http.NewRequest("GET", srv.URL+"/v1/status"+query, nil)
		req.Header.Set(wire.Header, wire.Text)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(query, err, time.Since(start))
		}
		defer resp.Body.Close()
		var st service.Status
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&st) != nil {
			t.Fatal(query, resp.Status)
		}
		return st, time.Since(start)
	}
	first, took := get("")
	if took > service.StatusBuild+time.Second {
		t.Fatal("a snapshot outlived its budget", took)
	}
	var agent service.StatusAgent
	for _, r := range first.Repositories {
		for _, w := range r.Workspaces {
			agent = w.Agents[0]
		}
	}
	if agent.Status != task.StatusUnverifiable || !strings.Contains(agent.Why, "could not read") {
		t.Fatal("the snapshot does not say what it could not read", agent)
	}
	wait := time.Second
	same, took := get("?since=" + first.Revision + "&wait=" + wait.String())
	if same.Revision != first.Revision || took > wait+service.StatusBuild+time.Second {
		t.Fatal(same.Revision, took)
	}
}

// A delegate whose reply is lost after the daemon committed it is
// repeated with the same request and returns the recorded task, once; a
// service error is never repeated; with no daemon the call is tried three
// times and fails without a service error.
func TestClientRepeatsLostReplies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := newFedDaemon(t)
	d.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	c := NewClient(d.dir, service.Agent)
	defer c.Close()
	lossy := &lossyTransport{next: c.http.Transport}
	c.http.Transport = lossy
	in := service.DelegateRequest{Originator: "me", Profile: "fake", Cwd: t.TempDir(), Brief: "once", Worktree: &off}
	var se *service.Error
	if _, err := c.Delegate(ctx, in); err == nil || errors.As(err, &se) || lossy.calls.Load() != 3 {
		t.Fatalf("daemon down: %v after %d calls", err, lossy.calls.Load())
	}
	d.start()
	lossy.calls.Store(0)
	lossy.lose.Store(1)
	got, err := c.Delegate(ctx, in)
	if err != nil || !got.Deduplicated || lossy.calls.Load() != 2 {
		t.Fatalf("lost reply: %+v %v after %d calls", got, err, lossy.calls.Load())
	}
	if tasks := d.tasks(); len(tasks) != 1 || tasks[0].ID != got.ID {
		t.Fatalf("tasks after the repeat: %+v, want only %s", tasks, got.ID)
	}
	lossy.calls.Store(0)
	bad := in
	bad.Profile = "missing"
	if _, err := c.Delegate(ctx, bad); !errors.As(err, &se) || lossy.calls.Load() != 1 {
		t.Fatalf("service error: %v after %d calls", err, lossy.calls.Load())
	}
}

// lossyTransport counts calls and drops the next lose replies after the
// daemon answered them, as a connection lost after the commit.
type lossyTransport struct {
	next  http.RoundTripper
	calls atomic.Int32
	lose  atomic.Int32
}

func (l *lossyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	l.calls.Add(1)
	resp, err := l.next.RoundTrip(r)
	if err == nil && l.lose.Add(-1) >= 0 {
		resp.Body.Close()
		return nil, errors.New("connection lost after the answer")
	}
	return resp, err
}

// A task read over the socket gives the workspace's head now only when
// it asks (head=true): the MCP task tool does, the menu bar's and the
// owner page's polls do not, so they run no git.
func TestTaskReadAsksForTheHead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "first"}} {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	head, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	d := newFedDaemon(t)
	d.opts.Config = host.ProfilesConfig(plugins, []host.Profile{fakeProfile})
	d.start()
	c := NewClient(d.dir, service.Agent)
	defer c.Close()
	tk, err := c.Delegate(ctx, service.DelegateRequest{Originator: "me", Profile: "fake", Cwd: repo, Brief: "look", Worktree: &off})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.Task(ctx, tk.ID, service.TaskQuery{Originator: "me", Head: true}); err != nil || got.Workspace == nil ||
		got.Workspace.Head != strings.TrimSpace(string(head)) || got.Workspace.Branch != "main" {
		t.Fatalf("a read with head = %+v, %v", got.Workspace, err)
	}
	if got, err := c.Task(ctx, tk.ID, service.TaskQuery{Originator: "me"}); err != nil || got.Workspace == nil || got.Workspace.Head != "" {
		t.Fatalf("a read without head = %+v, %v", got.Workspace, err)
	}
}

// headReads puts a git on PATH that logs each run, then runs the real
// one, and returns how many of the runs so far read a directory's head
// (worktree.DirectoryHead is the only caller of --is-inside-work-tree).
func headReads(t *testing.T) func() int {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, runs := t.TempDir(), filepath.Join(t.TempDir(), "runs")
	wrapper := "#!/bin/sh\necho \"$*\" >> '" + runs + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		raw, _ := os.ReadFile(runs)
		return strings.Count(string(raw), "--is-inside-work-tree")
	}
}

// An explicit read of a task another machine runs carries the head
// request there (federation's tasks route, head=true): the directory's
// branch and head come back, and a commit at an unchanged task version
// is seen. The result notice's snapshot and a read that does not ask (a
// wait's poll) read no head. The delegate itself
// reads the directory's branch for its result.
// Serial: it sets PATH (t.Setenv).
func TestRemoteTaskReadAsksForTheHead(t *testing.T) {
	ctx := context.Background()
	r := newExecRun(t)
	gitInit(t, r.proj)
	reads := headReads(t)
	ag := r.a.agent()
	tk, err := ag.Delegate(ctx, r.request("head", "fake:report please"))
	if err != nil {
		t.Fatal(err)
	}
	created := reads()
	eventually(t, "the result notice on A", func() bool { return len(r.a.pending("o1")) > 0 })
	// The report comes before its turn ends, and the turn end moves the
	// version again: wait for it, so the two head reads below see one version.
	eventually(t, "the turn end on A", func() bool {
		d, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
		return err == nil && len(d.Attempts) == 1 && d.Attempts[0].Phase == task.PhaseEnded
	})
	if d, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"}); err != nil || d.Reachable == nil || !*d.Reachable ||
		d.Workspace == nil || d.Workspace.Head != "" || reads() != created {
		t.Fatalf("a read without head = %+v, %v; %d head reads", d.Workspace, err, reads()-created)
	}
	rev := func() string {
		out, err := exec.Command("git", "-C", r.proj, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	first, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1", Head: true})
	if err != nil || first.Workspace == nil || first.Workspace.Head != rev() || first.Workspace.Branch != "main" || reads() == created {
		t.Fatalf("a read with head = %+v, %v", first.Workspace, err)
	}
	cmd := exec.Command("git", "-C", r.proj, "-c", "user.name=f", "-c", "user.email=f@invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "next")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
	second, err := ag.Task(ctx, tk.ID, service.TaskQuery{Originator: "o1", Head: true})
	if err != nil || second.Workspace == nil || second.Workspace.Head != rev() || second.Workspace.Head == first.Workspace.Head || second.Version != first.Version {
		t.Fatalf("after a commit = %+v (version %d), first version %d, %v", second.Workspace, second.Version, first.Version, err)
	}
}

// A call that got no reply says to start the daemon only for a refused
// connection or a missing socket; a timeout, before the headers or while
// the body is read, says the daemon is slow; a malformed body stays a
// JSON error.
func TestClientSaysWhenToStartTheDaemon(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, err := os.MkdirTemp("/tmp", "cj-cl-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	c := NewClient(dir, service.Owner)
	defer c.Close()
	startIt := func(what string) {
		t.Helper()
		_, err := c.Health(ctx)
		if err == nil || errors.Is(err, ErrSlow) || !strings.Contains(err.Error(), "start it with cuejack daemon serve") {
			t.Fatalf("%s: %v", what, err)
		}
	}
	startIt("missing socket")
	if err := os.Mkdir(filepath.Join(dir, "owner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := testenv.RefusedSocket(SocketPath(dir, service.Owner)); err != nil {
		t.Fatal(err)
	}
	startIt("refused connection")
	os.Remove(SocketPath(dir, service.Owner))
	l, err := net.Listen("unix", SocketPath(dir, service.Owner))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, wire.Text)
		switch r.URL.Query().Get("case") {
		case "body":
			// The headers come, then the body stalls.
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("{"))
			w.(http.Flusher).Flush()
		case "error body":
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte("{"))
			w.(http.Flusher).Flush()
		case "bad json":
			w.Write([]byte("{]"))
			return
		}
		<-r.Context().Done()
	})}
	go server.Serve(l)
	defer server.Close()
	for _, slow := range []string{"headers", "body", "error body"} {
		short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		err := c.Call(short, "GET", "/v1/health?case="+url.QueryEscape(slow), nil, &map[string]string{})
		cancel()
		if !errors.Is(err, ErrSlow) || strings.Contains(err.Error(), "start it") {
			t.Fatalf("slow %s: %v", slow, err)
		}
	}
	var syntax *json.SyntaxError
	if err := c.Call(ctx, "GET", "/v1/health?case=bad+json", nil, &map[string]string{}); !errors.As(err, &syntax) || errors.Is(err, ErrSlow) {
		t.Fatalf("bad json: %v", err)
	}
}

// The runtime routes are owner only: the agent socket gets
// permission_denied, the owner socket the health and a profile.
func TestRuntimeRoutesAreOwnerOnly(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	agent, owner := handler(s, service.Agent), handler(s, service.Owner)
	for _, r := range []struct{ method, path, body string }{{"GET", "/v1/runtime", ""}, {"POST", "/v1/runtime/profile", `{"kind":"heap"}`}} {
		if w := serveHTTP(agent, r.method, r.path, r.body); w.Code != http.StatusForbidden {
			t.Fatalf("agent %s: %d %s", r.path, w.Code, w.Body)
		}
	}
	var rt service.RuntimeHealth
	if w := serveHTTP(owner, "GET", "/v1/runtime", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rt) != nil || rt.Goroutines < 1 {
		t.Fatalf("owner runtime: %d %s", w.Code, w.Body)
	}
	var p service.RuntimeProfile
	if w := serveHTTP(owner, "POST", "/v1/runtime/profile", `{"kind":"heap"}`); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || len(p.Data) == 0 {
		t.Fatalf("owner profile: %d %s", w.Code, w.Body)
	}
	if w := serveHTTP(owner, "POST", "/v1/runtime/profile", `{"kind":"cpu","seconds":121}`); w.Code != http.StatusBadRequest {
		t.Fatalf("owner profile of 121 s: %d %s", w.Code, w.Body)
	}
}

// The owner socket names this build's wire version in every
// answer and refuses a request of no or another version with 426 before
// it reads it, naming the older side; the agent socket checks none. The
// owner client reads no answer of another version (WireError).
func TestOwnerSocketWireVersion(t *testing.T) {
	t.Parallel()
	svc := service.New(openStore(t), host.ProfilesConfig(plugins, nil), nil)
	owner := newHandler(svc, service.Owner, Environment{}, nil, nil)
	for v, want := range map[string]string{"": "This cuejack is older than the daemon", "1": "This cuejack is older than the daemon", "999": "The daemon is older than this cuejack"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/v1/health", nil)
		if v != "" {
			r.Header.Set(wire.Header, v)
		}
		owner.ServeHTTP(w, r)
		if w.Code != http.StatusUpgradeRequired || w.Header().Get(wire.Header) != wire.Text || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("wire %q: %d %s %s", v, w.Code, w.Header(), w.Body)
		}
	}
	if w := serveHTTP(owner, "GET", "/v1/health", ""); w.Code != http.StatusOK || w.Header().Get(wire.Header) != wire.Text {
		t.Fatalf("this version: %d %s", w.Code, w.Header())
	}
	agent := httptest.NewRecorder()
	newHandler(svc, service.Agent, Environment{}, nil, nil).ServeHTTP(agent, httptest.NewRequest("GET", "/v1/health", nil))
	if agent.Code != http.StatusOK {
		t.Fatalf("the agent socket checked a version: %d", agent.Code)
	}
	// The client: an answer of another version is a WireError, never read.
	dir, err := os.MkdirTemp("/tmp", "cj-wire-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := SocketPath(dir, service.Owner)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, "1")
		w.Write([]byte(`{"status":"ok"}`))
	})}
	go srv.Serve(l)
	defer srv.Close()
	c := NewClient(dir, service.Owner)
	defer c.Close()
	var we *WireError
	if _, err := c.Health(context.Background()); !errors.As(err, &we) || !we.DaemonOlder() || !strings.Contains(err.Error(), "cuejack service restart") {
		t.Fatalf("an older daemon's answer: %v", err)
	}
}
