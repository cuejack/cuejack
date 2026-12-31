package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

const (
	convA = "aaaaaaaa-0000-4000-8000-000000000001"
	convB = "bbbbbbbb-0000-4000-8000-000000000002"
	convC = "cccccccc-0000-4000-8000-000000000003"
)

// fakeHome is an agy home whose windows are synthetic: a sleeping process that
// holds the locks, and a server of this test.
type fakeHome struct {
	t    *testing.T
	dir  string
	addr json.RawMessage
}

func newHome(t *testing.T) *fakeHome {
	dir := t.TempDir()
	h := &fakeHome{t: t, dir: dir}
	h.addr, _ = json.Marshal(Address{GeminiDir: dir})
	for _, d := range []string{filepath.Join(h.data(), "daemon"), filepath.Join(h.data(), "presence"), pluginDir(dir)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h *fakeHome) data() string { return filepath.Join(h.dir, dataSubdir) }

func (h *fakeHome) target(id string) harness.Target {
	return harness.Target{Originator: Name + ":" + id, Native: id, Address: h.addr}
}

type fakeWindow struct {
	h     *fakeHome
	pid   int
	token string
	file  string
	cmd   *exec.Cmd
	mu    sync.Mutex
	state map[string]string // a conversation's run state
	raw   string            // the server's whole answer instead
}

func (w *fakeWindow) set(id, state string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.state[id] = state
}

// window starts a window that holds the conversations' locks.
func (h *fakeHome) window(token string, held ...string) *fakeWindow {
	h.t.Helper()
	w := &fakeWindow{h: h, token: token, state: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-antigravity-csrf-token") != token || r.URL.Path != "/product.v1.ConversationService/GetConversation" {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in struct{ ConversationID string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.raw != "" {
			fmt.Fprint(rw, w.raw)
			return
		}
		state, ok := w.state[in.ConversationID]
		if !ok {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		summary := "Words of " + in.ConversationID[:1]
		if state == "empty" {
			state, summary = "RUN_STATE_IDLE", ""
		}
		fmt.Fprintf(rw, `{"id":%q,"annotations":{},"state":{"summary":%q,"runState":%q,"updateTime":"2026-12-30T09:42:18.122543Z"}}`, in.ConversationID, summary, state)
	}))
	h.t.Cleanup(srv.Close)
	w.cmd = exec.Command("/bin/sleep", "120")
	w.cmd.Dir = h.dir
	for _, id := range held {
		f, err := os.OpenFile(filepath.Join(h.data(), "presence", id+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			h.t.Fatal(err)
		}
		defer f.Close() // the process keeps its own
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			h.t.Fatal(err)
		}
		w.cmd.ExtraFiles = append(w.cmd.ExtraFiles, f)
		w.state[id] = "RUN_STATE_IDLE"
	}
	if err := w.cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(w.close)
	w.pid = w.cmd.Process.Pid
	u, _ := url.Parse(srv.URL)
	w.file = filepath.Join(h.data(), "daemon", "cli_"+u.Port()+".json")
	doc := fmt.Sprintf(`{"pid":%d,"httpsPort":0,"httpPort":%s,"lsVersion":"1.6.4","csrfToken":%q,"subclientType":"cli"}`, w.pid, u.Port(), token)
	if err := os.WriteFile(w.file, []byte(doc), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return w
}

// close ends the window as a kill does: its daemon file stays.
func (w *fakeWindow) close() {
	if w.cmd.ProcessState == nil {
		_ = w.cmd.Process.Kill()
		_ = w.cmd.Wait()
	}
}

func (h *fakeHome) transcript(id string, lines ...string) {
	h.t.Helper()
	p := filepath.Join(h.data(), "brain", id, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		h.t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		h.t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		fmt.Fprintln(f, l)
	}
}

// Only the window that holds a conversation's lock has it: two windows, one
// that moved on (/clear), a killed one with its file left behind.
func TestTheHolderOfTheLockIsTheWindow(t *testing.T) {
	h, ctx := newHome(t), context.Background()
	a, b := h.window("tok-a", convA), h.window("tok-b", convB)
	for id, want := range map[string]*fakeWindow{convA: a, convB: b} {
		if w, err := findHolder(ctx, h.data(), id); err != nil || w.pid != want.pid || w.token != want.token {
			t.Errorf("%s: window %d, %v, want %d", id, w.pid, err, want.pid)
		}
	}
	if _, err := findHolder(ctx, h.data(), "../"+convA); err == nil {
		t.Error("an id that is no UUID was looked up")
	}
	// No lock file at all is no proof of an end.
	if _, err := findHolder(ctx, h.data(), convC); !errors.Is(err, errHolder) {
		t.Errorf("never seen: %v", err)
	}
	a.close()
	if _, err := findHolder(ctx, h.data(), convA); !errors.Is(err, errClosed) {
		t.Errorf("after the window was killed: %v", err)
	}
	// A holder that no window's record names is unknown, not closed.
	if err := os.Remove(b.file); err != nil {
		t.Fatal(err)
	}
	if _, err := findHolder(ctx, h.data(), convB); !errors.Is(err, errHolder) {
		t.Errorf("a holder without a record: %v", err)
	}
	// A record that cannot be read makes the list incomplete: a holder that was
	// found is right, a missing one proves nothing.
	c := h.window("tok-c", convC)
	if err := os.WriteFile(b.file, []byte(`{"pid":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if w, err := findHolder(ctx, h.data(), convC); err != nil || w.pid != c.pid {
		t.Errorf("a healthy window beside an unreadable record: %v", err)
	}
	if _, err := findHolder(ctx, h.data(), convA); !errors.Is(err, errHolder) {
		t.Errorf("a missing holder beside an unreadable record: %v", err)
	}
	if ids, err := (Plugin{}).Enumerate(ctx, harness.NewPass(), h.addr, harness.Daemon{}); err == nil || !slices.Equal(ids, []string{convC}) {
		t.Errorf("listed %v, %v", ids, err)
	}
}

// A home without Cuejack's plugin gives no session and takes no wake; a window
// that closed there still ends its session.
func TestAHomeWithoutThePluginIsLeftAlone(t *testing.T) {
	h, ctx, p := newHome(t), context.Background(), stubbed
	w := h.window("tok", convA)
	log := stubSend(t, "")
	s, err := p.Open(ctx, h.target(convA))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pluginDir(h.dir)); err != nil {
		t.Fatal(err)
	}
	observe := func() harness.Observation {
		return p.Observe(ctx, nil, []harness.Target{h.target(convA)}, false)[convA]
	}
	if ids, err := p.Enumerate(ctx, harness.NewPass(), h.addr, harness.Daemon{}); err != nil || len(ids) != 0 {
		t.Errorf("listed %v, %v", ids, err)
	}
	if _, err := p.Open(ctx, h.target(convA)); !errors.Is(err, errRemoved) {
		t.Errorf("open: %v", err)
	}
	if err := s.Send(ctx, harness.Delivery{Text: "x"}); !errors.Is(err, harness.ErrRejected) || !errors.Is(statErr(log), os.ErrNotExist) {
		t.Errorf("sent after the removal: %v", err)
	}
	if o := observe(); o.Status != task.StatusUnverifiable || o.Ended || o.Why != errRemoved.Error() {
		t.Errorf("the open window: %+v", o)
	}
	w.close()
	if o := observe(); !o.Ended {
		t.Errorf("the closed window: %+v", o)
	}
}

func statErr(path string) error {
	_, err := os.Stat(path)
	return err
}

// The owner starts a turn, or leaves the conversation, after Cuejack saw it
// idle: nothing is sent, and no live request is called void.
func TestSendLooksAgain(t *testing.T) {
	for name, change := range map[string]func(*fakeHome, *fakeWindow){
		"a turn started": func(h *fakeHome, w *fakeWindow) {
			w.set(convA, "RUN_STATE_RUNNING")
			h.transcript(convA, userLine(0, "work"), callLine(1, "", pingCall))
		},
		"resumed, and a turn started": func(h *fakeHome, w *fakeWindow) {
			w.close()
			h.window("next", convA).set(convA, "RUN_STATE_RUNNING")
			h.transcript(convA, userLine(0, "work"))
		},
		"another conversation": func(h *fakeHome, w *fakeWindow) {
			w.close()
			h.window("next", convB)
		},
	} {
		h := newHome(t)
		w := h.window("tok", convA)
		log := stubSend(t, "")
		p := stubbed
		p.Environ = func() []string { change(h, w); return os.Environ() }
		s, err := p.Open(t.Context(), h.target(convA))
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Ready(t.Context()); err != nil || !ok {
			t.Fatal("not idle at first", err)
		}
		if err := s.Send(t.Context(), harness.Delivery{Text: "incoming"}); !errors.Is(err, harness.ErrRejected) || !errors.Is(statErr(log), os.ErrNotExist) {
			t.Errorf("%s: sent, %v", name, err)
		}
	}
	// An idle conversation whose turn was cut gets the line.
	h := newHome(t)
	h.window("tok", convA)
	h.transcript(convA, userLine(0, "work"))
	text := filepath.Join(t.TempDir(), "text")
	stubSend(t, `printf %s "$4" > '`+text+`'`)
	s, err := stubbed.Open(t.Context(), h.target(convA))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), harness.Delivery{Text: "incoming"}); err != nil || readFile(t, text) != stopped+unseen+"incoming" {
		t.Errorf("after Esc: %v, %q", err, readFile(t, text))
	}
}

// The token goes to its window alone.
func TestTheStateReadFollowsNoRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		t.Errorf("followed, token %t", r.Header.Get("x-antigravity-csrf-token") != "")
		fmt.Fprint(rw, `{"id":"`+convA+`","state":{"runState":"RUN_STATE_IDLE"}}`)
	}))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer first.Close()
	u, _ := url.Parse(first.URL)
	port, _ := strconv.Atoi(u.Port())
	if c, err := (window{token: "tok", port: port}).read(t.Context(), convA); err == nil {
		t.Errorf("a redirect was read as %+v", c)
	}
}

func TestObserveReadsAgysOwnState(t *testing.T) {
	h, ctx, p := newHome(t), context.Background(), Plugin{}
	w := h.window("tok", convA, convB, convC)
	w.set(convB, "RUN_STATE_RUNNING")
	w.set(convC, "empty")
	h.transcript(convA, userLine(0, "Say hello"), agentLine(1, "Hello there"))
	read := func(ids ...string) map[string]harness.Observation {
		pass := harness.NewPass()
		defer pass.Close()
		var ts []harness.Target
		for _, id := range ids {
			ts = append(ts, h.target(id))
		}
		return p.Observe(ctx, pass, ts, false)
	}
	got := read(convA, convB)
	dir, _ := filepath.EvalSymlinks(h.dir)
	if o := got[convA]; o.Status != task.StatusIdle || o.Reply.Text != "Hello there" || o.Reply.ID != "r0.0" || o.Cwd != dir || o.LastActive.IsZero() {
		t.Errorf("idle: %+v", o)
	}
	if o := got[convB]; o.Status != task.StatusWorking || o.Reply.Text != "" {
		t.Errorf("running: %+v", o)
	}
	pass := harness.NewPass()
	defer pass.Close()
	if ids, err := p.Enumerate(ctx, pass, h.addr, harness.Daemon{}); err != nil || !slices.Equal(slices.Sorted(slices.Values(ids)), []string{convA, convB}) {
		t.Errorf("listed %v, %v: a conversation without a word is not listed", ids, err)
	}
	if !p.ListsLoad(pass, h.addr, harness.LoadProcess{Host: w.pid}) || p.ListsLoad(pass, h.addr, harness.LoadProcess{Host: w.pid + 1}) {
		t.Error("the load of a listed window has no row of its own, another has")
	}
	if n, err := p.SessionName(ctx, pass, h.target(convA)); err != nil || n != (harness.Name{Text: "Words of a", Source: harness.NamePreview}) {
		t.Errorf("name %+v, %v", n, err)
	}
	// What Cuejack does not know is unverifiable and names the version, never idle;
	// the conversation stays listed.
	for _, raw := range []string{`{}`, `not json`, `{"id":"` + convA + `","state":{"runState":"RUN_STATE_NEW"}}`, `{"id":"` + convB + `","state":{"runState":"RUN_STATE_IDLE"}}`} {
		w.mu.Lock()
		w.raw = raw
		w.mu.Unlock()
		if o := read(convA)[convA]; o.Status != task.StatusUnverifiable || o.Ended || !strings.Contains(o.Why, "1.6.4") {
			t.Errorf("%s: %+v", raw, o)
		}
		fresh := harness.NewPass()
		if ids, _ := p.Enumerate(ctx, fresh, h.addr, harness.Daemon{}); !slices.Contains(ids, convA) {
			t.Errorf("%s: not listed", raw)
		}
		fresh.Close()
	}
	w.close()
	if o := read(convA)[convA]; !o.Ended || o.Status != task.StatusUnverifiable {
		t.Errorf("after the window closed: %+v", o)
	}
}

// stubSend is an agy whose agentapi answers as the real one: "sent" for any
// conversation. body runs first, with $3 the conversation and $4 the text.
func stubSend(t *testing.T, body string) (log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "log")
	bin := filepath.Join(dir, "agy")
	script := "#!/bin/sh\necho \"$1 $2 $3 $ANTIGRAVITY_LS_ADDRESS $ANTIGRAVITY_CSRF_TOKEN\" >> '" + log + "'\n" + body + "\n" +
		`printf '{"response":{"sendMessage":{"recipientId":"%s"}}}\n' "$3"` + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookAgy
	lookAgy = func() (string, error) { return bin, nil }
	t.Cleanup(func() { lookAgy = old })
	return log
}

func TestSendGoesToTheHolderOnce(t *testing.T) {
	h, ctx := newHome(t), context.Background()
	h.window("tok-a", convA)
	b := h.window("tok-b", convB)
	log := stubSend(t, "")
	open := func() harness.Session {
		s, err := stubbed.Open(ctx, h.target(convB))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if idle, err := s.Ready(ctx); err != nil || !idle {
		t.Fatalf("ready: %v, %v", idle, err)
	}
	b.set(convB, "RUN_STATE_RUNNING")
	if idle, err := s.Ready(ctx); err != nil || idle {
		t.Errorf("a running turn: idle %v, %v", idle, err)
	}
	b.set(convB, "RUN_STATE_IDLE")
	d := harness.Delivery{ID: "dgt_" + strings.Repeat("a", 32), Text: "Cuejack: 1 notice(s).\n(digest dgt_" + strings.Repeat("a", 32) + ")"}
	if err := s.Send(ctx, d); err != nil {
		t.Fatal(err)
	}
	port := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(b.file), "cli_"), ".json")
	if got, want := readFile(t, log), "agentapi send-message "+convB+" 127.0.0.1:"+port+" tok-b\n"; got != want {
		t.Errorf("agy ran as %q, want %q", got, want)
	}
	// "sent" is no receipt: the transcript is.
	h.transcript(convB, userLine(0, "hi"))
	if ok, err := s.Received(ctx, d.ID); ok || err != nil {
		t.Errorf("no receipt yet: %v, %v", ok, err)
	}
	// Nor is the owner's own copy of the text.
	h.transcript(convB, userLine(1, d.Text))
	if ok, _ := s.Received(ctx, d.ID); ok {
		t.Error("the owner's words count as a receipt")
	}
	h.transcript(convB, messageLine(2, unseen+d.Text))
	if ok, err := s.Received(ctx, d.ID); !ok || err != nil {
		t.Errorf("receipt: %v, %v", ok, err)
	}
	// The window let the conversation go after Open: nothing is sent.
	b.close()
	if err := s.Send(ctx, d); !errors.Is(err, harness.ErrRejected) {
		t.Errorf("without a holder: %v", err)
	}
	if n := strings.Count(readFile(t, log), "\n"); n != 1 {
		t.Errorf("agy ran %d times", n)
	}
	if _, err := stubbed.Open(ctx, h.target(convB)); !errors.Is(err, errClosed) {
		t.Errorf("open without a holder: %v", err)
	}
}

// agy says "sent" also for a conversation that does not exist. It gets no send,
// and "sent" alone never gives a receipt.
func TestSentToNoConversationIsNoReceipt(t *testing.T) {
	h, ctx := newHome(t), context.Background()
	w := h.window("tok", convA)
	log := stubSend(t, "")
	if _, err := stubbed.Open(ctx, h.target(convC)); err == nil {
		t.Error("a conversation that does not exist was opened")
	}
	real, err := findHolder(ctx, h.data(), convA)
	if err != nil || real.pid != w.pid {
		t.Fatal(err)
	}
	if err := real.send(ctx, os.Environ(), convC, "x"); err != nil {
		t.Fatalf("agy itself says sent: %v", err)
	}
	s := &session{plugin: stubbed, data: h.data(), id: convC, w: real}
	if ok, err := s.Received(ctx, "dgt_"+strings.Repeat("b", 32)); ok || err == nil {
		t.Errorf("receipt %v, %v: a missing transcript is unknown", ok, err)
	}
	if !strings.Contains(readFile(t, log), convC) {
		t.Error("the stub did not run")
	}
}

// A send whose answer is lost is unknown, never a rejection that would send it
// again, and its error holds no token.
func TestALostSendAnswerIsUnknown(t *testing.T) {
	h, ctx := newHome(t), context.Background()
	h.window("tok-secret", convA)
	for name, body := range map[string]string{
		"exit":          `echo "$ANTIGRAVITY_CSRF_TOKEN" >&2; exit 1`,
		"other answer":  `echo '{"response":{}}'; exit 0`,
		"not an answer": `echo "$ANTIGRAVITY_CSRF_TOKEN"; exit 0`,
	} {
		stubSend(t, body)
		s, err := stubbed.Open(ctx, h.target(convA))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Send(ctx, harness.Delivery{ID: "d", Text: "x"}); err == nil || errors.Is(err, harness.ErrRejected) || strings.Contains(err.Error(), "tok-secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBindNamesTheRootConversation(t *testing.T) {
	var joined, registered []string
	fail := true
	b, err := Plugin{}.Binder(harness.BindOptions{Home: "/g", Log: &bytes.Buffer{},
		Join: func(_ context.Context, id string, a json.RawMessage) error {
			joined = append(joined, id+string(a))
			return nil
		},
		Register: func(_ context.Context, id string, a json.RawMessage) error {
			if registered = append(registered, id+string(a)); fail {
				fail = false
				return errors.New("busy")
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	meta := json.RawMessage(`{"antigravity.google/conversation_id":"` + convB + `","antigravity.google/root_conversation_id":"` + convA + `"}`)
	for range 3 {
		if id, args, err := b.Bind(context.Background(), harness.Call{Meta: meta, Arguments: json.RawMessage(`{"a":1}`)}); err != nil || id != "antigravity:"+convA || string(args) != `{"a":1}` {
			t.Fatalf("bound %q %s, %v", id, args, err)
		}
	}
	want := `antigravity:` + convA + `{"geminiDir":"/g"}`
	if !slices.Equal(joined, []string{want, want}) || !slices.Equal(registered, []string{want, want}) {
		t.Errorf("joined %v, registered %v: a failure is tried again, a success once", joined, registered)
	}
	var be *harness.BindError
	for _, m := range []string{``, `{}`, `{"antigravity.google/conversation_id":"../x"}`, `{"threadId":"` + convA + `"}`} {
		if _, _, err := b.Bind(context.Background(), harness.Call{Meta: json.RawMessage(m)}); !errors.As(err, &be) {
			t.Errorf("%s: %v", m, err)
		}
	}
	if _, err := (Plugin{}).Binder(harness.BindOptions{Home: "g"}); err == nil {
		t.Error("a relative home was taken")
	}
}

// hook runs one hook event and gives agy's answer and the sessions that took
// notices.
func hook(t *testing.T, role, event string, take func() (string, error)) (map[string]any, []string) {
	t.Helper()
	var took []string
	var out bytes.Buffer
	io := harness.HookIO{In: strings.NewReader(event), Out: &out, Getenv: func(n string) string { return map[string]string{harness.EnvRole: role}[n] }}
	_ = Plugin{}.RunTurnHook(context.Background(), io, func(_ context.Context, s string) (string, error) {
		took = append(took, s)
		return take()
	})
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%s: agy cannot read %q", event, out.String())
	}
	return got, took
}

func TestTurnHookGivesTheNoticesAtATurnsStart(t *testing.T) {
	start := `{"hookEventName":"PreInvocation","invocationNum":%d,"conversationId":"` + convA + `","rootConversationId":"%s"}`
	some := func() (string, error) { return "digest", nil }
	got, took := hook(t, "", fmt.Sprintf(start, 0, convA), some)
	want := map[string]any{"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": unseen + "digest"}}}}
	if a, b := mustJSON(got), mustJSON(want); a != b || !slices.Equal(took, []string{"antigravity:" + convA}) {
		t.Errorf("answer %s, want %s; took %v", a, b, took)
	}
	for name, c := range map[string]struct{ role, event string }{
		"a later model call": {"", fmt.Sprintf(start, 1, convA)},
		"no call number":     {"", strings.Replace(start, `"invocationNum":%d,`, "", 1)},
		"a subagent":         {"", fmt.Sprintf(start, 0, convB)},
		"an executor":        {harness.RoleExecutor, fmt.Sprintf(start, 0, convA)},
		"no JSON":            {"", "{"},
	} {
		if got, took := hook(t, c.role, c.event, some); len(got) != 0 || len(took) != 0 {
			t.Errorf("%s: %v, took %v", name, got, took)
		}
	}
	if got, _ := hook(t, "", fmt.Sprintf(start, 0, convA), func() (string, error) { return "", errors.New("no daemon") }); len(got) != 0 {
		t.Errorf("without a daemon: %v", got)
	}
}

// The consent hook approves Cuejack's own tools and nothing else. That it is
// there only with pre-approval on is TestPluginFolder's; that the owner's deny
// and ask rules win is agy's own order.
func TestConsentHookIsForCuejacksToolsOnly(t *testing.T) {
	none := func() (string, error) { return "", nil }
	call := `{"hookEventName":"PreToolUse","toolCall":{"name":"%s","args":{"ServerName":"%s","ToolName":"%s"}}}`
	if got, _ := hook(t, "", fmt.Sprintf(call, "call_mcp_tool", "cuejack_cuejack", "delegate"), none); mustJSON(got) != `{"decision":"auto_approve"}` {
		t.Errorf("a Cuejack tool: %v", got)
	}
	for _, c := range [][4]string{
		{"", "call_mcp_tool", "other_cuejack", "delegate"}, {"", "call_mcp_tool", "cuejack", "delegate"},
		{"", "run_command", "cuejack_cuejack", "delegate"}, {harness.RoleExecutor, "call_mcp_tool", "cuejack_cuejack", "delegate"},
	} {
		if got, _ := hook(t, c[0], fmt.Sprintf(call, c[1], c[2], c[3]), none); len(got) != 0 {
			t.Errorf("%v was answered %v", c, got)
		}
	}
	// A long brief does not cut the event.
	long := fmt.Sprintf(`{"hookEventName":"PreToolUse","lastUserInput":%q,"toolCall":{"name":"call_mcp_tool","args":{"ServerName":"cuejack_cuejack"}}}`, strings.Repeat("x", 200<<10))
	if got, _ := hook(t, "", long, none); got["decision"] != "auto_approve" {
		t.Errorf("a long event: %v", got)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func userLine(i int, text string) string {
	return stepLine(i, "USER_EXPLICIT", "USER_INPUT", "DONE", "<USER_REQUEST>\n"+text+"\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe time.\n</ADDITIONAL_METADATA>", "")
}
func agentLine(i int, text string) string {
	return stepLine(i, "MODEL", "PLANNER_RESPONSE", "DONE", text, "")
}
func messageLine(i int, text string) string {
	return stepLine(i, "SYSTEM", "SYSTEM_MESSAGE", "DONE", "The following is a <SYSTEM_MESSAGE> not actually sent by the user.\n\n<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-30T09:42:16Z sender=system priority=MESSAGE_PRIORITY_HIGH content="+text+"\n</SYSTEM_MESSAGE>", "")
}
func resultLine(i int, status, text string) string {
	return stepLine(i, "MODEL", "GENERIC", status, "Created At: 2026-12-30T17:43:50+08:00\nCompleted At: 2026-12-30T17:44:02+08:00\nDuration: 12s\n"+text, "")
}
func callLine(i int, text string, calls ...string) string {
	return stepLine(i, "MODEL", "PLANNER_RESPONSE", "DONE", text, ",\"tool_calls\":["+strings.Join(calls, ",")+"]")
}
func stepLine(i int, source, typ, status, content, more string) string {
	return `{"step_index":` + strconv.Itoa(i) + `,"source":"` + source + `","type":"` + typ + `","status":"` + status + `","created_at":"2026-12-30T09:42:16Z","content":` + mustJSON(content) + more + `}`
}
