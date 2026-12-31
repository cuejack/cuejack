package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

// mainRole makes the test binary run main() with its own arguments, so a
// test drives the real command: its signal handling and its os.Stdin.
const mainRole = "CUEJACK_MAIN_TEST_ROLE"

func TestMain(m *testing.M) {
	if os.Getenv(mainRole) == "main" {
		main()
		os.Exit(0)
	}
	testenv.Main(m)
}

// signalBound is how long `cuejack mcp` may take to exit after SIGINT or
// SIGTERM. It is not scaled for -race: the process only returns.
const signalBound = 500 * time.Millisecond

// cuejack starts the test binary as the cuejack command.
func cuejack(state string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], append([]string{"--state-dir", state}, args...)...)
	// A -race binary sleeps 1 s at exit unless told not to.
	cmd.Env = append(append(os.Environ(), mainRole+"=main", "GORACE=atexit_sleep_ms=0"), env...)
	return cmd
}

// startDaemon runs a daemon on state until the test ends.
func startDaemon(t *testing.T, state string) {
	t.Helper()
	d := cuejack(state, nil, "daemon", "serve")
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.Process.Signal(syscall.SIGTERM)
		_ = d.Wait()
	})
	testenv.Eventually(t, "the daemon", testenv.Scale(20*time.Second), func() bool {
		return cuejack(state, nil, "daemon", "status").Run() == nil
	})
}

// mcpServer is a running `cuejack mcp`, its stdin held open by the test.
type mcpServer struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr *bufio.Reader
	exited chan error
}

func startMCP(t *testing.T, state string, env []string, mode ...string) *mcpServer {
	t.Helper()
	cmd := cuejack(state, env, append([]string{"mcp"}, mode...)...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &mcpServer{cmd: cmd, in: in, out: bufio.NewReader(out), stderr: bufio.NewReader(stderr), exited: make(chan error, 1)}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		in.Close()
		<-s.exited
	})
	// Wait reads the pipes to their end only after the process exits; the
	// test reads them itself, so Wait runs once the reads are done or abandoned.
	go func() {
		state, err := cmd.Process.Wait()
		if err == nil && !state.Success() {
			err = &exec.ExitError{ProcessState: state}
		}
		s.exited <- err
	}()
	s.send(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"exit-test","version":"0"}}}`)
	if line, err := s.out.ReadString('\n'); err != nil || !strings.Contains(line, `"id":1`) || strings.Contains(line, `"error"`) {
		t.Fatalf("initialize: %q, %v", line, err)
	}
	s.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return s
}

func (s *mcpServer) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(s.in, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

// stop ends the server the way how says; it fails the test unless the
// server exits with status 0 within bound.
func (s *mcpServer) stop(t *testing.T, how string, bound time.Duration) {
	t.Helper()
	start := time.Now()
	switch how {
	case "SIGINT":
		_ = s.cmd.Process.Signal(syscall.SIGINT)
	case "SIGTERM":
		_ = s.cmd.Process.Signal(syscall.SIGTERM)
	case "EOF":
		s.in.Close()
	}
	select {
	case err := <-s.exited:
		s.exited <- err
		took := time.Since(start)
		if err != nil {
			t.Errorf("%s: exit %v, want status 0", how, err)
		}
		if took > bound {
			t.Errorf("%s: exited after %v, want within %v", how, took, bound)
		}
	case <-time.After(bound + 5*time.Second):
		t.Errorf("%s: still running %v after it, want an exit within %v", how, bound+5*time.Second, bound)
	}
}

// heldCall is a call that is in flight when the server is stopped.
type heldCall struct {
	request string
	// answers is when the call ends by itself, from when it is sent; zero
	// for a call that does not end within the test.
	answers time.Duration
	// ready waits until the call is held.
	ready func(t *testing.T, s *mcpServer)
}

// The relay forms hold a notices wait of 2 s in the daemon.
var relayHeld = heldCall{
	request: `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"notices","arguments":{"waitSeconds":2}}}`,
	answers: 2 * time.Second,
	ready:   func(*testing.T, *mcpServer) { time.Sleep(300 * time.Millisecond) },
}

// The executor bridge holds an ask that its host (slowHost) answers after
// 2 s.
var executorHeld = heldCall{
	request: `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask","arguments":{"text":"q?"}}}`,
	answers: 2 * time.Second,
	ready:   func(*testing.T, *mcpServer) { time.Sleep(300 * time.Millisecond) },
}

// Or an ask whose host cannot be reached: the bridge retries with growing
// pauses. After the fifth try it pauses 1.6 s, longer than signalBound.
var executorRetrying = heldCall{
	request: `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask","arguments":{"text":"q?"}}}`,
	ready: func(t *testing.T, s *mcpServer) {
		for tries := 0; tries < 5; {
			line, err := s.stderr.ReadString('\n')
			if err != nil {
				t.Fatalf("executor bridge stderr: %v", err)
			}
			if strings.Contains(line, "not delivered yet") {
				tries++
			}
		}
	},
}

// Or a harness that keeps stdout open but stops reading it:
// 64 answers to tools/list fill the pipe, so one answer is blocked in its
// write when the signal comes.
var executorUnread = heldCall{
	request: `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	ready: func(t *testing.T, s *mcpServer) {
		for id := 3; id <= 65; id++ {
			s.send(t, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`, id))
		}
		time.Sleep(300 * time.Millisecond)
	},
}

// slowHost serves a host socket at path that answers each request after
// wait, until the test ends.
func slowHost(t *testing.T, path string, wait time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				var req struct {
					ID json.RawMessage `json:"id"`
				}
				line, err := bufio.NewReader(conn).ReadBytes('\n')
				if err != nil || json.Unmarshal(line, &req) != nil {
					return
				}
				time.Sleep(wait)
				fmt.Fprintf(conn, `{"jsonrpc":"2.0","id":%s,"result":{}}`+"\n", req.ID)
			}()
		}
	}()
}

// Each client form, with a call in flight and while it waits at the end of
// stdin.
func TestMCPExitsOnSignalsAndEndOfInput(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "cj-exit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	state := filepath.Join(root, "state")
	startDaemon(t, state)
	executorEnv := func(socket string) []string {
		return []string{"CUEJACK_HOST_SOCKET=" + socket, "CUEJACK_SESSION_INCARNATION=inc-exit-test"}
	}
	unreachable := executorEnv(filepath.Join(root, "hosts", "gone", "host.sock"))
	idle := []string{"SIGINT", "SIGTERM", "EOF"}
	inFlight := []string{"SIGINT", "SIGTERM", "EOF", "EOF+SIGTERM"}
	n := 0
	for _, c := range []struct {
		name string
		env  []string
		mode []string
		held *heldCall
		hows []string
	}{
		{"claude", nil, []string{"--client", "claude"}, nil, idle},
		{"codex", nil, []string{"--client", "codex"}, nil, idle},
		{"originator", nil, []string{"--originator", "exit-test"}, nil, idle},
		{"originator-in-flight", nil, []string{"--originator", "exit-test"}, &relayHeld, inFlight},
		{"executor", unreachable, []string{"--executor"}, nil, idle},
		{"executor-in-flight", nil, []string{"--executor"}, &executorHeld, inFlight},
		{"executor-retrying", unreachable, []string{"--executor"}, &executorRetrying, []string{"SIGINT", "SIGTERM"}},
		{"executor-unread", unreachable, []string{"--executor"}, &executorUnread, []string{"SIGINT", "SIGTERM"}},
	} {
		for _, how := range c.hows {
			n++
			socket := filepath.Join(root, "hosts", fmt.Sprint(n), "host.sock")
			t.Run(c.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				env := c.env
				if c.name == "executor-in-flight" {
					slowHost(t, socket, c.held.answers)
					env = executorEnv(socket)
				}
				s := startMCP(t, state, env, c.mode...)
				var sent time.Time
				if c.held != nil {
					s.send(t, c.held.request)
					sent = time.Now()
					c.held.ready(t, s)
				}
				switch {
				case how == "EOF+SIGTERM":
					// A signal while it waits to write what it owes.
					s.in.Close()
					time.Sleep(200 * time.Millisecond)
					s.stop(t, "SIGTERM", signalBound)
				case how == "EOF" && c.held != nil:
					// The answer is written when the call ends, then it exits.
					s.stop(t, how, time.Until(sent.Add(c.held.answers))+signalBound)
					rest, _ := io.ReadAll(s.out)
					if !strings.Contains(string(rest), `"id":2`) || !strings.Contains(string(rest), `"result"`) {
						t.Errorf("EOF: output after the end of stdin %q, want the answer to request 2", rest)
					}
				default:
					s.stop(t, how, signalBound)
				}
			})
		}
	}
}
