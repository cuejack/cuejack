package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// putBuild puts a program at path, as an upgrade does, that answers version
// and refuses to serve with the text no, when there is one.
func putBuild(t *testing.T, path, version, no string) {
	t.Helper()
	script := "#!/bin/sh\n[ \"$1\" = version ] && { echo '" + version + "'; exit 0; }\n[ -z '" + no + "' ] && exit 0\necho 'cuejack: " + no + "' >&2\nexit 1\n"
	if err := os.WriteFile(path+".new", []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// The last build of the old form gives way to the first dated release.
func TestFollow(t *testing.T) {
	old := followLook
	followLook = 5 * time.Millisecond
	t.Cleanup(func() { followLook = old })
	path := filepath.Join(t.TempDir(), "cuejack")
	putBuild(t, path, "v0.1.0-rc1-5617-g5a48c5773", "")
	held, asked := make(chan string, 100), make(chan bool, 100)
	var refuse atomic.Bool
	done := make(chan string, 1)
	go func() {
		done <- follow(t.Context(), path, "v0.1.0-rc1-5617-g5a48c5773", func(context.Context) bool {
			asked <- true
			return !refuse.Load()
		}, func(name string) { held <- name })
	}()
	hears := func(want string) {
		t.Helper()
		select {
		case got := <-held:
			if got != want {
				t.Fatalf("heard %q, want %q", got, want)
			}
		case got := <-done:
			t.Fatalf("followed %q", got)
		case <-time.After(20 * time.Second):
			t.Fatalf("heard nothing, want %q", want)
		}
	}
	quiet := func(why string) {
		t.Helper()
		select {
		case got := <-held:
			t.Fatalf("%s: heard %q", why, got)
		case <-asked:
			t.Fatalf("%s: asked", why)
		case got := <-done:
			t.Fatalf("%s: followed %q", why, got)
		case <-time.After(100 * time.Millisecond):
		}
	}
	hears("")
	quiet("the same build")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	quiet("missing")
	// One that gives no version is tried a few times, then said once.
	calls := path + ".calls"
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho x >> "+calls+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	hears("The Cuejack that is installed now does not say its version")
	quiet("no version")
	if b, _ := os.ReadFile(calls); len(b) != 2*followTries {
		t.Fatalf("asked for the version %d times, want %d", len(b)/2, followTries)
	}
	// One that cannot serve is said and asked once.
	refuse.Store(true)
	putBuild(t, path, "v2", "")
	hears("Cuejack v2 is installed, but it cannot start with your data")
	for len(asked) > 0 { // a look across the swap asks and does not count
		<-asked
	}
	quiet("refused")
	putBuild(t, path, "v0.1.0-rc1-5617-g5a48c5773", "")
	hears("")
	refuse.Store(false)
	putBuild(t, path, "26.1227.1-beta", "")
	select {
	case got := <-done:
		if got != "26.1227.1-beta" {
			t.Fatalf("followed %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it was not followed")
	}
}

// The service's daemon, as a process whose unit names path: it stays over a
// build that cannot serve and says so, and ends with a failure for one that can, which
// every service manager starts again. The child's own words reach no log.
func TestDaemonFollowsItsUnitsProgram(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	path := filepath.Join(t.TempDir(), "cuejack")
	putBuild(t, path, "test-version", "")
	args, _ := json.Marshal([]string{"--state-dir", dir, "daemon", "serve"})
	cmd := exec.Command(os.Args[0])
	cmd.Args[0] = path
	cmd.Env = append(os.Environ(), roleEnv+"=cli", "CUEJACK_CLI_TEST_ARGS="+string(args), "CUEJACK_SERVICE=1", "SHELL=/bin/sh")
	var log strings.Builder
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	held := func() string {
		st, err := c.Setup(t.Context(), service.SetupRequest{})
		if err != nil {
			return "no answer"
		}
		return st.Daemon.Held
	}
	testenv.Eventually(t, "the daemon answers", 30*time.Second, func() bool { return held() == "" })
	putBuild(t, path, "v2", "SECRET")
	want := "Cuejack v2 is installed, but it cannot start with your data, so test-version goes on. To try again and see the reason: cuejack service restart"
	testenv.Eventually(t, "the daemon says why it stays", 30*time.Second, func() bool { return held() == want })
	putBuild(t, path, "v3", "")
	select {
	case err := <-done:
		if err == nil || !strings.Contains(log.String(), menubar.ErrReplaced.Error()) || strings.Contains(log.String(), "SECRET") || strings.Count(log.String(), want) != 1 || !strings.Contains(log.String(), "Cuejack v3 is installed at "+path) {
			t.Fatalf("the daemon ended with %v:\n%s", err, log.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not end for the build that can serve")
	}
}
