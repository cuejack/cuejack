package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// streamEnv is a ledger with two joined handles of one grant, a and b,
// and a stream request of a.
type streamEnv struct {
	s    *task.Store
	v    *service.Service
	a, b task.Agent
	bind service.BindRequest
	ctx  context.Context
	req  service.EventsStreamRequest
}

func newStreamEnv(t *testing.T) *streamEnv {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(stop)
	s, err := task.Open(freshPath(t, filepath.Join(t.TempDir(), "tasks.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	g, err := s.CreateGrant(ctx, "app", strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	join := func(k string) task.Agent {
		a, _, err := s.JoinAgent(ctx, task.JoinIn{Client: "app", Surface: "generic", Connection: connection(g.ID), Key: k, Grant: g.ID})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := join("a"), join("b")
	bind := service.BindRequest{Grant: g.ID, Handle: a.Handle, Connection: connection(g.ID)}
	v := service.New(s, host.Config{}, relayPlugins())
	return &streamEnv{s: s, v: v, a: a, b: b, bind: bind, ctx: service.WithJoined(ctx, bind),
		req: service.EventsStreamRequest{Originator: a.Originator, Group: g.ID, Heartbeat: time.Hour, FromNow: true,
			Check: func(ctx context.Context) error { _, err := v.BindJoined(ctx, service.Agent, bind); return err }}}
}

// seed makes n open digests of a, one notice each, and points the
// stream request at the position before them.
func (e *streamEnv) seed(t *testing.T, n int) []task.Digest {
	t.Helper()
	p, err := e.s.PollEvents(e.ctx, e.a.Originator, task.PollOptions{Max: 4, FromNow: true})
	if err != nil {
		t.Fatal(err)
	}
	e.req.FromNow, e.req.After, e.req.Epoch = false, p.Cursor, p.Epoch
	for i := 0; i < n; i++ {
		if _, _, err := e.s.Send(context.Background(), task.SendIn{Sender: e.b.Handle, Recipient: e.a.Handle, To: e.a.Handle, Body: "test", Key: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.s.PollEvents(e.ctx, e.a.Originator, task.PollOptions{Max: n, After: p.Cursor, Epoch: p.Epoch, Fit: func([]task.Notice) int { return 1 }})
	if err != nil || len(got.Digests) != n {
		t.Fatal(err, len(got.Digests))
	}
	return got.Digests
}

// Every send is fenced by the stream's life and binding: a cancel, a
// newer stream or the handle's leave during the first event of a batch
// sends no other (the replacement still ends as replaced), and the
// unsent digests stay open, sent again from the last cursor written; a
// failed or timed-out send ends the stream at once too.
func TestStreamFencesEverySend(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"cancel", "replace", "leave", "failed", "timeout"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			e := newStreamEnv(t)
			ds := e.seed(t, 3)
			ctx, cancel := context.WithCancel(e.ctx)
			defer cancel()
			var events []string
			err := e.v.StreamEvents(ctx, service.Agent, e.req, func(sctx context.Context, i service.StreamItem) error {
				if sctx.Err() != nil {
					t.Errorf("a send after the stream ended: %+v", i)
				}
				if i.Kind != service.StreamEvent {
					return nil
				}
				events = append(events, i.Event.ID)
				if len(events) > 1 {
					return nil
				}
				switch op {
				case "cancel":
					cancel()
				case "replace":
					req := e.req
					req.FromNow = true
					next, stop := context.WithCancel(e.ctx)
					defer stop()
					if err := e.v.StreamEvents(next, service.Agent, req, func(context.Context, service.StreamItem) error { stop(); return nil }); !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				case "leave":
					if _, err := e.v.Leave(context.Background(), service.Agent, e.bind); err != nil {
						t.Fatal(err)
					}
				case "failed":
					return errors.New("failed")
				case "timeout":
					return acp.ErrNotWritten
				}
				return nil
			})
			if len(events) != 1 || events[0] != ds[0].ID {
				t.Fatalf("after %s during the first event: sent %v, end %v", op, events, err)
			}
			if op == "replace" && (service.CodeOf(err) != service.PermissionDenied || !strings.Contains(err.Error(), "replaced")) {
				t.Fatalf("the replaced stream ends as replaced: %v", err)
			}
			for _, d := range ds {
				got, err := e.s.DigestByID(context.Background(), d.ID)
				if err != nil || got.Phase != task.DigestSending {
					t.Fatalf("a digest of the batch: %s %v", got.Phase, err)
				}
			}
			if op == "leave" {
				return
			}
			p, err := e.v.PollEvents(e.ctx, service.Agent, service.EventsPollRequest{Originator: e.a.Originator, Epoch: e.req.Epoch, After: ds[0].Sequence, Max: 4})
			if err != nil || len(p.Events) != 2 || p.Events[0].ID != ds[1].ID {
				t.Fatalf("the unsent events from the last cursor written: %+v %v", p, err)
			}
		})
	}
}

// A transient failure of the binding read is an error notification and
// the stream goes on from the same position; it is not terminated.
func TestStreamTransientBindingRead(t *testing.T) {
	t.Parallel()
	e := newStreamEnv(t)
	var n atomic.Int32
	j := &Joined{Connection: e.bind.Connection, Grant: e.bind.Grant, Check: func(c context.Context, in service.BindRequest) (service.Joined, error) {
		if n.Add(1) == 2 {
			return service.Joined{}, &service.Error{Code: service.Internal, Message: "temporary read error"}
		}
		return e.v.BindJoined(c, service.Agent, in)
	}}
	p, _ := json.Marshal(pollArgs(e.a.Handle, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var methods []string
	_, rpcErr := stream(ctx, AgentService(e.v), j, events.Shape{Handle: true}, ExtensionRequest{ID: json.RawMessage("7"), Params: p,
		Push: Push{Notify: func(_ context.Context, m string, _ any) error {
			methods = append(methods, m)
			switch m {
			case events.NotifyActive, events.NotifyError:
				// The next pass: after the error, it binds again and goes on.
				e.s.Signal(task.OriginatorWake(e.a.Originator))
				if m == events.NotifyError {
					if _, _, err := e.s.Send(context.Background(), task.SendIn{Sender: e.b.Handle, Recipient: e.a.Handle, To: e.a.Handle, Body: "after", Key: "k"}); err != nil {
						t.Error(err)
					}
				}
			default:
				cancel()
			}
			return nil
		}}}, false, e.bind.Grant)
	if rpcErr != nil || strings.Join(methods, ",") != events.NotifyActive+","+events.NotifyError+","+events.NotifyEvent {
		t.Fatalf("methods %v, err %v", methods, rpcErr)
	}
}

// Stream opens have their own admission: while answers cannot be written,
// at most maxRelayedInflight events/stream requests (and the one whose
// answer is being written) are taken in, and a
// stream that took over frees its admission, so many streams stay open.
func TestStreamOpenAdmission(t *testing.T) {
	t.Parallel()
	t.Run("blocked", func(t *testing.T) {
		r, w := io.Pipe()
		entered := make(chan struct{}, 1)
		release := make(chan struct{})
		done := make(chan error, 1)
		var checked atomic.Int32
		ext := map[string]Extension{"events/stream": func(context.Context, ExtensionRequest) (map[string]any, *acp.RPCError) {
			checked.Add(1)
			return nil, &acp.RPCError{Code: -32602, Message: "invalid params"}
		}}
		go func() {
			done <- Serve(context.Background(), r, blockedWriter{entered, release}, Server{Relayed: true, Extensions: ext})
		}()
		p, _ := json.Marshal(pollArgs("", nil))
		go func() {
			for i := range 2*maxRelayedInflight + 8 {
				if _, err := fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"method":"events/stream","params":%s}`+"\n", i, p); err != nil {
					return
				}
			}
		}()
		<-entered
		time.Sleep(500 * time.Millisecond)
		// 64 admitted, plus the one whose answer is being written.
		if n := checked.Load(); n > maxRelayedInflight+1 {
			t.Errorf("%d stream requests taken in while answers could not be written", n)
		}
		close(release)
		w.Close()
		<-done
	})
	t.Run("opened", func(t *testing.T) {
		r, w := io.Pipe()
		out, outW := io.Pipe()
		go io.Copy(io.Discard, out)
		ctx, cancel := context.WithCancel(context.Background())
		var open atomic.Int32
		ext := map[string]Extension{"events/stream": func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			r.opened()
			open.Add(1)
			<-ctx.Done()
			return nil, nil
		}}
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, r, outW, Server{Relayed: true, Extensions: ext}) }()
		p, _ := json.Marshal(pollArgs("", nil))
		// Three batches of a full cap each: every stream of a batch took
		// over before the next batch, so none of it is refused.
		n := 0
		for range 3 {
			for range maxRelayedInflight {
				fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"method":"events/stream","params":%s}`+"\n", n, p)
				n++
			}
			for deadline := time.Now().Add(10 * time.Second); open.Load() < int32(n) && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			}
			if got := open.Load(); got != int32(n) {
				t.Fatalf("%d of %d streams open: a stream kept its admission", got, n)
			}
		}
		cancel()
		w.Close()
		outW.Close()
		<-done
	})
}

// A notification that cannot start in events.StreamWrite is not written.
// On a polled output (a pipe) nothing of it is written and the session
// goes on; on another output the write is bounded the same and breaks
// the stream (no partial frame follows).
func TestStreamNotifyFirstByteBound(t *testing.T) {
	t.Parallel()
	open := func(out io.Writer) (chan error, func(), context.CancelFunc) {
		input, in := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		fin := make(chan error, 1)
		s := Server{Relayed: true, Extensions: map[string]Extension{"events/stream": func(ctx context.Context, r ExtensionRequest) (map[string]any, *acp.RPCError) {
			fin <- r.Notify(ctx, events.NotifyActive, events.Notification(r.ID, nil))
			<-ctx.Done()
			return nil, nil
		}, "events/list": func(context.Context, ExtensionRequest) (map[string]any, *acp.RPCError) { return map[string]any{}, nil }}}
		done := make(chan error, 1)
		go func() { done <- Serve(ctx, input, out, s) }()
		send := func() {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "events/stream", "id": 1, "params": pollArgs("", nil)})
			in.Write(append(b, '\n'))
		}
		return fin, send, func() { cancel(); in.Close(); <-done }
	}
	t.Run("polled", func(t *testing.T) {
		t.Parallel()
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pr.Close()
		// Fill the pipe so that no byte goes.
		if err := pw.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		filled, _ := pw.Write(make([]byte, 1<<20))
		_ = pw.SetWriteDeadline(time.Time{})
		out := local.BoundedWriter(pw, local.WriteWait, nil, func(error) { pw.Close() })
		fin, send, stop := open(out)
		defer stop()
		send()
		start := time.Now()
		if err := <-fin; !errors.Is(err, acp.ErrNotWritten) || time.Since(start) < events.StreamWrite-time.Second {
			t.Fatalf("an expired notification: %v after %s", err, time.Since(start))
		}
		// Nothing of it went: the pipe holds the filler only, and the
		// output still writes whole frames.
		go func() { _, _ = out.Write([]byte("{}\n")) }()
		rest := make([]byte, filled+3)
		if _, err := io.ReadFull(pr, rest); err != nil || !bytes.Equal(rest[filled:], []byte("{}\n")) {
			t.Fatalf("after the refused notification: %q %v", rest[filled:], err)
		}
	})
	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		rd, wr := io.Pipe()
		defer rd.Close()
		out := local.BoundedWriter(wr, local.WriteWait, nil, func(error) { wr.Close() })
		fin, send, stop := open(out)
		defer stop()
		send()
		select {
		case err := <-fin:
			if err == nil {
				t.Fatal("a notification nobody read was written")
			}
		case <-time.After(events.StreamWrite + 2*time.Second):
			t.Fatal("the notification's bound did not hold")
		}
	})
}

// heartbeatMs: absent or null is the default; a given value, 0 too, is
// clamped (10 to 60 s on HTTP, 30 to 300 s on stdio).
func TestStreamHeartbeatClamps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		stdio bool
		ms    string
		want  int64
	}{{true, "1", 30000}, {true, "999999999999999999999999", 300000}, {false, "1", 10000}, {false, "99999999999999999999999", 60000},
		{false, "null", 30000}, {false, "0", 10000}, {true, "0", 30000}, {false, "", 30000}} {
		e := newStreamEnv(t)
		args := pollArgs(e.a.Handle, nil)
		if c.ms != "" {
			args["heartbeatMs"] = json.RawMessage(c.ms)
		}
		raw, _ := json.Marshal(args)
		ctx, stop := context.WithCancel(context.Background())
		var got int64
		j := &Joined{Connection: e.bind.Connection, Grant: e.bind.Grant, Check: func(c context.Context, in service.BindRequest) (service.Joined, error) {
			return e.v.BindJoined(c, service.Agent, in)
		}}
		_, rpcErr := stream(ctx, AgentService(e.v), j, events.Shape{Handle: true}, ExtensionRequest{ID: json.RawMessage("7"), Params: raw,
			Push: Push{Notify: func(_ context.Context, _ string, p any) error {
				got = p.(map[string]any)["heartbeatMs"].(int64)
				stop()
				return nil
			}}}, c.stdio, "")
		stop()
		if got != c.want || rpcErr != nil {
			t.Errorf("%+v: got %d %v", c, got, rpcErr)
		}
	}
}

type oneGrant struct{ id string }

func (g oneGrant) Authenticate(context.Context, string) (Principal, error) {
	return Principal{Grant: g.id}, nil
}

// On the endpoint a stream takes no request slot: with every slot taken,
// a request is 503 and a body whose method differs from Mcp-Method
// events/stream is 400 -32020, while a stream opens; it sends active, a
// heartbeat and, when the handle leaves, terminated, each with the
// subscription id, then the final result with resultType and the id.
func TestRemoteStreamOutsideTheCap(t *testing.T) {
	t.Parallel()
	e := newStreamEnv(t)
	var rm *Remote
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { rm.ServeHTTP(w, r) }))
	defer srv.Close()
	rm = NewRemote(AgentService(e.v), ServiceTokens(e.v), relayPlugins(), "test", nil, srv.Listener.Addr().(*net.TCPAddr).Port)
	rm.tokens = oneGrant{e.bind.Grant}
	for range maxRemoteInflight {
		rm.slots <- struct{}{}
	}
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Second)
	defer stop()
	request := func(method, header string) *http.Response {
		args := pollArgs(e.a.Handle, nil)
		args["heartbeatMs"] = 1
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "id": 52, "params": args})
		req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+RemotePath, bytes.NewReader(b))
		for k, v := range map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2026-07-28",
			"Authorization": "Bearer t", "Mcp-Method": header, "Mcp-Name": events.EventName} {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	for _, c := range []struct {
		method, header string
		code           int
	}{{"tools/list", "tools/list", 503}, {"tools/list", "events/stream", 400}} {
		resp := request(c.method, c.header)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.code || c.code == 400 && !strings.Contains(string(b), "-32020") {
			t.Fatalf("%s as %s: %d %s", c.method, c.header, resp.StatusCode, b)
		}
	}
	resp := request("events/stream", "events/stream")
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode)
	}
	reader := sseReader{t: t, r: bufio.NewReader(resp.Body)}
	for _, m := range []string{events.NotifyActive, events.NotifyHeartbeat, events.NotifyTerminated} {
		if m == events.NotifyTerminated {
			if _, err := e.v.Leave(context.Background(), service.Agent, e.bind); err != nil {
				t.Fatal(err)
			}
		}
		msg := reader.next()
		var note streamNote
		if string(msg["method"]) != fmt.Sprintf("%q", m) || json.Unmarshal(msg["params"], &note) != nil || string(note.Meta[events.MetaSubscriptionID]) != "52" {
			t.Fatalf("want %s: %s", m, frame(msg))
		}
	}
	msg := reader.next()
	var done struct {
		ResultType string                     `json:"resultType"`
		Meta       map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(msg["result"], &done) != nil || done.ResultType != "complete" || string(done.Meta[events.MetaSubscriptionID]) != "52" {
		t.Fatalf("the final result: %s", frame(msg))
	}
}
