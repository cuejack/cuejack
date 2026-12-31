package host

import (
	"bufio"
	"encoding/json"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

func TestHungTitleEndsWithTheAdapter(t *testing.T) {
	out, outw := io.Pipe()  // the adapter's stdout
	reqr, reqw := io.Pipe() // the adapter's stdin
	defer reqr.Close()
	before := runtime.NumGoroutine()
	p := &adapterProc{stdin: reqw}
	p.client = acp.NewClient(out, reqw, func(acp.Inbound) error { return nil })
	lines := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(reqr).ReadString('\n')
		lines <- line
		_, _ = io.Copy(io.Discard, reqr)
	}()
	caps := json.RawMessage(`{"agentCapabilities":{"sessionCapabilities":{"title":{}}}}`)
	returned := make(chan struct{})
	go func() { startTitle(p, caps, "Review\n the branch", "s1"); close(returned) }()
	select {
	case line := <-lines:
		if !strings.Contains(line, `"method":"session/set_title"`) || !strings.Contains(line, `"title":"Review the branch"`) {
			t.Fatalf("request %s", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("set_title was not written")
	}
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("startTitle waited for the answer")
	}
	// The adapter ends: its output closes and stdin with it.
	_ = outw.Close()
	_ = reqw.Close()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("%d goroutines, %d before\n%s", runtime.NumGoroutine(), before, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNoTitleRequestWithoutCapability(t *testing.T) {
	out, outw := io.Pipe()
	defer outw.Close()
	var w strings.Builder
	p := &adapterProc{}
	p.client = acp.NewClient(out, writerFunc(func(b []byte) (int, error) { return w.Write(b) }), nil)
	startTitle(p, json.RawMessage(`{"agentCapabilities":{"sessionCapabilities":{"title":null}}}`), "x", "s1")
	startTitle(p, json.RawMessage(`{"agentCapabilities":{"sessionCapabilities":{"title":{}}}}`), " \n", "s1")
	if w.Len() != 0 {
		t.Fatalf("written %q", w.String())
	}
}
