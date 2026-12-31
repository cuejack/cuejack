package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestSetupRemove(t *testing.T) {
	stub := testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	path := os.Getenv("PATH")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+path)
	dir := privateDir(t)
	config := codex.ConfigPath(os.Getenv("CODEX_HOME"))
	own := "model = \"mine\"\n"
	if err := os.WriteFile(config, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dir, "profiles.json")
	if err := os.WriteFile(keep, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"integrate", "claude"}, {"integrate", "codex"}, {"service", "install"}} {
		if out, _, err := run(dir, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	m, err := (&env{plugins: harnesses}).manager()
	if err != nil {
		t.Fatal(err)
	}
	// What is of another state directory, or cannot be read, stays and is named.
	other := t.TempDir()
	stays := func(why, parts string, words ...string) {
		t.Helper()
		before, _ := os.ReadFile(config)
		unit, _ := os.ReadFile(m.UnitPath())
		out, _, err := run(other, "setup", "--remove")
		if err == nil || !strings.Contains(err.Error(), parts) {
			t.Fatalf("%s: %v\n%s", why, err, out)
		}
		for _, word := range words {
			if !strings.Contains(out, word) {
				t.Fatalf("%s: no %q:\n%s", why, word, out)
			}
		}
		after, _ := os.ReadFile(config)
		if now, _ := os.ReadFile(m.UnitPath()); !bytes.Equal(before, after) || !bytes.Equal(unit, now) || len(now) == 0 {
			t.Fatalf("%s: something was removed:\n%s", why, out)
		}
	}
	stays("another state directory", "not removed: Codex, Claude Code, Service", "--state-dir "+dir+" setup --remove", "is not of the state directory "+other)
	// Another field that has the directory's name is not its --state-dir.
	home := os.Getenv("CODEX_HOME")
	if _, _, err := run(home, "integrate", "codex", "--remove"); err == nil || !strings.Contains(err.Error(), "is not of the state directory "+home) {
		t.Fatalf("the Codex home as the state directory: %v", err)
	}
	unit, err := os.ReadFile(m.UnitPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	stays("a unit that cannot be read", "Service", "runs no cuejack command")
	if err := os.WriteFile(m.UnitPath(), unit, 0o600); err != nil {
		t.Fatal(err)
	}
	// The guide of a first start ends with the setup that it was for.
	guide := &env{dir: dir}
	if err := os.WriteFile(guide.handOverFile(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A part that fails is named, and the others go on.
	claude := filepath.Join(fakes, "claude")
	good, _ := os.ReadFile(claude)
	bad := strings.Replace(string(good), "plugin\\ marketplace\\ remove*) ", "plugin\\ marketplace\\ remove*) echo broken >&2; exit 1; ", 1)
	if err := os.WriteFile(claude, []byte(bad), 0o755); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(dir, "setup", "--remove")
	if err == nil || !strings.Contains(err.Error(), "not removed: Claude Code;") || !strings.Contains(out, "broken") {
		t.Fatalf("a failed part: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(config); !strings.HasPrefix(string(b), own) || strings.Contains(string(b), "cuejack") {
		t.Fatalf("Codex's configuration:\n%s", b)
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("the unit is still there")
	}
	if guide.handedOver() {
		t.Fatal("the next setup would show this one's guide")
	}
	if err := os.WriteFile(guide.handOverFile(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run(dir, "service", "uninstall"); err != nil || !guide.handedOver() {
		t.Fatalf("service uninstall is no Done: %v\n%s", err, out)
	}
	if err := os.WriteFile(claude, good, 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a repeat is harmless
		if out, _, err = run(dir, "setup", "--remove"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(fakes, "installed")); !os.IsNotExist(err) {
		t.Fatal("the plugin is still installed")
	}
	if guide.handedOver() {
		t.Fatal("the guide stays where no job is installed")
	}
	if _, err := os.Stat(keep); err != nil || !strings.Contains(out, "Kept: "+dir) || !strings.Contains(out, "Look through "+dir) {
		t.Fatalf("the data: %v\n%s", err, out)
	}
	// No claude here: nothing of it to remove, and no failure.
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakes+":"+filepath.Dir(stubPath(t, "launchctl", "systemctl"))+":/usr/bin:/bin")
	if out, _, err = run(dir, "setup", "--remove"); err != nil || !strings.Contains(out, "nothing found to remove") {
		t.Fatalf("without claude: %v\n%s", err, out)
	}
	stub.Commands()
	// Codex without a home, as for a person who has Claude Code only.
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "none"))
	if out, _, err = run(dir, "setup", "--remove"); err != nil || !strings.Contains(out, "there is no ") {
		t.Fatalf("without codex: %v\n%s", err, out)
	}
}

// What a look on the disk finds is named, and no command that deletes stands
// there, whatever it finds. The ledger is not opened.
func TestSetupRemoveNamesWhatItFinds(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := t.TempDir()
	ledger := filepath.Join(dir, "tasks.db")
	if err := os.WriteFile(ledger, []byte("of any build"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "worktrees", "repo", "plain"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A host that cannot be read counts as one that runs.
	if err := os.MkdirAll(filepath.Join(dir, "hosts", "ses_1", "host.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(os.Getenv("HOME"), ".local", "bin", "cuejack")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/Applications/none", link); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(dir, "setup", "--remove")
	if err != nil || strings.Contains(out, "rm ") {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"Kept: " + link, "Look through " + dir + " before you delete it.", filepath.Join("repo", "plain") + ": git cannot read it", "\n   ses_1\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q:\n%s", want, out)
		}
	}
	if b, _ := os.ReadFile(ledger); string(b) != "of any build" {
		t.Fatal("the ledger changed")
	}
}

// Homebrew moves the folder away after a success, so a daemon that no service
// started, and that still serves it, is a failure.
func TestSetupRemoveRefusesWhileADaemonRuns(t *testing.T) {
	testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := privateDir(t)
	lock, err := local.LockState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(dir, "setup", "--remove"); err == nil || err.Error() != "a Cuejack daemon still runs for "+dir+", for example in a terminal; stop it and run this again" {
		t.Fatalf("while a daemon runs: %v", err)
	}
	lock.Close()
	if out, _, err := run(dir, "setup", "--remove"); err != nil {
		t.Fatalf("after its end: %v\n%s", err, out)
	}
}

// stubPath is the first of names on PATH.
func stubPath(t *testing.T, names ...string) string {
	t.Helper()
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Fatal("no stub")
	return ""
}
