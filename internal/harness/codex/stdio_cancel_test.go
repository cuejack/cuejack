package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// APP-DISCOVERY-WRITE-DEADLINE: the reviewer's stopped-reader probe.
// The cursor fills stdin before Call can enter recv. No cursor-size limit
// can replace transport cancellation. A failed probe kills only its own
// recorded process group so the test itself leaves no child behind.
//
// The caller's context ends once the next page's request reaches the
// stopped reader, and the call is timed from then: a deadline from the
// start also covered python's start and the handshake, and
// under load it ended the call before the write it probes.
func TestReviewerAppDiscoveryWriteDeadline(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	pidPath, writingPath := filepath.Join(bin, "pid"), filepath.Join(bin, "writing")
	script := `#!/usr/bin/env python3
import json, os, select, sys, time
open(os.environ['REVIEWER_PID'], 'w').write(str(os.getpid()))
for line in sys.stdin:
 r=json.loads(line)
 if r['method']=='initialize':
  print(json.dumps({'id':r['id'],'result':{}}),flush=True)
 elif r['method']=='mcpServerStatus/list':
  print(json.dumps({'id':r['id'],'result':{'data':[], 'nextCursor':'x'*131072}}),flush=True)
  select.select([sys.stdin], [], [])  # the next page's request is arriving; never read it
  open(os.environ['REVIEWER_WRITING'], 'w').write('1')
  time.sleep(60)
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("REVIEWER_PID", pidPath)
	t.Setenv("REVIEWER_WRITING", writingPath)
	other := exec.Command("/bin/sleep", "60")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { other.Process.Kill(); other.Wait() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan AppCheck, 1)
	go func() {
		done <- CheckApps(ctx, os.Environ(), home, []AppTool{{"join", "j"}, {"leave", "l"}, {"delegate", "d"}})
	}()
	pid := func() int {
		t.Helper()
		data, err := os.ReadFile(pidPath)
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	writing := func() bool { _, err := os.Stat(writingPath); return err == nil }
	for wait := time.Now().Add(30 * time.Second); !writing(); time.Sleep(10 * time.Millisecond) {
		select {
		case st := <-done:
			t.Fatalf("CheckApps returned before the next page's request reached the server: %+v", st)
		default:
		}
		if time.Now().After(wait) {
			t.Fatal("the next page's request did not reach the server in 30 s")
		}
	}
	cancelled := time.Now()
	cancel()
	select {
	case st := <-done:
		// The budget after the end is the 2 s cleanup bound and 0.5 s more,
		// as the earlier deadline-from-start form allowed (4 s - 1.5 s).
		if took := time.Since(cancelled); took > 2500*time.Millisecond {
			t.Fatalf("cancel plus 2 s cleanup exceeded: %v", took)
		}
		if st.State != "unverified" || !strings.Contains(st.Detail, "failed: canceled") {
			t.Fatalf("cancel result: %+v", st)
		}
		if err := syscall.Kill(pid(), 0); err != syscall.ESRCH {
			t.Fatalf("owned app-server was not reaped: %v", err)
		}
		if err := other.Process.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("unrelated process was killed: %v", err)
		}
	case <-time.After(5 * time.Second):
		if err := syscall.Kill(-pid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("failed to unwind after its recorded child group was killed")
		}
		t.Fatalf("CheckApps missed the cancel plus 2 s cleanup; needed test cleanup after %v", time.Since(cancelled))
	}
}

// A successful call's context is not the lifetime of the cached process.
// The next lease must use the same initialized stdio server after that
// context is cancelled; only cancellation during active I/O ends it.
func TestStdioPrivateServerOutlivesSuccessfulCallContext(t *testing.T) {
	log := filepath.Join(t.TempDir(), "rpc.jsonl")
	t.Setenv(fakeAppServerEnv, log)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := newPrivate(func() (string, error) { return self, nil }, os.Environ)
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := p.lease(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	s := p.homes[home]
	t.Cleanup(func() { p.expire(s, s.gen) })
	var out map[string]any
	if err := c.Call(ctx, "thread/queue/list", map[string]string{"threadId": "one"}, &out); err != nil {
		c.Close()
		t.Fatal(err)
	}
	c.Close()
	cancel()
	c, err = p.lease(context.Background(), home)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	next, end := context.WithTimeout(context.Background(), 20*time.Second)
	defer end()
	if err := c.Call(next, "thread/queue/list", map[string]string{"threadId": "two"}, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), `"method":"initialize"`) != 1 {
		t.Fatalf("server was replaced: %s", data)
	}
}
