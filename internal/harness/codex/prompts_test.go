package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.Prompter = Plugin{}

// requestPeer is a synthetic Codex app-server for prompt watches: it
// answers initialize and thread/read itself, hands every other frame a
// client sends to got, and writes what the test sends to the newest
// connection.
type requestPeer struct {
	home, thread string
	mu           sync.Mutex
	status       threadStatus
	inits        []map[string]any
	reads        int
	got          chan map[string]any
	out          chan any
	initialized  chan struct{}
}

func newRequestPeer(t *testing.T, thread string, flags ...string) *requestPeer {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "cj-codexp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	p := &requestPeer{home: home, thread: thread, status: threadStatus{Type: "active", ActiveFlags: flags},
		got: make(chan map[string]any, 64), out: make(chan any, 64), initialized: make(chan struct{}, 64)}
	if len(flags) == 0 {
		p.status.Type = "idle"
	}
	path := SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(p.serve)}
	go server.Serve(l)
	t.Cleanup(func() { server.Close() })
	return p
}

func (p *requestPeer) serve(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case v := <-p.out:
				if wsjson.Write(ctx, c, v) != nil {
					return
				}
			}
		}
	}()
	for {
		var m map[string]any
		if wsjson.Read(ctx, c, &m) != nil {
			return
		}
		switch m["method"] {
		case "initialize":
			p.mu.Lock()
			p.inits = append(p.inits, m["params"].(map[string]any))
			p.mu.Unlock()
			p.out <- map[string]any{"id": m["id"], "result": map[string]any{}}
		case "initialized":
			p.initialized <- struct{}{}
		case "thread/read":
			p.mu.Lock()
			p.reads++
			st := p.status
			p.mu.Unlock()
			p.out <- map[string]any{"id": m["id"], "result": map[string]any{"thread": map[string]any{"id": p.thread, "status": st}}}
		default:
			p.got <- m
		}
	}
}

func (p *requestPeer) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case m := <-p.got:
		return m
	case <-time.After(20 * time.Second):
		t.Fatal("no frame from the watch")
	}
	return nil
}

// recordSink is a PromptSink that records what a watch opened and closed.
type recordSink struct {
	mu     sync.Mutex
	open   map[string]harness.Prompt
	closed []string
	opened chan string
}

func newRecordSink() *recordSink {
	return &recordSink{open: map[string]harness.Prompt{}, opened: make(chan string, 16)}
}

func (k *recordSink) Open(p harness.Prompt) {
	k.mu.Lock()
	k.open[p.ID] = p
	k.mu.Unlock()
	k.opened <- p.ID
}

func (k *recordSink) Close(id string) {
	k.mu.Lock()
	delete(k.open, id)
	k.closed = append(k.closed, id)
	k.mu.Unlock()
}

func (k *recordSink) wait(t *testing.T) harness.Prompt {
	t.Helper()
	select {
	case id := <-k.opened:
		k.mu.Lock()
		defer k.mu.Unlock()
		return k.open[id]
	case <-time.After(20 * time.Second):
		t.Fatal("no prompt opened")
	}
	return harness.Prompt{}
}

// realExecApproval is a command approval as codex 0.164.0 sent it in the
// end-to-end probe, with the long work path shortened to /w. An exec policy
// amendment is a plain list of words (serde transparent).
const realExecApproval = `{"kind": "command", "threadId": "00000000-0000-7000-8000-000000000001", "turnId": "00000000-0000-7000-8000-000000000002",
 "itemId": "call_1", "startedAtMs": 1793184573732, "environmentId": "local", "reason": "probe needs approval",
 "command": "/bin/zsh -lc 'touch /w/c1.txt'", "cwd": "/w", "commandActions": [{"type": "unknown", "command": "touch /w/c1.txt"}],
 "proposedExecpolicyAmendment": ["touch", "/w/c1.txt"],
 "availableDecisions": ["accept", {"acceptWithExecpolicyAmendment": {"execpolicy_amendment": ["touch", "/w/c1.txt"]}}, "cancel"]}`

// execRequest is the recorded command approval as request id of thread.
func execRequest(id any, thread string) map[string]any {
	var params map[string]any
	if err := json.Unmarshal([]byte(realExecApproval), &params); err != nil {
		panic(err)
	}
	params["threadId"] = thread
	return map[string]any{"id": id, "method": methodExecApproval, "params": params}
}

func TestWatchFollowsTheWait(t *testing.T) {
	peer := newRequestPeer(t, "thr-1", "waitingOnApproval")
	p := New(os.Environ)
	tg := target(peer.home, "thr-1")
	sink := newRecordSink()
	done := make(chan error, 1)
	go func() { done <- p.WatchPrompts(context.Background(), tg, sink) }()

	resume := peer.next(t)
	if resume["method"] != "thread/resume" || !reflect.DeepEqual(resume["params"], map[string]any{"threadId": "thr-1", "excludeTurns": true}) {
		t.Fatalf("resume = %v", resume)
	}
	peer.mu.Lock()
	caps := peer.inits[0]["capabilities"].(map[string]any)
	peer.mu.Unlock()
	optOut := caps["optOutNotificationMethods"].([]any)
	for _, m := range []string{"item/agentMessage/delta", "thread/tokenUsage/updated", "item/started", "turn/completed"} {
		if !slices.Contains(optOut, any(m)) {
			t.Fatalf("not opted out of %s: %v", m, optOut)
		}
	}
	for _, m := range []string{"serverRequest/resolved", "thread/status/changed", "thread/closed"} {
		if slices.Contains(optOut, any(m)) {
			t.Fatalf("opted out of %s", m)
		}
	}
	peer.out <- map[string]any{"id": resume["id"], "result": map[string]any{"thread": map[string]any{"id": "thr-1",
		"status": map[string]any{"type": "active", "activeFlags": []string{"waitingOnApproval"}}}}}
	for range 50 {
		peer.out <- map[string]any{"method": "item/agentMessage/delta", "params": map[string]any{"threadId": "thr-1", "delta": "x"}}
	}
	peer.out <- execRequest(9, "thr-other")
	peer.out <- map[string]any{"id": 8, "method": "item/tool/call", "params": map[string]any{"threadId": "thr-1"}}
	peer.out <- execRequest(0, "thr-1")

	pr := sink.wait(t)
	inc, err := incarnation(SocketPath(peer.home))
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.PromptOption{
		{ID: "accept", Label: "Yes, proceed", Kind: harness.OptionAllowOnce},
		{ID: "acceptWithExecpolicyAmendment", Label: "Yes, and don't ask again for commands that start with `touch /w/c1.txt`", Kind: harness.OptionAllowAlways},
		{ID: "cancel", Label: "No, and tell Codex what to do differently", Kind: harness.OptionRejectOnce},
	}
	if pr.ID != inc+"-0" || pr.Kind != harness.PermissionPrompt || pr.Title != "Run /bin/zsh -lc 'touch /w/c1.txt'" || pr.Detail != "probe needs approval" ||
		!reflect.DeepEqual(pr.Options, want) || !pr.Created.Equal(time.UnixMilli(1793184573732)) {
		t.Fatalf("prompt = %+v", pr)
	}
	if err := harness.CheckChoice(pr, harness.PromptChoice{Option: "acceptWithExecpolicyAmendment"}); err != nil {
		t.Fatal(err)
	}
	if err := p.Answer(context.Background(), tg, pr, harness.PromptChoice{Option: "acceptWithExecpolicyAmendment"}); err != nil {
		t.Fatal(err)
	}
	reply := peer.next(t)
	wantReply := map[string]any{"id": float64(0), "result": map[string]any{"decision": map[string]any{"acceptWithExecpolicyAmendment": map[string]any{
		"execpolicy_amendment": []any{"touch", "/w/c1.txt"}}}}}
	if !reflect.DeepEqual(reply, wantReply) {
		t.Fatalf("reply = %v", reply)
	}
	peer.out <- map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": "thr-1", "requestId": 0}}
	peer.out <- map[string]any{"method": "thread/status/changed", "params": map[string]any{"threadId": "thr-other",
		"status": map[string]any{"type": "idle", "activeFlags": []string{}}}}
	peer.out <- map[string]any{"method": "thread/status/changed", "params": map[string]any{"threadId": "thr-1",
		"status": map[string]any{"type": "active", "activeFlags": []string{}}}}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the watch did not end when the thread stopped waiting")
	}
	sink.mu.Lock()
	closed, open := sink.closed, len(sink.open)
	sink.mu.Unlock()
	if !reflect.DeepEqual(closed, []string{inc + "-0"}) || open != 0 {
		t.Fatalf("closed %v, open %d", closed, open)
	}
	select {
	case m := <-peer.got:
		t.Fatalf("the watch sent %v", m)
	default:
	}
	if p.prompts.get(tg.Originator) != nil {
		t.Fatal("the watch is still registered")
	}
	// After the watch: nothing is sent, and the outcome is not settled.
	if err := p.Answer(context.Background(), tg, pr, harness.PromptChoice{Option: "accept"}); err == nil || errors.Is(err, harness.ErrSettled) {
		t.Fatalf("answer without a watch = %v", err)
	}
}

func TestWatchLeavesAThreadItDoesNotWaitOn(t *testing.T) {
	for _, st := range []threadStatus{{Type: "notLoaded"}, {Type: "idle"}, {Type: "active", ActiveFlags: []string{}}} {
		peer := newRequestPeer(t, "thr-1")
		peer.mu.Lock()
		peer.status = st
		peer.mu.Unlock()
		if err := New(os.Environ).WatchPrompts(context.Background(), target(peer.home, "thr-1"), newRecordSink()); err != nil {
			t.Fatal(err)
		}
		select {
		case m := <-peer.got:
			t.Fatalf("%v: the watch sent %v", st, m)
		default:
		}
		peer.mu.Lock()
		reads := peer.reads
		peer.mu.Unlock()
		if reads != 1 {
			t.Fatalf("%v: reads = %d", st, reads)
		}
	}
	// No shared app-server: an error, nothing opened.
	home := t.TempDir()
	if err := New(os.Environ).WatchPrompts(context.Background(), target(home, "thr-1"), newRecordSink()); err == nil {
		t.Fatal("watch without a socket")
	}
}

func TestAnswerAfterResolveIsSettled(t *testing.T) {
	peer := newRequestPeer(t, "thr-1", "waitingOnApproval")
	p := New(os.Environ)
	tg := target(peer.home, "thr-1")
	sink := newRecordSink()
	done := make(chan error, 1)
	go func() { done <- p.WatchPrompts(context.Background(), tg, sink) }()
	resume := peer.next(t)
	peer.out <- map[string]any{"id": resume["id"], "result": map[string]any{"thread": map[string]any{"id": "thr-1",
		"status": map[string]any{"type": "active", "activeFlags": []string{"waitingOnApproval"}}}}}
	peer.out <- execRequest(3, "thr-1")
	peer.out <- execRequest(4, "thr-1")
	pr := sink.wait(t)
	other := sink.wait(t)
	peer.out <- map[string]any{"method": "serverRequest/resolved", "params": map[string]any{"threadId": "thr-1", "requestId": 3}}
	deadline := time.Now().Add(20 * time.Second)
	for {
		sink.mu.Lock()
		n := len(sink.closed)
		sink.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("resolved did not close the prompt")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := p.Answer(context.Background(), tg, pr, harness.PromptChoice{Option: "accept"}); !errors.Is(err, harness.ErrSettled) {
		t.Fatalf("answer after resolved = %v", err)
	}
	stale := other
	stale.ID = "0000000000000000-4"
	if err := p.Answer(context.Background(), tg, stale, harness.PromptChoice{Option: "accept"}); !errors.Is(err, harness.ErrSettled) {
		t.Fatalf("answer of another process = %v", err)
	}
	peer.out <- map[string]any{"method": "thread/closed", "params": map[string]any{"threadId": "thr-1"}}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the watch did not end when the thread closed")
	}
	select {
	case m := <-peer.got:
		t.Fatalf("the watch sent %v", m)
	default:
	}
}

func TestIncarnationNamesTheProcess(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-inc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s.sock")
	bind := func() string {
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		inc, err := incarnation(path)
		if err != nil {
			t.Fatal(err)
		}
		if again, _ := incarnation(path); again != inc {
			t.Fatalf("incarnation moved: %s, %s", inc, again)
		}
		l.Close()
		os.Remove(path)
		return inc
	}
	first := bind()
	time.Sleep(2 * time.Millisecond)
	if second := bind(); second == first {
		t.Fatalf("a new bind kept incarnation %s", first)
	}
}

func mapped(t *testing.T, method string, params map[string]any) (harness.Prompt, reply) {
	t.Helper()
	params["threadId"] = "thr-1"
	raw, _ := json.Marshal(params)
	p, answer, ok := mapRequest("thr-1", method, raw)
	if !ok {
		t.Fatalf("%s not mapped", method)
	}
	return p, answer
}

func answerOf(t *testing.T, p harness.Prompt, answer reply, c harness.PromptChoice) any {
	t.Helper()
	if err := harness.CheckChoice(p, c); err != nil {
		t.Fatalf("choice %+v: %v", c, err)
	}
	r, err := answer(c)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func labels(opts []harness.PromptOption) []string {
	var out []string
	for _, o := range opts {
		out = append(out, o.Kind+" "+o.Label)
	}
	return out
}

func notAnswerable(t *testing.T, method string, params map[string]any) {
	t.Helper()
	p, answer := mapped(t, method, params)
	if answer != nil || p.Answerable() || p.Note != harness.WhereItRuns || p.Title == "" {
		t.Fatalf("answerable: %+v", p)
	}
}

func TestApprovalPrompts(t *testing.T) {
	p, answer := mapped(t, methodExecApproval, map[string]any{"command": "curl x", "networkApprovalContext": map[string]any{"host": "x.dev", "protocol": "https"},
		"availableDecisions": []any{"accept", "acceptForSession", map[string]any{"applyNetworkPolicyAmendment": map[string]any{
			"network_policy_amendment": map[string]any{"host": "x.dev", "action": "allow"}}}, "decline"}})
	if got := labels(p.Options); !reflect.DeepEqual(got, []string{"allow_once Yes, just this once", "allow_always Yes, and allow this host for this conversation",
		"allow_always Yes, and allow this host in the future", "reject_once No, continue without running it"}) || p.Title != "Network access to x.dev" {
		t.Fatalf("network prompt %q: %v", p.Title, got)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "decline"}); !reflect.DeepEqual(got, map[string]any{"decision": "decline"}) {
		t.Fatalf("decline = %v", got)
	}
	notAnswerable(t, methodExecApproval, map[string]any{"command": "curl x", "availableDecisions": []any{"accept",
		map[string]any{"applyNetworkPolicyAmendment": map[string]any{"network_policy_amendment": map[string]any{"host": "x.dev", "action": "deny"}}}}})
	notAnswerable(t, methodExecApproval, map[string]any{"command": "ls"})
	// Option ids are the decision names; a repeated one gets its index.
	p, _ = mapped(t, methodExecApproval, map[string]any{"command": "curl x", "availableDecisions": []any{"accept",
		map[string]any{"applyNetworkPolicyAmendment": map[string]any{"network_policy_amendment": map[string]any{"host": "a.dev", "action": "allow"}}},
		map[string]any{"applyNetworkPolicyAmendment": map[string]any{"network_policy_amendment": map[string]any{"host": "b.dev", "action": "allow"}}}}})
	if ids := []string{p.Options[0].ID, p.Options[1].ID, p.Options[2].ID}; !reflect.DeepEqual(ids, []string{"accept", "applyNetworkPolicyAmendment", "applyNetworkPolicyAmendment-2"}) {
		t.Fatalf("ids %v", ids)
	}
	notAnswerable(t, methodExecApproval, map[string]any{"command": "ls", "availableDecisions": []any{"accept", "approveAll"}})
	// The TUI leaves out a prefix rule that spans lines.
	p, _ = mapped(t, methodExecApproval, map[string]any{"command": "ls", "availableDecisions": []any{"accept", map[string]any{"acceptWithExecpolicyAmendment": map[string]any{
		"execpolicy_amendment": []string{"bash", "-lc", "a\nb"}}}, "cancel"}})
	if got := labels(p.Options); len(got) != 2 || p.Options[1].ID != "cancel" {
		t.Fatalf("multi-line prefix: %v", p.Options)
	}

	p, answer = mapped(t, methodFileApproval, map[string]any{"reason": "edit main.go"})
	if got := labels(p.Options); !reflect.DeepEqual(got, []string{"allow_once Yes, proceed", "allow_always Yes, and don't ask again for these files",
		"reject_once No, and tell Codex what to do differently"}) || p.Title != "Edit files" || p.Detail != "edit main.go" {
		t.Fatalf("file prompt %+v", p)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "acceptForSession"}); !reflect.DeepEqual(got, map[string]any{"decision": "acceptForSession"}) {
		t.Fatalf("file answer = %v", got)
	}

	perms := map[string]any{"network": map[string]any{"enabled": true}, "fileSystem": map[string]any{"read": nil, "write": []any{"/w/out"}}}
	p, answer = mapped(t, methodPermissions, map[string]any{"cwd": "/w", "reason": "upload", "permissions": perms})
	if p.Title != "Grant permissions: network; write `/w/out`" || len(p.Options) != 4 {
		t.Fatalf("permissions prompt %+v", p)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "session"}); !reflect.DeepEqual(got, map[string]any{"permissions": perms, "scope": "session"}) {
		t.Fatalf("grant = %v", got)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "strict"}); !reflect.DeepEqual(got, map[string]any{"permissions": perms, "scope": "turn", "strictAutoReview": true}) {
		t.Fatalf("strict = %v", got)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "deny"}); !reflect.DeepEqual(got, map[string]any{"permissions": map[string]any{}, "scope": "turn"}) {
		t.Fatalf("deny = %v", got)
	}
	// Every granted scope is named as the TUI names it; entries replace
	// the legacy lists; a form it cannot name leaves the prompt to the
	// terminal (review: a root write showed as "write ").
	special := func(access string, value map[string]any) map[string]any {
		return map[string]any{"access": access, "path": map[string]any{"type": "special", "value": value}}
	}
	root := map[string]any{"fileSystem": map[string]any{"read": nil, "write": []any{"/legacy"}, "entries": []any{
		special("write", map[string]any{"kind": "root"}),
		map[string]any{"access": "read", "path": map[string]any{"type": "path", "path": "/w/in"}},
		map[string]any{"access": "read", "path": map[string]any{"type": "glob_pattern", "pattern": "/w/**/*.go"}},
		special("write", map[string]any{"kind": "project_roots", "subpath": "out"}),
		special("deny", map[string]any{"kind": "slash_tmp"}),
		special("write", map[string]any{"kind": "tmpdir"}),
	}}}
	p, answer = mapped(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": root})
	if want := "Grant permissions: read `/w/in`, glob `/w/**/*.go`; write `:root`, `:workspace_roots/out`, `:tmpdir`; deny read `/tmp`"; p.Title != want {
		t.Fatalf("title %q, want %q", p.Title, want)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "turn"}); !reflect.DeepEqual(got, map[string]any{"permissions": root, "scope": "turn"}) {
		t.Fatalf("root grant = %v", got)
	}
	notAnswerable(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": map[string]any{"fileSystem": map[string]any{"entries": []any{
		special("write", map[string]any{"kind": "home"})}}}})
	notAnswerable(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": map[string]any{"fileSystem": map[string]any{"entries": []any{
		map[string]any{"access": "write", "path": map[string]any{"type": "uri", "uri": "file:///"}}}}}})
	notAnswerable(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": map[string]any{"fileSystem": map[string]any{"entries": []any{
		map[string]any{"access": "execute", "path": map[string]any{"type": "path", "path": "/w"}}}}}})
	notAnswerable(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": map[string]any{"network": map[string]any{"enabled": true}, "macos": map[string]any{}}})
	notAnswerable(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": map[string]any{"fileSystem": map[string]any{"write": []any{"/a\nb"}}}})
	long := []any{}
	for range 40 {
		long = append(long, "/a/very/long/path/name/x")
	}
	notAnswerable(t, methodPermissions, map[string]any{"cwd": "/w", "permissions": map[string]any{"fileSystem": map[string]any{"write": long}}})
	if _, _, ok := mapRequest("thr-1", "item/tool/call", json.RawMessage(`{"threadId":"thr-1"}`)); ok {
		t.Fatal("a dynamic tool call was mapped")
	}
}

func TestQuestionPrompts(t *testing.T) {
	p, answer := mapped(t, methodUserInput, map[string]any{"questions": []any{
		map[string]any{"id": "pick", "header": "Pick", "question": "Which option?", "isOther": true,
			"options": []any{map[string]any{"label": "Alpha", "description": "a"}, map[string]any{"label": "Beta", "description": "b"}}},
		map[string]any{"id": "why", "header": "Why", "question": "Why?", "isOther": false, "isSecret": true, "options": nil},
	}})
	q := p.Questions
	if p.Title != "Which option?" || len(q) != 2 || len(q[0].Options) != 3 || q[0].Options[2].Label != "None of the above" || !q[1].Other || !q[1].Optional ||
		q[0].Secret || !q[1].Secret {
		t.Fatalf("user input prompt %+v", p)
	}
	got := answerOf(t, p, answer, harness.PromptChoice{Answers: []harness.PromptAnswer{{Labels: []string{"Beta"}}, {Text: "because"}}})
	if !reflect.DeepEqual(got, map[string]any{"answers": map[string]any{"pick": map[string]any{"answers": []any{"Beta"}}, "why": map[string]any{"answers": []any{"user_note: because"}}}}) {
		t.Fatalf("user input answer = %v", got)
	}
	got = answerOf(t, p, answer, harness.PromptChoice{Answers: []harness.PromptAnswer{{}, {}}})
	if !reflect.DeepEqual(got, map[string]any{"answers": map[string]any{"pick": map[string]any{"answers": []any{}}, "why": map[string]any{"answers": []any{}}}}) {
		t.Fatalf("unanswered = %v", got)
	}

	form := map[string]any{"serverName": "stub", "mode": "form", "message": "Pick a color", "_meta": nil, "requestedSchema": map[string]any{
		"type": "object", "required": []string{"color"}, "properties": map[string]any{
			"color":  map[string]any{"type": "string", "title": "Color", "oneOf": []any{map[string]any{"const": "g", "title": "Green"}, map[string]any{"const": "r", "title": "Red"}}},
			"note":   map[string]any{"type": "string", "description": "Anything else"},
			"urgent": map[string]any{"type": "boolean"},
		}}}
	p, answer = mapped(t, methodElicitation, form)
	if p.Kind != harness.QuestionPrompt || p.Title != "Pick a color" || p.Detail != "MCP server stub" || len(p.Questions) != 3 ||
		p.Questions[0].Optional || !p.Questions[1].Other || !p.Questions[2].Optional || len(p.Actions) != 2 {
		t.Fatalf("form prompt %+v", p)
	}
	got = answerOf(t, p, answer, harness.PromptChoice{Action: harness.ActionSubmit, Answers: []harness.PromptAnswer{{Labels: []string{"Green"}}, {}, {Labels: []string{"False"}}}})
	if !reflect.DeepEqual(got, map[string]any{"action": "accept", "content": map[string]any{"color": "g", "urgent": false}, "_meta": nil}) {
		t.Fatalf("form answer = %v", got)
	}
	got = answerOf(t, p, answer, harness.PromptChoice{Action: harness.ActionCancel})
	if !reflect.DeepEqual(got, map[string]any{"action": "cancel", "content": nil, "_meta": nil}) {
		t.Fatalf("form cancel = %v", got)
	}

	p, answer = mapped(t, methodElicitation, map[string]any{"serverName": "fs", "mode": "form", "message": "Run tool write?",
		"_meta":           map[string]any{"codex_approval_kind": "mcp_tool_call", "persist": []any{"session", "always"}},
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}}})
	if got := labels(p.Options); p.Kind != harness.PermissionPrompt || !reflect.DeepEqual(got, []string{"allow_once Allow",
		"allow_always Allow for this session", "allow_always Always allow", "reject_once Cancel"}) {
		t.Fatalf("tool approval %+v", p)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "accept_session"}); !reflect.DeepEqual(got, map[string]any{"action": "accept", "content": nil, "_meta": map[string]any{"persist": "session"}}) {
		t.Fatalf("persist = %v", got)
	}
	if got := answerOf(t, p, answer, harness.PromptChoice{Option: "cancel"}); !reflect.DeepEqual(got, map[string]any{"action": "cancel", "content": nil,
		"_meta": map[string]any{"codex_approval_cancellation_reason": "user"}}) {
		t.Fatalf("tool cancel = %v", got)
	}
	p, _ = mapped(t, methodElicitation, map[string]any{"serverName": "x", "mode": "form", "message": "Allow?", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}}})
	if got := labels(p.Options); !reflect.DeepEqual(got, []string{"allow_once Allow", "reject_once Deny", "reject_once Cancel"}) {
		t.Fatalf("approval %v", got)
	}

	notAnswerable(t, methodElicitation, map[string]any{"serverName": "x", "mode": "openai/userVerification", "title": "Verify", "description": "d", "challenge": "c"})
	notAnswerable(t, methodElicitation, map[string]any{"serverName": "x", "mode": "url", "message": "Open", "url": "https://x", "elicitationId": "e"})
	notAnswerable(t, methodElicitation, map[string]any{"serverName": "x", "mode": "form", "message": "Install?",
		"_meta": map[string]any{"codex_approval_kind": "tool_suggestion"}, "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}}})
	notAnswerable(t, methodElicitation, map[string]any{"serverName": "x", "mode": "form", "message": "How many?",
		"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "number"}}}})
}
