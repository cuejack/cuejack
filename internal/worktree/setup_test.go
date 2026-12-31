package worktree_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/worktree"
)

// An edit in the checkout, committed later or not; a link, a directory, a
// script over 64 KiB.
func TestReadSetup(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	head := Git(t, repo, "rev-parse", "HEAD")
	if s, _, why := worktree.ReadSetup(ctx, repo, head); s != "" || why != "" {
		t.Fatalf("no script = %q %q", s, why)
	}
	mkdirs(t, filepath.Join(repo, ".cuejack"))
	script := filepath.Join(repo, worktree.SetupFile)
	write(t, script, "echo committed\n")
	Git(t, repo, "add", worktree.SetupFile)
	Git(t, repo, "commit", "-q", "-m", "setup")
	commit := Git(t, repo, "rev-parse", "HEAD")
	write(t, script, "echo edited\n")
	if s, from, why := worktree.ReadSetup(ctx, repo, commit); s != "echo committed" || from != worktree.SetupFromCommit || why != "" {
		t.Fatalf("committed script = %q %q", s, why)
	}
	if s, _, why := worktree.ReadSetup(ctx, repo, head); s != "" || why != "" {
		t.Fatalf("an earlier commit = %q %q", s, why)
	}
	cases := []struct {
		name string
		make func()
		why  string
	}{
		{"link", func() { os.Remove(script); symlink(t, "/bin/true", script) }, "is a symbolic link"},
		{"directory", func() { os.Remove(script); mkdirs(t, script); write(t, filepath.Join(script, "f"), "x") }, "is not a regular file"},
		{"large", func() { os.RemoveAll(script); write(t, script, strings.Repeat("#", 64<<10+1)) }, "is over 64 KiB"},
	}
	for _, c := range cases {
		c.make()
		Git(t, repo, "add", "-A", ".cuejack")
		Git(t, repo, "commit", "-q", "-m", c.name)
		if s, _, why := worktree.ReadSetup(ctx, repo, Git(t, repo, "rev-parse", "HEAD")); s != "" || !strings.Contains(why, c.why) {
			t.Fatalf("%s = %q %q", c.name, s, why)
		}
	}
	if _, _, why := worktree.ReadSetup(ctx, repo, strings.Repeat("0", 40)); !strings.Contains(why, "cannot read") {
		t.Fatalf("a missing commit = %q", why)
	}
}

// Also a committed script, and a tracked or not ignored copy.
func TestReadSetupFromMainCheckout(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	head := Git(t, repo, "rev-parse", "HEAD")
	// A linked worktree finds the main checkout as .worktreeinclude does.
	linked := filepath.Join(t.TempDir(), "linked")
	Git(t, repo, "worktree", "add", "-q", "-b", "linked", linked)
	mkdirs(t, filepath.Join(repo, ".cuejack"))
	script := filepath.Join(repo, worktree.SetupFile)
	write(t, script, "echo ignored\n")
	if s, from, why := worktree.ReadSetup(ctx, linked, head); s != "" || from != "" || why != "" {
		t.Fatalf("untracked, not ignored = %q %q %q", s, from, why)
	}
	write(t, filepath.Join(repo, ".git", "info", "exclude"), worktree.SetupFile+"\n")
	for _, dir := range []string{repo, linked} {
		if s, from, why := worktree.ReadSetup(ctx, dir, head); s != "echo ignored" || from != worktree.SetupFromMainCheckout || why != "" {
			t.Fatalf("ignored, from %s = %q %q %q", dir, s, from, why)
		}
	}

	// A commit with a script wins over the ignored copy.
	mkdirs(t, filepath.Join(linked, ".cuejack"))
	write(t, filepath.Join(linked, worktree.SetupFile), "echo committed\n")
	Git(t, linked, "add", "-f", worktree.SetupFile)
	Git(t, linked, "commit", "-q", "-m", "setup")
	branch := Git(t, linked, "rev-parse", "HEAD")
	if s, from, why := worktree.ReadSetup(ctx, repo, branch); s != "echo committed" || from != worktree.SetupFromCommit || why != "" {
		t.Fatalf("committed and ignored = %q %q %q", s, from, why)
	}

	// Tracked in the main checkout (staged, not in the base commit) is
	// not ignored, so no script; tracked with an edit, the commit's runs.
	Git(t, repo, "add", "-f", worktree.SetupFile)
	if s, from, why := worktree.ReadSetup(ctx, repo, head); s != "" || from != "" || why != "" {
		t.Fatalf("staged = %q %q %q", s, from, why)
	}
	Git(t, repo, "commit", "-q", "-m", "tracked")
	tracked := Git(t, repo, "rev-parse", "HEAD")
	write(t, script, "echo edited\n")
	if s, from, why := worktree.ReadSetup(ctx, repo, tracked); s != "echo ignored" || from != worktree.SetupFromCommit || why != "" {
		t.Fatalf("tracked with an edit = %q %q %q", s, from, why)
	}
	Git(t, repo, "rm", "-q", "--cached", worktree.SetupFile)
	Git(t, repo, "commit", "-q", "-m", "untrack")

	cases := []struct {
		name string
		make func()
		why  string
	}{
		{"link", func() { os.Remove(script); symlink(t, "/bin/true", script) }, "the main checkout's .cuejack/worktree-setup is a symbolic link"},
		{"linked directory", func() {
			os.RemoveAll(filepath.Join(repo, ".cuejack"))
			real := t.TempDir()
			write(t, filepath.Join(real, "worktree-setup"), "echo through a link\n")
			symlink(t, real, filepath.Join(repo, ".cuejack"))
		}, "is refused (a symbolic link or a file is in its path)"},
		{"directory", func() {
			os.Remove(filepath.Join(repo, ".cuejack"))
			mkdirs(t, script)
		}, "is not a regular file"},
		{"large", func() { os.RemoveAll(script); write(t, script, strings.Repeat("#", 64<<10+1)) }, "the main checkout's .cuejack/worktree-setup is over 64 KiB; it is not run"},
	}
	for _, c := range cases {
		c.make()
		if s, from, why := worktree.ReadSetup(ctx, repo, head); s != "" || from != worktree.SetupFromMainCheckout || !strings.Contains(why, c.why) {
			t.Fatalf("%s = %q %q %q", c.name, s, from, why)
		}
	}
	// A repository without a main checkout (bare) has no ignored copy.
	bare := filepath.Join(t.TempDir(), "bare.git")
	Git(t, repo, "clone", "-q", "--bare", repo, bare)
	if s, from, why := worktree.ReadSetup(ctx, bare, head); s != "" || from != "" || why != "" {
		t.Fatalf("bare = %q %q %q", s, from, why)
	}
}

// A committed script that is empty or only newlines.
func TestReadSetupEmptyCommitted(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	mkdirs(t, filepath.Join(repo, ".cuejack"))
	script := filepath.Join(repo, worktree.SetupFile)
	for _, body := range []string{"", "\n\n"} {
		write(t, script, body)
		Git(t, repo, "add", "-f", worktree.SetupFile)
		Git(t, repo, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("empty %q", body))
		commit := Git(t, repo, "rev-parse", "HEAD")
		// The main checkout untracks it and keeps an ignored copy.
		Git(t, repo, "rm", "-q", "--cached", worktree.SetupFile)
		Git(t, repo, "commit", "-q", "-m", "untrack")
		write(t, filepath.Join(repo, ".git", "info", "exclude"), worktree.SetupFile+"\n")
		write(t, script, "echo uncommitted\n")
		if s, from, why := worktree.ReadSetup(ctx, repo, commit); s != "" || from != worktree.SetupFromCommit || why != "" {
			t.Fatalf("committed %q = %q %q %q", body, s, from, why)
		}
		if s, from, _ := worktree.ReadSetup(ctx, repo, Git(t, repo, "rev-parse", "HEAD")); s != "echo uncommitted" || from != worktree.SetupFromMainCheckout {
			t.Fatalf("after untrack = %q %q", s, from)
		}
		write(t, filepath.Join(repo, ".git", "info", "exclude"), "")
	}
}

// A directory on the path, the last component, swapped after the checks.
func TestReadSetupSwapAfterChecks(t *testing.T) {
	ctx := context.Background()
	repo := Repo(t)
	head := Git(t, repo, "rev-parse", "HEAD")
	write(t, filepath.Join(repo, ".git", "info", "exclude"), worktree.SetupFile+"\n")
	dir := filepath.Join(repo, ".cuejack")
	outside := t.TempDir()
	write(t, filepath.Join(outside, "worktree-setup"), "echo outside\n")
	cases := []struct {
		name, why string
		swap      func()
	}{
		{"parent to an outside link", "path escapes from parent", func() {
			if err := os.Rename(dir, dir+".old"); err != nil {
				t.Fatal(err)
			}
			symlink(t, outside, dir)
		}},
		{"leaf to a link inside", "it changed while it was read", func() {
			os.Remove(filepath.Join(dir, "worktree-setup"))
			symlink(t, "../README", filepath.Join(dir, "worktree-setup"))
		}},
		{"leaf to a link outside", "path escapes from parent", func() {
			os.Remove(filepath.Join(dir, "worktree-setup"))
			symlink(t, filepath.Join(outside, "worktree-setup"), filepath.Join(dir, "worktree-setup"))
		}},
		{"leaf to another file", "it changed while it was read", func() {
			os.Remove(filepath.Join(dir, "worktree-setup"))
			write(t, filepath.Join(dir, "worktree-setup"), "echo swapped\n")
		}},
	}
	for _, c := range cases {
		os.RemoveAll(dir + ".old")
		os.Remove(dir)
		os.RemoveAll(dir)
		mkdirs(t, dir)
		write(t, filepath.Join(dir, "worktree-setup"), "echo inside\n")
		restore := worktree.SetBeforeOpen(c.swap)
		s, from, why := worktree.ReadSetup(ctx, repo, head)
		restore()
		if s != "" || from != worktree.SetupFromMainCheckout || !strings.Contains(why, c.why) {
			t.Fatalf("%s = %q %q %q", c.name, s, from, why)
		}
	}
}

func TestRunSetup(t *testing.T) {
	dir, logs := t.TempDir(), t.TempDir()
	log := filepath.Join(logs, "w", "setup.log")
	env := []string{"PATH=" + os.Getenv("PATH"), "KEEP=kept", "CUEJACK_BRANCH=inherited"}
	r := worktree.RunSetup(context.Background(), worktree.SetupRun{
		Script: `echo "$KEEP $CUEJACK_SOURCE_CHECKOUT $CUEJACK_WORKTREE $CUEJACK_BRANCH $(pwd -P)"
i=0; while [ $i -lt 30 ]; do echo line$i; i=$((i+1)); done
exit 4`,
		Dir: dir, Source: "/src", Branch: "cuejack/x", Env: env, Log: log})
	if r.Err != nil || r.Exit != 4 || r.TimedOut || r.Stopped {
		t.Fatalf("result = %+v", r)
	}
	b, err := os.ReadFile(log)
	real, _ := filepath.EvalSymlinks(dir)
	if err != nil || !strings.HasPrefix(string(b), "kept /src "+dir+" cuejack/x "+real+"\n") {
		t.Fatalf("log = %q %v", b, err)
	}
	lines := strings.Split(r.Tail, "\n")
	if len(lines) != 20 || lines[0] != "line12" || lines[18] != "" || !strings.Contains(lines[19], "exit status 4") {
		t.Fatalf("tail = %q", r.Tail)
	}
	// Ten MiB of output: the log keeps the tail.
	r = worktree.RunSetup(context.Background(), worktree.SetupRun{Script: "yes 0123456789abcdef | head -c 10485760; echo; echo last", Dir: dir, Env: env, Log: log})
	b, err = os.ReadFile(log)
	if r.Err != nil || r.Exit != 0 || err != nil || len(b) > 4<<20+200 || !strings.HasPrefix(string(b), "[cuejack] earlier output cut") ||
		!strings.Contains(r.Tail, "last") || len(r.Tail) > 2<<10 {
		t.Fatalf("result = %+v, log %d bytes %v", r, len(b), err)
	}
}

// waitGone waits until no process has the pid in file.
func waitGone(t *testing.T, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		t.Fatalf("pid file %q %v", b, err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
	}
	t.Fatalf("process %d still runs", pid)
}

// A timeout or the end of the context kills the whole group, a background
// child included; so does the script's exit, for what it left there.
func TestRunSetupKillsTheGroup(t *testing.T) {
	dir := t.TempDir()
	env := []string{"PATH=" + os.Getenv("PATH")}
	child := filepath.Join(dir, "child")
	// The pid file appears whole (renamed), so the stop below never sees
	// it empty.
	script := fmt.Sprintf("sleep 60 &\necho $! > %s.tmp && mv %s.tmp %s\nwait\n", child, child, child)
	// A timeout before the child's pid is written says nothing of the child:
	// the run gets twice the time then.
	var r worktree.SetupResult
	for timeout := 300 * time.Millisecond; ; timeout *= 2 {
		r = worktree.RunSetup(context.Background(), worktree.SetupRun{Script: script, Dir: dir, Env: env, Log: filepath.Join(dir, "l1"), Timeout: timeout})
		if !r.TimedOut || r.Exit != -1 {
			t.Fatalf("timeout = %+v", r)
		}
		if _, err := os.Stat(child); err == nil {
			break
		}
	}
	waitGone(t, child)

	ctx, stop := context.WithCancelCause(context.Background())
	go func() {
		for {
			if _, err := os.Stat(child + "2"); err == nil {
				stop(errors.New("the test stopped it"))
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	r = worktree.RunSetup(ctx, worktree.SetupRun{Script: strings.ReplaceAll(script, child, child+"2"), Dir: dir, Env: env, Log: filepath.Join(dir, "l2")})
	if !r.Stopped || !strings.Contains(r.Tail, "killed: the test stopped it") {
		t.Fatalf("stopped = %+v", r)
	}
	waitGone(t, child+"2")

	r = worktree.RunSetup(context.Background(), worktree.SetupRun{Script: fmt.Sprintf("sleep 60 >/dev/null 2>&1 &\necho $! > %s3\n", child), Dir: dir, Env: env,
		Log: filepath.Join(dir, "l3")})
	if r.Exit != 0 || r.Err != nil || r.Elapsed > 30*time.Second {
		t.Fatalf("left behind = %+v", r)
	}
	waitGone(t, child+"3")
}

// writeSpec writes a setup spec into dir, as the daemon does.
func writeSpec(t *testing.T, dir string, spec worktree.SetupSpec) {
	t.Helper()
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, worktree.SetupSpecFile), string(b))
}

func TestSuperviseAndCheck(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	goOn, marker := filepath.Join(work, "go"), filepath.Join(work, "ran")
	writeSpec(t, dir, worktree.SetupSpec{Script: fmt.Sprintf("echo ran >> %s\nwhile [ ! -e %s ]; do sleep 0.05; done\n", marker, goOn), Dir: work})
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- worktree.Supervise(context.Background(), dir, wr, nil) }()
	if line, _ := bufio.NewReader(rd).ReadString('\n'); line != "ready\n" {
		t.Fatalf("ready = %q", line)
	}
	st, err := worktree.CheckSetup(dir)
	if err != nil || !st.Running || st.Pid != os.Getpid() || st.Outcome != nil {
		t.Fatalf("while running = %+v %v", st, err)
	}
	write(t, goOn, "")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	st, err = worktree.CheckSetup(dir)
	if err != nil || st.Running || st.Outcome == nil || st.Outcome.State != worktree.SetupOK || st.Outcome.Exit != 0 {
		t.Fatalf("after = %+v %v", st, err)
	}
	// Never twice: a second supervisor finds the result.
	if err := worktree.Supervise(context.Background(), dir, wr, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(marker); string(b) != "ran\n" {
		t.Fatalf("runs = %q", b)
	}
}

// A free lock without a result: the supervisor died.
func TestCheckSetupAfterTheSupervisorDied(t *testing.T) {
	dir := t.TempDir()
	st, err := worktree.CheckSetup(dir)
	if err != nil || st.Outcome == nil || st.Outcome.State != worktree.SetupInterrupted || !strings.Contains(st.Outcome.Detail, "before the script started") {
		t.Fatalf("no group = %+v %v", st, err)
	}
	marker := filepath.Join(dir, "ran")
	writeSpec(t, dir, worktree.SetupSpec{Script: "touch " + marker, Dir: dir})
	if err := worktree.Supervise(context.Background(), dir, os.Stdout, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a supervisor ran after the interrupted result: %v", err)
	}

	dir = t.TempDir()
	group := exec.Command("sleep", "30")
	group.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := group.Start(); err != nil {
		t.Fatal(err)
	}
	defer group.Process.Kill()
	write(t, filepath.Join(dir, worktree.SetupGroupFile), strconv.Itoa(group.Process.Pid)+"\n")
	st, err = worktree.CheckSetup(dir)
	if err != nil || !st.Held || st.Group != group.Process.Pid || st.Outcome != nil {
		t.Fatalf("group alive = %+v %v", st, err)
	}
	if err := syscall.Kill(group.Process.Pid, 0); err != nil {
		t.Fatalf("the check signalled the group: %v", err)
	}
	group.Process.Kill()
	group.Wait()
	st, err = worktree.CheckSetup(dir)
	if err != nil || st.Outcome == nil || st.Outcome.State != worktree.SetupInterrupted || !strings.Contains(st.Outcome.Detail, "process group has ended") {
		t.Fatalf("group gone = %+v %v", st, err)
	}
}

// Started that runs and Started that fails.
func TestRunSetupWaitsForTheGroupRecord(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := "touch " + marker + "\nif read -r line; then echo \"stdin: $line\"; else echo stdin closed; fi\n"
	env := []string{"PATH=" + os.Getenv("PATH")}
	var group int
	r := worktree.RunSetup(context.Background(), worktree.SetupRun{Script: script, Dir: dir, Env: env, Log: filepath.Join(dir, "l1"),
		Started: func(pgid int) error {
			time.Sleep(100 * time.Millisecond)
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the script ran before its group was recorded: %v", err)
			}
			group = pgid
			return nil
		}})
	if r.Err != nil || r.Exit != 0 || group <= 1 || !strings.Contains(r.Tail, "stdin closed") {
		t.Fatalf("released = %+v (group %d)", r, group)
	}
	os.Remove(marker)
	r = worktree.RunSetup(context.Background(), worktree.SetupRun{Script: script, Dir: dir, Env: env, Log: filepath.Join(dir, "l2"),
		Started: func(pgid int) error { group = pgid; return errors.New("disk full") }})
	if r.Err == nil || !strings.Contains(r.Err.Error(), "cannot record the script's process group, so it was not run: disk full") {
		t.Fatalf("record failed = %+v", r)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the script ran without its group record: %v", err)
	}
	if !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH) {
		t.Fatalf("group %d still exists", group)
	}
}
