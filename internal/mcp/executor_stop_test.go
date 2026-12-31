package mcp

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

func executorEnv(k string) string {
	switch k {
	case harness.EnvHostSocket:
		return "/tmp/synthetic/state/hosts/session/host.sock"
	case harness.EnvIncarnation:
		return "inc-synthetic"
	}
	return ""
}

// An answer blocked on a harness that keeps stdout open but does not read
// cannot hold a signal stop.
func TestExecutorBlockedOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	in, client := io.Pipe()
	defer in.Close()
	defer client.Close()
	entered, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	done := make(chan error, 1)
	go func() {
		done <- ServeExecutor(ctx, in, blockedWriter{entered: entered, release: release}, executorEnv)
	}()
	if _, err := io.WriteString(client, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatal("answer did not start")
	}
	cancel() // what main's signal handler does
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(outputWait / 2):
		t.Fatal("the executor bridge still runs with its stdout blocked")
	}
}

// At the end of stdin the bridge waits for its owed answer while the harness
// reads; a harness that stops reading for outputWait breaks the output, and
// the bridge ends with that error.
func TestExecutorOutputThatIsNotReadEnds(t *testing.T) {
	defer func(w time.Duration) { outputWait = w }(outputWait)
	outputWait = 200 * time.Millisecond
	in, client := io.Pipe()
	defer in.Close()
	entered, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	done := make(chan error, 1)
	go func() {
		done <- ServeExecutor(context.Background(), in, blockedWriter{entered: entered, release: release}, executorEnv)
	}()
	if _, err := io.WriteString(client, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	<-entered
	client.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the bridge ended without an error, want the failed output")
		}
	case <-time.After(outputWait + time.Second):
		t.Fatal("the bridge still runs with its output not read")
	}
}
