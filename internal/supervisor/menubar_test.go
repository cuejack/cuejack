package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/testenv"
)

func TestMenuBarUnitAndIndependentJob(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	home := t.TempDir()
	m, _ := New("darwin", home, "", 501)
	u := Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	data := string(m.RenderMenuBar(u))
	for _, want := range []string{"<string>dev.cuejack.menubar</string>", "<key>SuccessfulExit</key><false/>", "<string>menubar</string>", "<string>--wait-for-instance</string>", "menubar.log", "<key>ProcessType</key>\n\t<string>Interactive</string>", "<key>LimitLoadToSessionType</key>\n\t<string>Aqua</string>"} {
		if !strings.Contains(data, want) {
			t.Fatal(want, data)
		}
	}
	if strings.Contains(string(plist(u)), "<key>LimitLoadToSessionType</key>") {
		t.Fatal("menu bar GUI policy leaked into the daemon job")
	}
	if strings.Contains(data, "<string>serve</string>") || strings.Contains(data, ServiceEnv) {
		t.Fatal(data)
	}
	if _, err := m.Install(context.Background(), u, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.InstallMenuBar(context.Background(), u, false); err != nil {
		t.Fatal(err)
	}
	daemon, _ := m.Status(context.Background())
	menu, _ := m.MenuBarStatus(context.Background())
	if !daemon.Loaded || !menu.Loaded {
		t.Fatal(daemon, menu)
	}
	if err := m.UninstallMenuBar(context.Background()); err != nil {
		t.Fatal(err)
	}
	daemon, _ = m.Status(context.Background())
	if !daemon.Loaded {
		t.Fatal("menu bar affected daemon")
	}
	if !strings.Contains(strings.Join(stub.Commands(), "\n"), "gui/501/dev.cuejack.menubar") {
		t.Fatal(strings.Join(stub.Commands(), "\n"))
	}
}
func TestMenuBarInstallRollback(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	home := t.TempDir()
	m, _ := New("darwin", home, "", 501)
	u := Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	stub.Fail("bootstrap")
	if _, err := m.InstallMenuBar(context.Background(), u, false); err == nil {
		t.Fatal("failed bootstrap")
	}
	if _, err := os.Stat(m.MenuBarPath()); !os.IsNotExist(err) {
		t.Fatal("new failed unit survived", err)
	}
}

func TestMenuBarReinstallStartsPreviouslyQuitJob(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	home := t.TempDir()
	m, _ := New("darwin", home, "", 501)
	u := Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	if _, err := m.InstallMenuBar(context.Background(), u, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(os.Getenv("STUB_STATE"), "menubar-pid")); err != nil {
		t.Fatal(err)
	}
	stub.Commands() // drain earlier installation commands
	if changed, err := m.InstallMenuBar(context.Background(), u, false); err != nil || changed {
		t.Fatal(changed, err)
	}
	commands := strings.Join(stub.Commands(), "\n")
	if !strings.Contains(commands, "kickstart") || strings.Contains(commands, "bootout") || strings.Contains(commands, " -k ") {
		t.Fatal(commands)
	}
	state, err := m.MenuBarStatus(context.Background())
	if err != nil || state.PID == 0 {
		t.Fatal(state, err)
	}
}
func TestBundleBinaryCompatibility(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "cuejack")
	if got, ok := BundleBinary(old); got != old || ok {
		t.Fatal(got, ok)
	}
	bundle := filepath.Join(root, "Cuejack.app", "Contents", "MacOS", "cuejack")
	if err := os.MkdirAll(filepath.Dir(bundle), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundle, []byte("fake"), 0700); err != nil {
		t.Fatal(err)
	}
	if got, ok := BundleBinary(old); got != bundle || !ok {
		t.Fatal(got, ok)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(bundle, link); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := BundleBinary(link); got != canonical || !ok {
		t.Fatal(got, ok)
	}
}

func TestMenuBarUnitPreservesEscapedPaths(t *testing.T) {
	home := "/tmp/" + Label + "&owner"
	m, _ := New("darwin", home, "", 501)
	u := Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	data := m.RenderMenuBar(u)
	args := plistArgs(data)
	if len(args) != 5 || args[0] != u.Binary || args[2] != u.StateDir || args[3] != "menubar" || args[4] != "--wait-for-instance" {
		t.Fatal(args)
	}
	if !strings.Contains(string(data), "&amp;owner/state/menubar.log") || strings.Contains(string(data), "&amp;owner/state/daemon.log") {
		t.Fatal(string(data))
	}
}

// A menu bar opened by hand gives way only to the job of its program and
// state that launchd has loaded and that keeps running.
func TestRunMenuBarIsTheRunningJob(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	old := menuBarSettle
	t.Cleanup(func() { menuBarSettle = old })
	menuBarSettle = 0
	home := t.TempDir()
	m, _ := New("darwin", home, "", 501)
	u := Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	state := os.Getenv("STUB_STATE")
	pid, loaded := filepath.Join(state, "menubar-pid"), filepath.Join(state, "menubar-loaded")
	check := func(name string, u Unit, want bool, command string) {
		t.Helper()
		stub.Commands()
		got := m.RunMenuBar(t.Context(), u.Binary, u.StateDir)
		cmds := strings.Join(stub.Commands(), "\n")
		if got != want || command != "" && !strings.Contains(cmds, command) || command == "" && (strings.Contains(cmds, "kickstart") || strings.Contains(cmds, "bootstrap")) || strings.Contains(cmds, "enable") {
			t.Fatalf("%s: %t, want %t\n%s", name, got, want, cmds)
		}
	}
	remove := func(path string) {
		t.Helper()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	check("no job", u, false, "")
	if _, err := m.InstallMenuBar(t.Context(), u, false); err != nil {
		t.Fatal(err)
	}
	check("the job runs", u, true, "")
	remove(pid)
	check("the job ended when it found this menu bar", u, true, "kickstart gui/501/"+MenuBarLabel)
	remove(pid)
	stub.Fail("kickstart")
	check("launchd refuses", u, false, "kickstart")
	stub.Fail("")
	remove(loaded)
	check("opened before launchd loaded the job", u, true, "bootstrap gui/501 "+m.MenuBarPath())
	remove(loaded)
	stub.Fail("bootstrap")
	check("a disabled job", u, false, "bootstrap")
	stub.Fail("")
	// launchctl does not answer: the menu bar runs by itself.
	stubbed := os.Getenv("PATH")
	hang := t.TempDir()
	if err := os.WriteFile(filepath.Join(hang, "launchctl"), []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", hang+string(os.PathListSeparator)+stubbed)
	bound := menuBarLook
	menuBarLook = 300 * time.Millisecond
	begin := time.Now()
	check("launchctl hangs", u, false, "")
	if d := time.Since(begin); d > 10*time.Second {
		t.Fatalf("the look took %s", d)
	}
	menuBarLook = bound
	t.Setenv("PATH", stubbed)
	other := u
	other.StateDir = filepath.Join(home, "other")
	check("another state", other, false, "")
	other = u
	other.Binary = "/different/app"
	check("another program", other, false, "")
	// The file on disk is right, but launchd has another program loaded.
	if err := os.WriteFile(loaded, m.RenderMenuBar(other), 0o600); err != nil {
		t.Fatal(err)
	}
	check("another program is loaded", u, false, "")
	// The job starts and ends at once: a menu bar of an earlier build runs.
	if err := os.WriteFile(loaded, m.RenderMenuBar(u), 0o600); err != nil {
		t.Fatal(err)
	}
	remove(pid)
	// endsAfter ends the job when launchctl has answered its nth print.
	endsAfter := func(n int) {
		t.Helper()
		bin := t.TempDir()
		script := "#!/bin/sh\nPATH='" + stubbed + "'\nlaunchctl \"$@\"; code=$?\n" +
			"[ \"$1\" = print ] && echo >> '" + bin + "/prints' && [ $(wc -l < '" + bin + "/prints') -eq " + strconv.Itoa(n) + " ] && rm -f '" + pid + "'\nexit $code\n"
		if err := os.WriteFile(filepath.Join(bin, "launchctl"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+stubbed)
	}
	// Print 1 is whether the job is loaded; the looks for its process follow.
	endsAfter(3)
	check("the job does not stay", u, false, "kickstart")
	// macOS's Quit & Reopen: the job is at its end at the first look.
	endsAfter(2)
	if err := os.WriteFile(pid, []byte("77"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub.Commands()
	if !m.RunMenuBar(t.Context(), u.Binary, u.StateDir) {
		t.Fatal("the job was at its end, and does not run again")
	}
	var verbs []string
	for _, c := range stub.Commands() {
		verbs = append(verbs, strings.Fields(c)[1])
	}
	if want := []string{"print", "print", "print", "kickstart", "print", "print"}; !slices.Equal(verbs, want) {
		t.Fatal(verbs)
	}
	// The bound ends each wait too.
	t.Setenv("PATH", stubbed)
	menuBarLook, menuBarSettle = 2*time.Second, 30*time.Second
	t.Cleanup(func() { menuBarLook = bound })
	for _, name := range []string{"a slow look at the job that runs", "a slow look at the job that was started"} {
		begin := time.Now()
		if m.RunMenuBar(t.Context(), u.Binary, u.StateDir) || time.Since(begin) > 15*time.Second {
			t.Fatal(name, time.Since(begin))
		}
		remove(pid)
	}
}
