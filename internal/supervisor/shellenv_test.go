package supervisor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// shellStub is the owner's login shell in tests: it checks it was started
// as an interactive login shell, prints rc-file noise around the command,
// and runs the command in a fixed environment, exiting with its status as
// a login shell's -c does. STUB_SHELL_MODE makes it
// fail, hang, print no dump, leave a process holding stdout, or (cut) leave
// one and stop before the end marker.
const shellStub = `#!/bin/sh
[ "$1" = "-ilc" ] || { echo "not a login shell: $*" >&2; exit 2; }
echo "rc noise before"
printf 'NOISE=before\0'
cmd=$2
case "$STUB_SHELL_MODE" in
fail) echo "rc: SYNTHETIC_SECRET=fixture-only" >&2; echo "SYNTHETIC_SECRET=fixture-only"; exit 3 ;;
hang) sleep 60 ;;
empty) cmd=$(printf '%s' "$2" | sed 's/command env -0 && //') ;;
envfails) printf '#!/bin/sh\nprintf "PARTIAL=fixture\\0"\nexit 7\n' > "$STUB_BIN/env"; chmod +x "$STUB_BIN/env" ;;
holder) (while [ -e "$STUB_HOLD" ]; do sleep 0.05; done) & ;;
cut) (sleep 2) & cmd=$(printf '%s' "$2" | sed 's/ && printf.*$//') ;;
esac
/usr/bin/env -i FROM_SHELL='a b=c' PATH="$STUB_BIN:/shell/bin:/usr/bin:/bin" CUEJACK_SERVICE=0 CUEJACK_OTHER=x \
	SHLVL=7 OLDPWD=/from/shell MULTI="line1
line2" /bin/sh -c "$cmd"
status=$?
echo "rc noise after"
printf 'NOISE=after\0'
exit $status
`

// stubShell makes the stub the owner's shell.
func stubShell(t *testing.T, mode string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "login-shell")
	if err := os.WriteFile(path, []byte(shellStub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", path)
	t.Setenv("STUB_SHELL_MODE", mode)
	t.Setenv("STUB_BIN", t.TempDir()) // envfails puts a failing env here, first on the command's PATH
	t.Setenv("STUB_HOLD", filepath.Join(t.TempDir(), "hold"))
	return path
}

// The dump between the markers is read exactly, values with spaces, "=" and
// newlines included, and the rc files' noise before and after it is ignored.
// The holder case: a process the rc files left holding stdout does not hold
// the resolution: once the shell is reaped, what it left in the pipe is read,
// and the end marker shows the dump whole. The holder holds until the test
// releases it, past the resolution's own deadline: a resolution that waited
// for it would fail at the deadline, so its success shows it, whatever the
// machine's load.
//
// Rule: the login-shell environment is read from the dump between the
// markers, and a process the rc files left holding stdout does not hold
// the resolution. It must fail when the resolution reads stdout to its end
// (bounded(ctx, true, shell, ...)) and when the
// end marker does not cut the rc files' noise after the dump.
func TestResolveShellEnvReadsTheDumpOnly(t *testing.T) {
	for _, mode := range []string{"", "holder"} {
		shell := stubShell(t, mode)
		hold := os.Getenv("STUB_HOLD")
		if err := os.WriteFile(hold, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		env, err := ResolveShellEnv(context.Background(), 5*time.Second)
		os.Remove(hold) // the holder ends
		if err != nil {
			t.Fatalf("%q: %v", mode, err)
		}
		if env.Shell != shell || env.Vars["FROM_SHELL"] != "a b=c" || env.Vars["MULTI"] != "line1\nline2" ||
			!strings.HasSuffix(env.Vars["PATH"], ":/shell/bin:/usr/bin:/bin") || env.Vars["NOISE"] != "" {
			t.Fatalf("%q: %+v", mode, env)
		}
		// The rc files' noise, before or after the dump, is in no key
		// either: a cut that left it would join it to a name.
		for k := range env.Vars {
			if strings.Contains(k, "NOISE") || strings.ContainsAny(k, "\n ") {
				t.Fatalf("%q: noise read as a variable: %q", mode, k)
			}
		}
		if s := env.Summary(); !strings.HasPrefix(s, "from "+shell+" at ") || strings.Contains(s, "a b=c") {
			t.Fatalf("summary %q", s)
		}
	}
}

// A shell that fails, prints no dump, or does not finish in time is a
// failure with a structured reason that never holds the shell's output (a
// secret on its stderr or stdout stays out). An env -0 that fails is not
// masked by the end marker: its exit status is the reason. A hung shell's
// processes are killed at the deadline, by the pid when ps is slower than
// it. Only the hung shell
// meets the short deadline: one that ends on its own gets a long one, so a
// slow start on a loaded machine is not read as a hang. A shell that
// stops before the end marker fails even though the pipe it left was read
// to empty: only the marker shows the dump whole.
func TestResolveShellEnvFailures(t *testing.T) {
	for mode, want := range map[string]string{
		"fail":     "-ilc: exit status 3",
		"envfails": "-ilc: exit status 7",
		"empty":    "printed an empty environment",
		"hang":     "did not finish within 500ms",
		"cut":      "printed no environment between the markers",
	} {
		stubShell(t, mode)
		timeout := time.Minute
		if mode == "hang" {
			timeout = 500 * time.Millisecond
		}
		start := time.Now()
		_, err := ResolveShellEnv(context.Background(), timeout)
		if err == nil || !strings.HasSuffix(strings.TrimSuffix(err.Error(), "; "+errKilledByPID.Error()), want) || strings.Contains(err.Error(), "fixture") || (mode == "hang" && time.Since(start) > ShellTimeout/2) {
			t.Fatalf("%s: %v after %v", mode, err, time.Since(start))
		}
	}
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing"))
	if _, err := ResolveShellEnv(context.Background(), time.Second); err == nil {
		t.Fatal("a missing shell resolved")
	}
}

// The shell's values win over the unit's; CUEJACK_* come from the unit
// only; the shell's own per-process variables are dropped.
func TestMergeOrder(t *testing.T) {
	got := Merge(map[string]string{"PATH": "/shell", "FROM_SHELL": "1", "CUEJACK_SERVICE": "0", "CUEJACK_OTHER": "x",
		"_": "/bin/env", "SHLVL": "3", "PWD": "/w", "OLDPWD": "/o"})
	if len(got) != 2 || got["PATH"] != "/shell" || got["FROM_SHELL"] != "1" {
		t.Fatalf("merge: %v", got)
	}
}

// Where the account's shell comes from when SHELL is unset.
func TestAccountShell(t *testing.T) {
	if got := dsclShell("UserShell: /bin/zsh\n"); got != "/bin/zsh" {
		t.Fatalf("dscl: %q", got)
	}
	if got := passwdShell("root:x:0:0::/root:/bin/bash\nowner:x:1000:1000::/home/owner:/usr/bin/fish\n", "1000"); got != "/usr/bin/fish" {
		t.Fatalf("passwd: %q", got)
	}
}

// At a service daemon's start (the shellenv role), the resolved variables
// reach a child process: the shell's values win, unit-only variables stay,
// no CUEJACK_* comes from the shell, CUEJACK_SERVICE is not passed on (a
// daemon the child starts resolves nothing), and per-process ones are not
// taken.
func TestChildSeesTheResolvedEnvironment(t *testing.T) {
	stubShell(t, "")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), roleEnv+"=shellenv", "CUEJACK_SERVICE=1", "UNIT_ONLY=kept", "FROM_SHELL=unit")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	child := map[string]string{}
	for _, kv := range strings.Split(string(out), "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			child[k] = v
		}
	}
	if child["FROM_SHELL"] != "a b=c" || child["MULTI"] != "line1\nline2" || !strings.HasSuffix(child["PATH"], ":/shell/bin:/usr/bin:/bin") ||
		child["UNIT_ONLY"] != "kept" || child["CUEJACK_SERVICE"] != "" || strings.Contains(string(out), "CUEJACK_SERVICE=") || child["CUEJACK_OTHER"] != "" || child["OLDPWD"] == "/from/shell" {
		t.Fatalf("child environment: %q", out)
	}
}

// Without SHELL the account lookup (dscl here) runs under the same deadline
// as the shell and is killed with it.
func TestAccountLookupSharesTheDeadline(t *testing.T) {
	stub := filepath.Join(t.TempDir(), "dscl")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nsleep 30\necho 'UserShell: /bin/sh'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := dscl
	dscl = stub
	defer func() { dscl = old }()
	t.Setenv("SHELL", "")
	start := time.Now()
	_, err := ResolveShellEnv(context.Background(), 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "account lookup did not finish within 300ms") || time.Since(start) > 3*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

// dscl's answer has no end marker, so it must be read to its end: a dscl
// that leaves a process holding stdout past the deadline fails, never
// yields a shell path from what the pipe held.
func TestAccountLookupReadsItsWholeOutput(t *testing.T) {
	stub := filepath.Join(t.TempDir(), "dscl")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho 'UserShell: /bin/sh'\n(sleep 9) &\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := dscl
	dscl = stub
	defer func() { dscl = old }()
	t.Setenv("SHELL", "")
	start := time.Now()
	_, err := ResolveShellEnv(context.Background(), 500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "account lookup did not finish within 500ms") || time.Since(start) > 5*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}

// When the shell's identity cannot be read (ps fails), or was read at start
// but cannot be checked at the deadline (ps answers once, then fails), the
// deadline still ends it: its group is killed by the pid it was started
// with, and the error says so. Before, Cancel
// then signalled nothing and a shell that never ends held the resolution.
func TestDeadlineWithoutIdentityKillsByPID(t *testing.T) {
	for name, stub := range map[string]string{
		"never":      "#!/bin/sh\nexit 1\n",
		"start only": "#!/bin/sh\n[ -e \"$0.used\" ] && exit 1\ntouch \"$0.used\"\nexec /bin/ps \"$@\"\n",
	} {
		psDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(psDir, "ps"), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", psDir+":/usr/bin:/bin")
		stubShell(t, "hang")
		var got []int
		old := groupSignal
		groupSignal = func(pid int) { got = append(got, pid); old(pid) }
		start := time.Now()
		_, err := ResolveShellEnv(context.Background(), time.Second)
		took := time.Since(start)
		groupSignal = old
		if err == nil || !strings.Contains(err.Error(), "did not finish within 1s; its identity could not be read or checked") || len(got) != 1 || took > ShellTimeout/2 {
			t.Fatalf("%s: %v after %v, signalled %v", name, err, took, got)
		}
		if _, err := os.Stat(filepath.Join(psDir, "ps.used")); name == "start only" && err != nil {
			t.Fatalf("%s: the identity was never read at start", name)
		}
	}
}

// The deadline signals only through Cmd.Cancel, while the command is
// unreaped, and by the identity recorded right after start. The call ends
// once the identity is recorded, not after a time: a ps that is slower than
// the deadline leaves no identity (TestDeadlineWithoutIdentityKillsByPID).
func TestDeadlineSignalsByIdentity(t *testing.T) {
	stubShell(t, "hang")
	var got []host.Proc
	old := boundedSignal
	boundedSignal = func(p []host.Proc) error { got = p; return old(p) }
	defer func() { boundedSignal = old }()
	ctx, end := context.WithCancel(context.Background())
	defer end()
	identified = end
	defer func() { identified = func() {} }()
	if _, err := ResolveShellEnv(ctx, time.Minute); err == nil {
		t.Fatal("a hung shell resolved")
	}
	if len(got) != 1 || got[0].Start == "" || got[0].PGID != got[0].PID {
		t.Fatalf("signalled %+v", got)
	}
}
