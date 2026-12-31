package local

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// echoRelay is a daemon MCP server that answers every request with its
// name, and counts the requests it read by id.
type echoRelay struct {
	name string
	mu   *sync.Mutex
	seen map[string]int
}

func (e echoRelay) Accept(context.Context, RelayDescriptor) (RelaySession, error) { return e, nil }
func (e echoRelay) Catalog() RelayCatalog                                         { return RelayCatalog{Catalog: "c", Tools: "t"} }
func (e echoRelay) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return nil
		}
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 {
			continue
		}
		e.mu.Lock()
		e.seen[string(m.ID)]++
		e.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"daemon": e.name}})
		if _, err := w.Write(append(b, '\n')); err != nil {
			return nil
		}
	}
}

// A request given to a link whose daemon is gone, before the relay saw
// the link end, is not sent and goes to the next daemon once. readEnded
// widens the window between the end of the link's reads and its loss.
func TestRequestOnADeadLinkIsNotSent(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-link-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	var mu sync.Mutex
	seen := map[string]int{}
	start := func(name string) func() {
		stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
			return ServeWithOptions(ctx, dir, ready, Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile}),
				MCP: func(*service.Service) MCPRelay { return echoRelay{name: name, mu: &mu, seen: seen} }})
		})
		return func() { _ = stop() }
	}
	stop1 := start("d1")

	ended := make(chan struct{}, 1)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	relayDone := make(chan error, 1)
	go func() {
		relayDone <- Relay(ctx, RelayOptions{Dir: dir, Descriptor: RelayDescriptor{Originator: "orch"}, In: inR, Out: outW, Hold: 10 * time.Second,
			readEnded: func() {
				select {
				case ended <- struct{}{}:
					time.Sleep(300 * time.Millisecond)
				default:
				}
			}})
		outW.Close()
	}()
	defer func() { cancel(); inW.Close(); <-relayDone }()
	out := bufio.NewReader(outR)
	send := func(id string) {
		t.Helper()
		if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":`+id+`,"method":"tools/list","params":{}}`+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(id string) map[string]json.RawMessage {
		t.Helper()
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(line, &m); err != nil || string(m["id"]) != id {
			t.Fatalf("answer to %s: %s", id, line)
		}
		return m
	}
	send("1")
	if m := answer("1"); string(m["result"]) != `{"daemon":"d1"}` {
		t.Fatalf("first call: %v", m)
	}
	stop1()
	<-ended // the link's reads ended; the relay has not lost it yet
	send("2")
	start("d2")
	if m := answer("2"); string(m["result"]) != `{"daemon":"d2"}` {
		t.Fatalf("a request on the dead link: %s %s", m["result"], m["error"])
	}
	mu.Lock()
	defer mu.Unlock()
	if seen["2"] != 1 {
		t.Fatalf("request 2 was read %d times", seen["2"])
	}
}

// halfDaemon is a daemon on the agent socket that speaks the relay
// bootstrap itself, so a test can close its write side alone. It answers
// each request with its name; with halfClose, after the first answer it
// closes its write side and goes on reading. seen counts the requests it
// read, by id.
type halfDaemon struct {
	name      string
	halfClose bool
	ln        net.Listener
	mu        sync.Mutex
	seen      map[string]int
}

func startHalfDaemon(t *testing.T, dir, name string, halfClose bool) *halfDaemon {
	t.Helper()
	path := SocketPath(dir, service.Agent)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	d := &halfDaemon{name: name, halfClose: halfClose, ln: ln, seen: map[string]int{}}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go d.serve(conn.(*net.UnixConn))
		}
	}()
	return d
}

func (d *halfDaemon) serve(conn *net.UnixConn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, req.Body)
	fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: %s\r\nConnection: Upgrade\r\n%s: %d\r\n%s: c\r\n%s: t\r\n\r\n",
		relayUpgrade, headerRelayProtocol, RelayProtocol, headerRelayCatalog, headerRelayTools)
	closed := false
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return
		}
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 {
			continue
		}
		d.mu.Lock()
		d.seen[string(m.ID)]++
		d.mu.Unlock()
		if closed {
			continue
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"daemon": d.name}})
		_, _ = conn.Write(append(b, '\n'))
		if d.halfClose {
			_ = conn.CloseWrite() // no more answers; requests are still read
			closed = true
		}
	}
}

func (d *halfDaemon) count(id string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.seen[id]
}

// Once the relay has seen a link's reads end, it gives that link no
// request, even one the old daemon would still read: the link has no way
// back. A request sent after that waits for the next daemon.
func TestNoDispatchAfterReadEOF(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-eof-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	old := startHalfDaemon(t, dir, "old", true)

	ended := make(chan struct{}, 1)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	relayDone := make(chan error, 1)
	go func() {
		relayDone <- Relay(ctx, RelayOptions{Dir: dir, Descriptor: RelayDescriptor{Originator: "orch"}, In: inR, Out: outW, Hold: 10 * time.Second,
			readEnded: func() {
				select {
				case ended <- struct{}{}:
					time.Sleep(300 * time.Millisecond)
				default:
				}
			}})
		outW.Close()
	}()
	defer func() { cancel(); inW.Close(); <-relayDone }()
	out := bufio.NewReader(outR)
	send := func(id string) {
		t.Helper()
		if _, err := io.WriteString(inW, `{"jsonrpc":"2.0","id":`+id+`,"method":"tools/list","params":{}}`+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	answer := func(id string) string {
		t.Helper()
		line, err := out.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(line, &m); err != nil || string(m["id"]) != id {
			t.Fatalf("answer to %s: %s", id, line)
		}
		return string(m["result"]) + string(m["error"])
	}
	send("1")
	if got := answer("1"); got != `{"daemon":"old"}` {
		t.Fatalf("first call: %s", got)
	}
	<-ended // the relay saw the old link's reads end
	send("2")
	old.ln.Close()
	startHalfDaemon(t, dir, "new", false)
	if got := answer("2"); got != `{"daemon":"new"}` {
		t.Fatalf("request 2 after the read EOF: %s", got)
	}
	if n := old.count("2"); n != 0 {
		t.Fatalf("the old daemon read request 2 %d times", n)
	}
}
