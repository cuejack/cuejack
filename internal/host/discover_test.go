package host

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// A discovery run's environment is built from an allow-list: a hostile
// adapter env cannot point the adapter at the owner's home or configuration
// or pass credentials, the daemon's own variables are dropped except PATH,
// locale and terminal, and the temporary HOME, CLAUDE_CONFIG_DIR, CODEX_HOME,
// TMPDIR and CLAUDE_CODE_TMPDIR (at that TMPDIR, whatever the adapter env or
// the daemon set) come last, once each.
func TestDiscoveryEnvIsAnAllowList(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	p, err := Profile{Name: "claude", Purpose: "p", Provider: "claude", Path: "/bin/sh", Adapter: AdapterCommand{
		Command: []string{"/bin/x"}, Env: map[string]string{
			"HOME": "/owner", "CODEX_HOME": "/owner/.codex", "CLAUDE_CONFIG_DIR": "/owner/.claude", "TMPDIR": "/owner/tmp",
			"XDG_CONFIG_HOME": "/owner/.config", "ANTHROPIC_API_KEY": "k", "CLAUDE_CODE_OAUTH_TOKEN": "t", "OPENAI_BASE_URL": "u",
			"NPM_CONFIG_DIR": "/owner/npm", "GH_TOKEN": "g", "CLAUDE_CODE_TMPDIR": "/owner/cctmp", "NODE_OPTIONS": "--max-old-space-size=100", "FAKE_ACP_STATE": "/s"}}}.Effective(plugins)
	if err != nil {
		t.Fatal(err)
	}
	daemon := []string{"PATH=/usr/bin:/bin", "HOME=/real", "LANG=C", "LC_ALL=C", "ANTHROPIC_API_KEY=k2", "SSH_AUTH_SOCK=/x",
		"CODEX_HOME=/real/.codex", "AWS_PROFILE=p", "EDITOR=vi", "CLAUDE_CODE_TMPDIR=/real/cctmp"}
	env, err := discoveryEnv(plugins, p, root, home, daemon)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		got[name] = append(got[name], value)
	}
	want := map[string]string{
		"PATH": "/usr/bin:/bin", "LANG": "C", "LC_ALL": "C", "NODE_OPTIONS": "--max-old-space-size=100", "FAKE_ACP_STATE": "/s",
		harness.EnvRole: harness.RoleExecutor, "CLAUDE_CODE_EXECUTABLE": "/bin/sh",
		"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude"), "CODEX_HOME": filepath.Join(home, ".codex"),
		"TMPDIR": filepath.Join(root, "tmp"), "CLAUDE_CODE_TMPDIR": filepath.Join(root, "tmp"),
	}
	for name, value := range want {
		if len(got[name]) != 1 || got[name][0] != value {
			t.Errorf("%s = %v, want %q", name, got[name], value)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s passed: %v", name, got[name])
		}
	}
	tail := env[len(env)-5:]
	if strings.Join(tail, " ") != "HOME="+home+" CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude")+" CODEX_HOME="+
		filepath.Join(home, ".codex")+" TMPDIR="+filepath.Join(root, "tmp")+" CLAUDE_CODE_TMPDIR="+filepath.Join(root, "tmp") {
		t.Errorf("the temporary paths are not last: %v", tail)
	}
}

// A version check cannot hang discovery, and leaves nothing behind: a command
// that exits leaving a helper on stdout has its group, helper included, killed
// once it is reaped, and its version is read; a command that does not exit by
// the deadline is killed with its group through Cmd.Cancel. No identity lookup
// (ps) runs on either path. Reading the output shares the deadline: a helper
// that left the group and holds stdout a while is waited for, and one that
// holds it past the deadline leaves the version unknown at the deadline, not
// later.
//
// A timing test: the 1.5 s bounds are the product bound it measures, kept
// strict. It fails when binaryVersion ignores the caller's deadline
// (context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)) or honors it
// late (its context ends 4 s after the caller's). No bound covers the script's
// start: the cases that end at the caller's end cancel it only once the script
// has reached the state the case is about (its helper started, or left the
// group), and measure from that cancel; the cases that answer run under a
// deadline of a minute and measure from the script's last step. A slow start of
// the script is not a slow check, and no deadline ends the script before it
// recorded what the test checks.
func TestVersionCheckCannotHang(t *testing.T) {
	dir := t.TempDir()
	// A script's group is its own pid (RunGroup starts it as a group
	// leader); it writes it here. RunGroup's signals are procrun's test.
	group := func(name string) int {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name+".pgid"))
		n, cerr := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || cerr != nil {
			t.Fatalf("%s: no group id: %v %v", name, err, cerr)
		}
		return n
	}
	// answered runs the check under a deadline of a minute, far past a
	// script's start, and returns the version and the time from when the
	// script, as its last step, wrote marker: the time the check takes
	// after the command ended. A check that ends before the marker is seen
	// took no time after it.
	answered := func(name, script, marker string) (string, time.Duration) {
		t.Helper()
		bin := filepath.Join(dir, name)
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		done := make(chan string, 1)
		go func() { done <- binaryVersion(ctx, bin, []string{"PATH=/usr/bin:/bin"}, dir) }()
		for {
			select {
			case v := <-done:
				return v, 0
			case <-time.After(10 * time.Millisecond):
			}
			if b, err := os.ReadFile(marker); err == nil && strings.HasSuffix(string(b), "\n") {
				break
			}
		}
		at := time.Now()
		v := <-done
		return v, time.Since(at)
	}
	// cancelAt runs the check under a context it cancels once the script
	// wrote marker, and returns the version and the time from that cancel.
	cancelAt := func(name, script, marker string) (string, time.Duration) {
		t.Helper()
		bin := filepath.Join(dir, name)
		if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		type result struct {
			v   string
			end time.Time
		}
		done := make(chan result, 1)
		go func() {
			v := binaryVersion(ctx, bin, []string{"PATH=/usr/bin:/bin"}, dir)
			done <- result{v, time.Now()}
		}()
		for wait := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if b, err := os.ReadFile(marker); err == nil && strings.HasSuffix(string(b), "\n") {
				break
			}
			select {
			case r := <-done:
				t.Fatalf("%s: the check ended (version %q) before the script wrote %s", name, r.v, marker)
			default:
			}
			if time.Now().After(wait) {
				t.Fatalf("%s: the script did not write %s", name, marker)
			}
		}
		at := time.Now()
		cancel()
		r := <-done
		return r.v, r.end.Sub(at)
	}
	gone := func(what string, group int) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH) && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		if !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH) {
			t.Fatalf("%s: a process of group %d outlived the check", what, group)
		}
	}

	// Exits at once, leaving a helper that holds stdout for 30 s: the group
	// is killed after the reap, which ends the read. Its last step writes
	// exits.done.
	v, took := answered("exits", "#!/bin/sh\necho $$ > "+filepath.Join(dir, "exits.pgid")+"\nsleep 30 &\necho v1\necho > "+
		filepath.Join(dir, "exits.done")+"\n", filepath.Join(dir, "exits.done"))
	if v != "v1" || took > 1500*time.Millisecond {
		t.Fatalf("exits: version %q %v after the command ended", v, took)
	}
	gone("exits", group("exits"))

	// A helper that left the group holds stdout: 300 ms is a slow read
	// within the deadline; one that holds it 2 s outlasts the caller's end,
	// which ends the check with the version unknown. Each helper ends by
	// itself.
	escape := func(name, hold string) string {
		// The helper writes .left once it left the group; the script
		// answers after that, and its last step writes .done.
		left := filepath.Join(dir, name+".left")
		return "#!/bin/sh\nperl -MPOSIX -e 'setsid(); open(F, \">\", $ARGV[0]); print F \"left\\n\"; close F; select(undef, undef, undef, " + hold + ")' " + left +
			" &\nwhile [ ! -e " + left + " ]; do sleep 0.01; done\necho " + name + "\necho > " + filepath.Join(dir, name+".done") + "\n"
	}
	if v, took := answered("slow", escape("slow", "0.3"), filepath.Join(dir, "slow.done")); v != "slow" || took > 1500*time.Millisecond {
		t.Fatalf("slow read: version %q %v after the command ended", v, took)
	}
	if v, took := cancelAt("held", escape("held", "2"), filepath.Join(dir, "held.left")); v != "" || took > 1500*time.Millisecond {
		t.Fatalf("held past the caller's end: version %q %v after the cancel", v, took)
	}

	// Never exits: the caller's end kills the command's group, the helper
	// it started included. The script records its group after the helper
	// started, and the cancel comes then.
	v, took = cancelAt("hangs", "#!/bin/sh\nsleep 30 &\necho $$ > "+filepath.Join(dir, "hangs.pgid")+"\nsleep 30\n", filepath.Join(dir, "hangs.pgid"))
	if v != "" || took > 1500*time.Millisecond {
		t.Fatalf("hangs: version %q %v after the cancel", v, took)
	}
	gone("hangs", group("hangs"))

	// A plain command still answers.
	ok := filepath.Join(dir, "ok")
	if err := os.WriteFile(ok, []byte("#!/bin/sh\necho 'tool 1.2.3'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if v := binaryVersion(context.Background(), ok, []string{"PATH=/usr/bin:/bin"}, dir); v != "tool 1.2.3" {
		t.Errorf("plain version = %q", v)
	}
}
