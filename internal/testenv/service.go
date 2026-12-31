package testenv

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// StubServiceManagers puts recording launchctl, systemctl and loginctl
// stubs first on PATH. Each appends its arguments to a log and keeps a tiny
// service state in files, "loaded" and "pid", so tests assert on the
// commands issued and never reach the real launchd or systemd. It also
// gives the test its own empty HOME, where the service units live, so no
// unit of an earlier test or -count run is there.
type ServiceStub struct {
	t          *testing.T
	log, state string
}

// The launchctl stub keeps the menu bar's state under "menubar-loaded" and
// "menubar-pid"; the daemon uses "loaded" and "pid".
const launchctlStub = `#!/bin/sh
echo "launchctl $*" >> "$STUB_LOG"
[ "$1" = "$STUB_FAIL" ] && { echo "$1 failed" >&2; exit 5; }
p=
case "$*" in
*/dev.cuejack.menubar|*/dev.cuejack.menubar.plist) p=menubar- ;;
esac
case "$1" in
print)
	[ -f "$STUB_STATE/${p}loaded" ] || { echo "Could not find service" >&2; exit 113; }
	echo "$2 = {"
	sed -n 's:.*<string>\(.*\)</string>:		\1:p' "$STUB_STATE/${p}loaded"
	[ -f "$STUB_STATE/${p}pid" ] && echo "	pid = $(cat "$STUB_STATE/${p}pid")"
	echo "	last exit code = 0"
	echo "}" ;;
bootstrap) cat "$3" > "$STUB_STATE/${p}loaded" 2>/dev/null; echo 4242 > "$STUB_STATE/${p}pid" ;;
bootout) rm -f "$STUB_STATE/${p}loaded" "$STUB_STATE/${p}pid" ;;
kickstart) echo 4242 > "$STUB_STATE/${p}pid" ;;
kill) echo 4343 > "$STUB_STATE/${p}pid" ;;
esac
`

const systemctlStub = `#!/bin/sh
echo "systemctl $*" >> "$STUB_LOG"
shift
[ "$1" = "$STUB_FAIL" ] && { echo "$1 failed" >&2; exit 5; }
case "$1" in
show)
	if [ -f "$STUB_STATE/loaded" ]; then echo LoadState=loaded; else echo LoadState=not-found; fi
	if [ -f "$STUB_STATE/pid" ]; then echo ActiveState=active; echo "MainPID=$(cat "$STUB_STATE/pid")"
	else echo ActiveState=inactive; echo MainPID=0; fi
	echo ExecMainCode=1; echo ExecMainStatus=0 ;;
daemon-reload) touch "$STUB_STATE/loaded" ;;
start|restart) echo 4343 > "$STUB_STATE/pid" ;;
stop) rm -f "$STUB_STATE/pid" ;;
disable) if [ "$2" = --now ]; then rm -f "$STUB_STATE/pid"; fi ;;
esac
`

const loginctlStub = `#!/bin/sh
echo "loginctl $*" >> "$STUB_LOG"
if [ -f "$STUB_STATE/linger" ]; then echo Linger=yes; else echo Linger=no; fi
`

func StubServiceManagers(t *testing.T) *ServiceStub {
	t.Helper()
	root := t.TempDir()
	s := &ServiceStub{t: t, log: filepath.Join(root, "log"), state: filepath.Join(root, "state")}
	bin := filepath.Join(root, "bin")
	home := filepath.Join(root, "home")
	for _, d := range []string{bin, s.state, home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, script := range map[string]string{"launchctl": launchctlStub, "systemctl": systemctlStub, "loginctl": loginctlStub} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STUB_LOG", s.log)
	t.Setenv("STUB_STATE", s.state)
	t.Setenv("STUB_FAIL", "")
	t.Setenv("HOME", home)
	return s
}

// Fail makes the subcommand sub (bootstrap, start, ...) exit 5.
func (s *ServiceStub) Fail(sub string) { s.t.Setenv("STUB_FAIL", sub) }

// SetPID makes the stub's service run a daemon with pid, or none with 0.
func (s *ServiceStub) SetPID(pid int) {
	s.t.Helper()
	path := filepath.Join(s.state, "pid")
	if pid == 0 {
		os.Remove(path)
		return
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

// Load makes launchd have the service, its daemon running with pid (none
// with 0).
func (s *ServiceStub) Load(pid int) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.state, "loaded"), nil, 0o600); err != nil {
		s.t.Fatal(err)
	}
	s.SetPID(pid)
}

// Commands returns the commands issued since the last call.
func (s *ServiceStub) Commands() []string {
	s.t.Helper()
	b, err := os.ReadFile(s.log)
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	os.Remove(s.log)
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}
