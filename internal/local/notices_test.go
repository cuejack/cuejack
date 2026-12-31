package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

// report writes a delegated task's result into the ledger as the executor
// driver would after importing a host journal.
func report(t *testing.T, s *task.Store, originator, key string) task.Task {
	t.Helper()
	ctx := context.Background()
	d, _, err := s.Delegate(ctx, task.Delegate{Originator: originator, Key: key, Profile: "fake", Brief: "b", Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Context(ctx, d.ContextID)
	if _, err := s.SetIncarnation(ctx, c.SessionID, "inc_test"); err != nil {
		t.Fatal(err)
	}
	a, err := s.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	err = s.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done"}}})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A waiting read returns as soon as a notice is committed, never consumes it,
// stays scoped to its originator and fails on cancellation.
func TestNoticesServerWait(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	h := handler(s, service.Agent)
	for _, query := range []string{"wait=-1s", "wait=61s", "wait=bad"} {
		if w := serveHTTP(h, "POST", "/v1/notices?"+query, `{"originator":"a"}`); w.Code != 400 {
			t.Fatalf("invalid query %s returned %d", query, w.Code)
		}
	}
	if w := serveHTTP(h, "POST", "/v1/notices", `{}`); w.Code != 400 {
		t.Fatal("notices without an originator", w.Code)
	}
	finished := make(chan struct{})
	var body []byte
	go func() {
		defer close(finished)
		body = serveHTTP(h, "POST", "/v1/notices?wait=3s", `{"originator":"a"}`).Body.Bytes()
	}()
	select {
	case <-finished:
		t.Fatal("empty wait returned before a notice")
	case <-time.After(50 * time.Millisecond):
	}
	report(t, s, "a", "k1")
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("wait missed a committed notice")
	}
	var got service.Notices
	if err := json.Unmarshal(body, &got); err != nil || len(got.Notices) != 1 || got.Notices[0].Kind != "result" || got.Notices[0].Summary != "done" {
		t.Fatalf("notices: %s %v", body, err)
	}
	if again, _ := s.Notices(context.Background(), "a", nil); len(again) != 1 {
		t.Fatal("the read acknowledged the notice")
	}
	start := time.Now()
	w := serveHTTP(h, "POST", "/v1/notices?wait=30ms", `{"originator":"b"}`)
	if w.Code != 200 || w.Body.String() != "{\"notices\":[]}\n" || time.Since(start) < 30*time.Millisecond {
		t.Fatalf("scoped timeout: %d %s", w.Code, w.Body)
	}
	// Acknowledging the previous batch in the next read.
	w = serveHTTP(h, "POST", "/v1/notices", `{"originator":"a","ack":["`+got.Notices[0].ID+`"]}`)
	if w.Body.String() != "{\"notices\":[]}\n" {
		t.Fatalf("ack with read: %s", w.Body)
	}
}

// A long wait outlives the ordinary server and client deadlines on a real
// socket, and shutdown ends it with an error rather than an empty result.
// Serial: it counts the goroutine stacks of waiting handlers.
func TestNoticesWaitSocketDeadlinesAndShutdown(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-wait-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	ready := testenv.NewReady()
	// The sockets' 10 s timeouts and the client's 15 s are 1 s and 2 s
	// here: the claim is that the wait outlives them, whatever their
	// length.
	go func() { done <- ServeWithOptions(ctx, dir, ready, Options{SocketTimeout: time.Second}) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	ready.Wait(t, done)
	c := NewClient(dir, service.Agent)
	defer c.Close()
	c.http.Timeout = 2 * time.Second
	start := time.Now()
	out, err := c.Notices(ctx, service.NoticesRequest{Originator: "origin"}, 3*time.Second)
	if err != nil || len(out.Notices) != 0 || time.Since(start) < 3*time.Second {
		t.Fatalf("long wait: %v %v", out, err)
	}
	waited := make(chan error, 1)
	waiting := stacks(noticesWait)
	go func() {
		_, err := c.Notices(context.Background(), service.NoticesRequest{Originator: "origin"}, time.Minute)
		waited <- err
	}()
	// The daemon stops while the request waits in its handler. One it has
	// not read yet (a loaded client between connect and write) is never
	// answered: the server drops it, after up to 5 s for a new connection.
	if err := inHandler(waited, waiting); err != nil {
		t.Fatal(err)
	}
	var health any
	if err := c.Call(ctx, "GET", "/v1/health", nil, &health); err != nil {
		t.Fatal(err)
	}
	stop()
	// The handler's own answer shows that shutdown ended the wait: the
	// wait's end would be an empty result, a forced close at the shutdown
	// bound a transport error (and an error from Serve).
	if err := <-waited; service.CodeOf(err) != service.Unavailable {
		t.Fatalf("shutdown ended the waiting request with %v", err)
	}
}

// inHandler waits until one more goroutine than waiting is in the
// service's notices read. A request that ends first (its transport failed,
// it was refused, the client's timeout passed) never gets there: it returns
// the request's result as an error at once.
func inHandler(waited <-chan error, waiting int) error {
	for stacks(noticesWait) == waiting {
		select {
		case err := <-waited:
			if err == nil {
				return errors.New("the notices request ended with a result before its handler waited")
			}
			return fmt.Errorf("the notices request ended before its handler waited: %w", err)
		case <-time.After(time.Millisecond):
		}
	}
	return nil
}

// A notices request that fails before the handler ends the
// wait for the handler at once, with the request's error.
// Serial: it counts the goroutine stacks of waiting handlers.
func TestNoticesWaitForTheHandlerEndsWithTheRequest(t *testing.T) {
	injected := errors.New("injected request failure")
	c := &Client{http: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, injected })}}
	waited := make(chan error, 1)
	waiting := stacks(noticesWait)
	go func() {
		_, err := c.Notices(context.Background(), service.NoticesRequest{Originator: "origin"}, time.Minute)
		waited <- err
	}()
	if err := inHandler(waited, waiting); !errors.Is(err, injected) {
		t.Fatalf("wait for the handler = %v", err)
	}
}

// noticesWait names the service's notices read in a goroutine's stack.
const noticesWait = "internal/service.(*Service).Notices("

// stacks counts the goroutines whose stack names fn.
func stacks(fn string) int {
	b := make([]byte, 4<<20)
	return strings.Count(string(b[:runtime.Stack(b, true)]), fn)
}

func TestDigestReadBySocket(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	tk := report(t, s, "o", "k")
	d, err := s.BeginDigest(context.Background(), "o", "x", task.DigestOptions{})
	if err != nil || d == nil {
		t.Fatal(d, err)
	}
	w := serveHTTP(handler(s, service.Owner), "GET", "/v1/digests/"+d.ID, "")
	var v service.DigestView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != 200 || v.DigestID != d.ID || len(v.Items) != 1 || v.Items[0].Notice.TaskID != tk.ID ||
		v.Items[0].Task == nil || !strings.HasSuffix(w.Body.String(), "}\n") || w.Body.Len() > service.DigestViewBytes {
		t.Fatalf("owner: %d %s %v", w.Code, w.Body, err)
	}
	// The agent socket reads its own originator's digest, as the owner does;
	// another originator's is not found, and no originator is refused.
	w = serveHTTP(handler(s, service.Agent), "GET", "/v1/digests/"+d.ID+"?originator=o", "")
	var a service.DigestView
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != 200 || a.DigestID != d.ID || len(a.Items) != 1 || a.Items[0].Task == nil {
		t.Fatalf("agent, own: %d %s %v", w.Code, w.Body, err)
	}
	for path, code := range map[string]string{
		"/v1/digests/" + d.ID + "?originator=other": "not_found",
		"/v1/digests/" + d.ID:                       "invalid_argument",
	} {
		if w := serveHTTP(handler(s, service.Agent), "GET", path, ""); w.Code == 200 || !strings.Contains(w.Body.String(), code) {
			t.Fatalf("agent %s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestSessionViewBySocket(t *testing.T) {
	t.Parallel()
	s := openStore(t)
	w := serveHTTP(handler(s, service.Owner), "GET", "/v1/sessions/view?session=a&session=b", "")
	var v service.SessionView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != 200 || len(v.Sessions) != 2 || !v.Sessions[0].Unknown || v.Sessions[1].SessionID != "b" ||
		!strings.HasSuffix(w.Body.String(), "}\n") || w.Body.Len() > service.SessionViewBytes {
		t.Fatalf("owner: %d %s %v", w.Code, w.Body, err)
	}
	for _, path := range []string{"/v1/sessions/view", "/v1/sessions/view?session=a&originator=o"} {
		if w := serveHTTP(handler(s, service.Agent), "GET", path, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "permission_denied") {
			t.Fatalf("agent %s: %d %s", path, w.Code, w.Body)
		}
	}
}
