package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// A peer that stops reading, and a relay that must stop. Write waits are
// injected short.

// bigInstructions makes the initialize answer larger than a pipe's or a
// socket's buffer.
func bigInstructions(text string, tools []Tool) (string, []Tool) {
	return strings.Repeat("x", 1<<20), tools
}

// A client that stops reading the relay's output ends the relay with an
// error after the write wait, and the blocked write is released.
func TestRelayStopsWhenTheClientDoesNotRead(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{catalog: bigInstructions})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	log := &syncLog{}
	done := make(chan error, 1)
	go func() {
		done <- local.Relay(context.Background(), local.RelayOptions{Dir: dir, Descriptor: local.RelayDescriptor{Originator: "orch"},
			In:  strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}` + "\n"),
			Out: w, Log: log, WriteWait: 300 * time.Millisecond})
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "does not read its output") || !strings.Contains(log.String(), "does not read its output") {
			t.Fatalf("relay ended with %v; log %q", err, log.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the relay is still blocked on a client that does not read")
	}
	// The relay closed its output: the blocked write ended, and the reader
	// gets what was written, then the end.
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatal(err)
	}
}

// Cancellation (SIGTERM in the process) stops a relay whose client sends
// nothing, and so does the end of its input.
func TestRelayStopsWhileTheClientIsIdle(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{})
	for _, how := range []string{"cancel", "eof"} {
		in, inW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- local.Relay(ctx, local.RelayOptions{Dir: dir, Descriptor: local.RelayDescriptor{Originator: "orch"}, In: in, Out: io.Discard})
		}()
		time.Sleep(200 * time.Millisecond) // connected and idle
		if how == "cancel" {
			cancel()
		} else {
			inW.Close()
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", how, err)
			}
		case <-time.After(loadCloseWait - time.Second):
			t.Fatalf("%s: the relay does not stop while its client is idle", how)
		}
		cancel()
		// The relay closed its input: a write to it fails, not blocks.
		if _, err := inW.Write([]byte("{}\n")); err == nil {
			t.Fatalf("%s: the relay's input is still open", how)
		}
	}
}

// The daemon ends a relay connection it cannot write to in time: nothing
// is appended to the partial frame, and the connection closes.
func TestDaemonEndsAStreamItCannotWrite(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startRelayDaemon(t, dir, daemonOptions{catalog: bigInstructions, writeWait: 300 * time.Millisecond})
	conn, err := net.Dial("unix", local.SocketPath(dir, service.Agent))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	desc, _ := json.Marshal(local.RelayDescriptor{Originator: "orch", Instance: local.NewRelayInstance()})
	req, _ := http.NewRequest("POST", "http://cuejack/v1/mcp/relay", bytes.NewReader(desc))
	req.Header.Set("Upgrade", "cuejack-mcp-relay")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Cuejack-Relay-Protocol", "1")
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(br, req); err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("upgrade: %v %v", resp, err)
	}
	io.WriteString(conn, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`+"\n")
	time.Sleep(time.Second) // the answer's write times out
	io.WriteString(conn, `{"jsonrpc":"2.0","id":2,"method":"ping","params":{}}`+"\n")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	rest, err := io.ReadAll(br)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the daemon keeps a connection it could not write to open")
	}
	if bytes.Contains(rest, []byte(`"id":2`)) || bytes.Count(rest, []byte("\n")) > 0 {
		t.Fatalf("the daemon wrote on after a failed write: %d bytes, last %q", len(rest), rest[max(0, len(rest)-80):])
	}
}

// blockedWriter never finishes a write until released; entered, when set,
// is told that a write has started.
type blockedWriter struct{ entered, release chan struct{} }

func (w blockedWriter) Write([]byte) (int, error) {
	if w.entered != nil {
		select {
		case w.entered <- struct{}{}:
		default:
		}
	}
	<-w.release
	return 0, io.ErrClosedPipe
}

// A request holds its admission until its answer starts to be written:
// while the first answer is being written and no write ends,
// maxRelayedInflight more requests run and wait to be written, one more
// is refused, and reading waits rather than starting more.
func TestInflightIncludesBlockedAnswers(t *testing.T) {
	t.Parallel()
	r, w := io.Pipe()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	ran := make(chan struct{}, 100)
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), r, blockedWriter{entered, release}, Server{Relayed: true,
			Tools: []Tool{{Name: "probe", Call: func(context.Context, Call) Result { ran <- struct{}{}; return Result{Text: "ok"} }}}})
	}()
	send := func(id int) error {
		_, err := fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"probe","arguments":{}}}`+"\n", id)
		return err
	}
	// The first answer owns the blocked write before any other request is
	// read.
	if err := send(0); err != nil {
		t.Fatal(err)
	}
	<-entered
	// Far more than the reader's 64 KiB buffer: the sender can end only
	// if reading goes on.
	const flood = 2000
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for i := range flood {
			if send(1+i) != nil {
				return
			}
		}
	}()
	runs := 0
	for ; runs < maxRelayedInflight+1; runs++ {
		select {
		case <-ran:
		case <-time.After(20 * time.Second):
			t.Fatalf("%d requests ran; the bound is %d plus the one being written", runs, maxRelayedInflight)
		}
	}
	for quiet := false; !quiet; {
		select {
		case <-ran:
			runs++
		case <-time.After(500 * time.Millisecond):
			quiet = true
		}
	}
	if runs != maxRelayedInflight+1 {
		t.Fatalf("%d requests ran with no answer written; the bound is %d plus the one being written", runs, maxRelayedInflight)
	}
	select {
	case <-sent:
		t.Fatal("reading went on while no answer could be written")
	default:
	}
	// The first failed write ends the session.
	close(release)
	w.Close()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "writing answers") {
			t.Fatalf("Serve ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve does not end after a failed write")
	}
}

// The end of the client's input while the daemon stops still writes every
// reply owed: 64 waits get 64 distinct unknown-outcome errors, then the
// output ends.
func TestEOFDuringDaemonShutdownWritesEveryReply(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{})
	c := startRelay(t, dir, local.RelayDescriptor{Originator: "orch"}, 0)
	c.initialize("probe", false)
	for i := range maxRelayedInflight {
		c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"notices","arguments":{"waitSeconds":50}}}`, 100+i))
	}
	time.Sleep(200 * time.Millisecond) // every wait is under way
	c.in.Close()
	d.stop()
	seen := map[string]bool{}
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case m, ok := <-c.lines:
			if !ok {
				if len(seen) != maxRelayedInflight {
					t.Fatalf("%d of %d replies before the output ended", len(seen), maxRelayedInflight)
				}
				return
			}
			id := string(m["id"])
			if seen[id] {
				t.Fatalf("a second reply to %s", id)
			}
			seen[id] = true
			if !bytes.Contains(m["result"], []byte("outcome is unknown")) {
				t.Fatalf("not an unknown outcome: %s", frame(m))
			}
		case <-timer.C:
			t.Fatalf("the relay did not end: %d replies", len(seen))
		}
	}
}

// logLines is a log that a test reads while the relay writes it.
type logLines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestClientEOFIsAQuietEnd(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	d := startRelayDaemon(t, dir, daemonOptions{})
	run := func(log *logLines) (*io.PipeWriter, context.CancelFunc, chan error) {
		in, inW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- local.Relay(ctx, local.RelayOptions{Dir: dir, Descriptor: local.RelayDescriptor{Originator: "orch"}, In: in, Out: io.Discard, Log: log})
		}()
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(log.String(), "connected to the daemon") {
			if time.Now().After(deadline) {
				t.Fatalf("the relay did not connect: %s", log)
			}
			time.Sleep(10 * time.Millisecond)
		}
		return inW, cancel, done
	}
	for _, how := range []string{"eof", "cancel"} {
		log := &logLines{}
		inW, cancel, done := run(log)
		if how == "eof" {
			inW.Close()
		} else {
			cancel()
		}
		if err := <-done; err != nil || strings.Contains(log.String(), "lost the connection") {
			t.Fatalf("%s: %v, log %q", how, err, log)
		}
		cancel()
	}
	log := &logLines{}
	inW, cancel, done := run(log)
	defer func() { cancel(); inW.Close(); <-done }()
	d.stop()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(log.String(), "lost the connection to the daemon") {
		if time.Now().After(deadline) {
			t.Fatalf("a lost daemon was not logged: %q", log)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// handOff is an output that gives each frame to the test and returns only
// after the test sent its next request: a slot the answer still held would
// refuse that request.
type handOff struct {
	frames  chan []byte
	proceed chan struct{}
}

func (h handOff) Write(p []byte) (int, error) {
	h.frames <- bytes.Clone(p)
	<-h.proceed
	return len(p), nil
}

// A client that read an answer can send its next request at once: the
// answer's slot is free before it is written, so with every other slot
// held, the next request is never refused.
func TestReadAnswerFreesItsSlot(t *testing.T) {
	t.Parallel()
	r, w := io.Pipe()
	out := handOff{frames: make(chan []byte, maxRelayedInflight+8), proceed: make(chan struct{})}
	hold := make(chan struct{})
	held := make(chan struct{}, maxRelayedInflight)
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), r, out, Server{Relayed: true, Tools: []Tool{
			{Name: "hold", Call: func(ctx context.Context, _ Call) Result {
				held <- struct{}{}
				select {
				case <-hold:
				case <-ctx.Done():
				}
				return Result{Text: "held"}
			}},
			{Name: "probe", Call: func(context.Context, Call) Result { return Result{Text: "ok"} }},
		}})
	}()
	send := func(id int, tool string) {
		if _, err := fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":{}}}`+"\n", id, tool); err != nil {
			t.Fatal(err)
		}
	}
	for i := range maxRelayedInflight - 1 {
		send(1000+i, "hold")
	}
	for range maxRelayedInflight - 1 {
		<-held // every slot but one is held
	}
	send(0, "probe")
	for i := range 200 {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(<-out.frames, &m); err != nil {
			t.Fatal(err)
		}
		if string(m["id"]) != fmt.Sprint(i) || m["error"] != nil {
			close(out.proceed)
			t.Fatalf("answer %d: %v", i, m)
		}
		send(i+1, "probe")
		out.proceed <- struct{}{}
	}
	close(out.proceed)
	close(hold)
	w.Close()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}
