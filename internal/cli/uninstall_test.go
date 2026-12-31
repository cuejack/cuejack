package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// brew is a Homebrew prefix in a temporary folder, with the cask or the formula
// installed.
type brew struct {
	t                    *testing.T
	prefix, folder, path string
}

func installBrew(t *testing.T, formula bool) *brew {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &brew{t: t, prefix: filepath.Join(root, "brew")}
	if formula {
		b.folder = filepath.Join(b.prefix, "Cellar", "cuejack")
		b.path = filepath.Join(b.prefix, "opt", "cuejack", "bin", "cuejack")
	} else {
		b.folder = filepath.Join(b.prefix, "Caskroom", "cuejack")
		b.path = filepath.Join(root, "Applications", "Cuejack.app", "Contents", "MacOS", "cuejack")
		old := caskrooms
		caskrooms = []string{filepath.Join(root, "none"), filepath.Dir(b.folder)}
		t.Cleanup(func() { caskrooms = old })
	}
	b.put("v1")
	return b
}

func (b *brew) must(err error) {
	b.t.Helper()
	if err != nil {
		b.t.Fatal(err)
	}
}

// put installs version beside what Homebrew's folder has.
func (b *brew) put(version string) {
	b.t.Helper()
	program, link, to := b.path, filepath.Join(b.folder, version, "Cuejack.app"), filepath.Join(b.path, "..", "..", "..")
	if filepath.Base(filepath.Dir(b.folder)) == "Cellar" {
		to = filepath.Join(b.folder, version)
		program, link = filepath.Join(to, "bin", "cuejack"), filepath.Join(b.prefix, "opt", "cuejack")
	}
	b.must(os.MkdirAll(filepath.Dir(link), 0o755))
	b.must(os.MkdirAll(filepath.Dir(program), 0o755))
	b.must(os.WriteFile(program, []byte(version), 0o755))
	_ = os.Remove(link)
	b.must(os.Symlink(to, link))
}

func (b *brew) removeApp()    { b.must(os.RemoveAll(filepath.Join(b.path, "..", "..", ".."))) }
func (b *brew) removeFolder() { b.must(os.RemoveAll(b.folder)) }

func TestUninstalled(t *testing.T) {
	for _, c := range []struct {
		name    string
		formula bool
		run     func(b *brew) // what happens; the count starts at its end
		counts  bool          // Homebrew has removed the program, 2 minutes after run
	}{
		{"uninstall", false, func(b *brew) { b.removeApp(); b.removeFolder() }, true},
		{"uninstall of the formula", true, func(b *brew) { b.removeFolder() }, true},
		{"the app in the Trash", false, func(b *brew) { b.removeApp() }, false},
		{"the app in the Trash, then uninstall", false, func(b *brew) { b.removeApp(); time.Sleep(time.Hour); b.removeFolder() }, true},
		{"an upgrade that waits", false, func(b *brew) { b.removeApp(); time.Sleep(time.Hour); b.put("v2") }, false},
		{"upgrade, then uninstall", false, func(b *brew) {
			b.removeApp()
			b.put("v2")
			b.must(os.RemoveAll(filepath.Join(b.folder, "v1")))
			time.Sleep(time.Minute)
			b.removeApp()
			b.removeFolder()
		}, true},
		{"a reinstall of 90 s", false, func(b *brew) { b.removeApp(); b.removeFolder(); time.Sleep(90 * time.Second); b.put("v1") }, false},
		{"Homebrew's folder comes back", false, func(b *brew) {
			b.removeApp()
			b.removeFolder()
			time.Sleep(90 * time.Second)
			b.must(os.MkdirAll(b.folder, 0o755))
			time.Sleep(20 * time.Second)
			b.removeFolder()
		}, true},
		{"only Homebrew's folder", false, func(b *brew) { b.removeFolder() }, false},
		{"an app that Homebrew does not own", false, func(b *brew) {
			b.removeFolder()
			b.must(os.MkdirAll(filepath.Join(b.folder, "v1", "Cuejack.app"), 0o755)) // another app
			time.Sleep(time.Minute)
			b.removeApp()
			b.removeFolder()
		}, false},
		{"a source build below a folder named Cellar", true, func(b *brew) {
			b.must(os.Remove(filepath.Join(b.prefix, "opt", "cuejack")))
			b.must(os.Rename(b.folder, filepath.Join(b.prefix, "Cellar", "projects")))
			b.must(os.Symlink(filepath.Join(b.prefix, "Cellar", "projects", "v1"), filepath.Join(b.prefix, "opt", "cuejack")))
			time.Sleep(time.Minute)
			b.must(os.RemoveAll(filepath.Join(b.prefix, "Cellar", "projects")))
		}, false},
		{"the prefix is not there", false, func(b *brew) { b.removeApp(); b.must(os.Rename(b.prefix, b.prefix+"-away")) }, false},
		{"the prefix cannot be read", false, func(b *brew) {
			b.removeApp()
			b.must(os.Chmod(b.prefix, 0))
			b.t.Cleanup(func() { _ = os.Chmod(b.prefix, 0o755) })
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "the prefix cannot be read" && os.Getuid() == 0 {
				t.Skip("root reads all")
			}
			b := installBrew(t, c.formula)
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan string, 1)
				go func() { done <- uninstalled(ctx, b.path, "") }()
				time.Sleep(35 * time.Second)
				c.run(b)
				time.Sleep(2*time.Minute - time.Second)
				synctest.Wait()
				if len(done) > 0 {
					t.Fatal("it counted before 2 minutes")
				}
				time.Sleep(12 * time.Second)
				if !c.counts {
					time.Sleep(time.Hour)
				}
				synctest.Wait()
				if got := len(done) > 0; got != c.counts {
					t.Fatalf("removed by Homebrew: %v", got)
				}
				if c.counts {
					if got := <-done; got != b.folder {
						t.Fatalf("the folder is %q", got)
					}
				}
			})
		})
	}
}

// Homebrew takes the program between the look at it and the read of its owner: the
// last good answer stays.
func TestUninstalledDuringALook(t *testing.T) {
	b := installBrew(t, false)
	looks := 0
	folderOf = func(path string) string {
		if looks++; looks == 5 {
			b.removeApp()
			b.removeFolder()
		}
		return homebrewFolder(path)
	}
	t.Cleanup(func() { folderOf = homebrewFolder })
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		if got := uninstalled(ctx, b.path, ""); got != b.folder {
			t.Fatalf("the folder is %q", got)
		}
	})
}

// The daemon outlives its program's file. When Homebrew has removed it, the daemon
// takes out the integrations and its own service, last, and ends without a failure.
// One part fails: it stays, and the log names it, without the CLI's words, before
// the command that ends the daemon. So it does for Claude Code when its program,
// which alone knows its plugins, is gone too. No data goes.
func TestDaemonRemovesTheSetupAfterHomebrew(t *testing.T) {
	t.Run("a part fails", func(t *testing.T) { daemonRemoves(t, false, "not removed: Claude Code. ") })
	t.Run("a program is gone", func(t *testing.T) {
		daemonRemoves(t, true, "not checked, its program was not found: Claude Code. ")
	})
}

func daemonRemoves(t *testing.T, claudeGone bool, says string) {
	t.Helper()
	stub := testenv.StubServiceManagers(t)
	fakes, _ := setupFakes(t, "0.181.0")
	t.Setenv("PATH", fakes+":"+filepath.Dir(stubPath(t, "launchctl"))+":/usr/bin:/bin") // no other claude
	b := installBrew(t, true)                                                           // the formula's folder is found in each prefix
	bin := t.TempDir()
	// A login shell that keeps this PATH, so the stubs stay first.
	shell := filepath.Join(bin, "sh")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexec /bin/sh -c \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	freshPath(t, filepath.Join(dir, "tasks.db"))
	for _, args := range [][]string{{"integrate", "claude"}, {"integrate", "codex"}, {"service", "install"}} {
		if out, _, err := run(dir, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	claude := filepath.Join(fakes, "claude")
	good, _ := os.ReadFile(claude)
	bad := strings.Replace(string(good), "plugin\\ marketplace\\ remove*) ", "plugin\\ marketplace\\ remove*) echo SECRET >&2; exit 1; ", 1)
	if err := os.WriteFile(claude, []byte(bad), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := b.path
	if out, err := exec.Command("cp", self, path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	log := filepath.Join(bin, "log")
	logFile, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	// The service manager's last command shows what the log has by then.
	for _, name := range []string{"launchctl", "systemctl"} {
		stub := stubPath(t, name)
		text, _ := os.ReadFile(stub)
		text = []byte(strings.Replace(string(text), "#!/bin/sh\n", "#!/bin/sh\ncase \"$*\" in *bootout*|*disable*) cp '"+log+"' '"+log+".then' ;; esac\n", 1))
		if err := os.WriteFile(stub, text, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	args, _ := json.Marshal([]string{"--state-dir", dir, "daemon", "serve"})
	daemon := exec.Command(path)
	daemon.Env = append(os.Environ(), roleEnv+"=cli", "CUEJACK_CLI_TEST_ARGS="+string(args), "CUEJACK_SERVICE=1", "SHELL="+shell)
	daemon.Stderr = logFile
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- daemon.Wait() }()
	t.Cleanup(func() { _ = daemon.Process.Kill() })
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	testenv.Eventually(t, "the daemon answers", 30*time.Second, func() bool { _, err := c.Health(t.Context()); return err == nil })
	stub.Commands()
	if claudeGone {
		b.must(os.Remove(claude))
		if path, err := exec.LookPath("claude"); err == nil {
			t.Fatalf("there is still %s", path)
		}
	}
	b.removeFolder()
	select {
	case err = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the daemon did not end")
	}
	text, _ := os.ReadFile(log)
	then, _ := os.ReadFile(log + ".then")
	if err != nil || !strings.Contains(string(then), "Homebrew removed "+path) || !strings.Contains(string(then), says) || strings.Contains(string(text), "SECRET") {
		t.Fatalf("the daemon ended with %v:\n%s\nbefore the last command:\n%s", err, text, then)
	}
	if b, _ := os.ReadFile(codex.ConfigPath(os.Getenv("CODEX_HOME"))); strings.Contains(string(b), "cuejack") {
		t.Fatalf("Codex's configuration:\n%s", b)
	}
	m, err := (&env{plugins: harnesses}).manager()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.UnitPath()); !os.IsNotExist(err) {
		t.Fatal("the unit is still there")
	}
	last := map[string]string{"darwin": "launchctl bootout " + "gui/" + strconv.Itoa(os.Getuid()) + "/dev.cuejack.daemon", "linux": "systemctl --user disable cuejack.service"}[runtime.GOOS]
	if got := stub.Commands(); len(got) == 0 || got[len(got)-1] != last {
		t.Fatalf("the last command is not the end of its own service: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "tasks.db")); err != nil {
		t.Fatal(err)
	}
}
