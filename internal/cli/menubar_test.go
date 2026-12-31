package cli

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/supervisor"
	"github.com/cuejack/cuejack/internal/testenv"
)

func TestMenuBarInstallHandoffMatchesActualJob(t *testing.T) {
	testenv.StubServiceManagers(t)
	home := t.TempDir()
	m, _ := supervisor.New("darwin", home, "", 501)
	u := supervisor.Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	if handoff, err := menuBarNeedsHandoff(context.Background(), m, u, os.Getpid()); err != nil || !handoff {
		t.Fatal(handoff, err)
	}
	if _, err := m.InstallMenuBar(context.Background(), u, false); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(os.Getenv("STUB_STATE"), "menubar-pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	if handoff, err := menuBarNeedsHandoff(context.Background(), m, u, os.Getpid()); err != nil || handoff {
		t.Fatal("no-op reinstall would quit its own launchd instance", handoff, err)
	}
	if err := os.WriteFile(m.MenuBarPath(), []byte("obsolete job"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := menuBarNeedsHandoff(context.Background(), m, u, os.Getpid()); err == nil {
		t.Fatal("replacement would boot out its own installer")
	}
	if err := os.Remove(pidPath); err != nil {
		t.Fatal(err)
	}
	if handoff, err := menuBarNeedsHandoff(context.Background(), m, u, os.Getpid()); err != nil || !handoff {
		t.Fatal("previously quit job needs takeover", handoff, err)
	}
}

func TestMenuBarServiceSnapshotReadsBothJobsWithoutEffects(t *testing.T) {
	for _, tc := range []struct {
		name                                                string
		daemon, menu, stopped, outdatedMenu, outdatedDaemon bool
		install, start                                      bool
	}{
		{name: "current", daemon: true, menu: true},
		{name: "missing", install: true},
		{name: "menu missing", daemon: true, install: true},
		{name: "daemon missing", menu: true, install: true},
		{name: "daemon stopped", daemon: true, menu: true, stopped: true, start: true},
		{name: "menu outdated", daemon: true, menu: true, outdatedMenu: true, install: true},
		{name: "daemon outdated", daemon: true, menu: true, outdatedDaemon: true, install: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testenv.StubServiceManagers(t)
			home := t.TempDir()
			m, err := supervisor.New("darwin", home, "", 501)
			if err != nil {
				t.Fatal(err)
			}
			u := supervisor.Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
			if err = os.MkdirAll(filepath.Dir(m.UnitPath()), 0700); err != nil {
				t.Fatal(err)
			}
			write := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.daemon {
				data := m.Render(u)
				if tc.outdatedDaemon {
					data = []byte("outdated daemon")
				}
				write(m.UnitPath(), data)
				write(filepath.Join(os.Getenv("STUB_STATE"), "loaded"), nil)
				if !tc.stopped {
					write(filepath.Join(os.Getenv("STUB_STATE"), "pid"), []byte("4242"))
				}
			}
			if tc.menu {
				data := m.RenderMenuBar(u)
				if tc.outdatedMenu {
					data = []byte("outdated menu")
				}
				write(m.MenuBarPath(), data)
				write(filepath.Join(os.Getenv("STUB_STATE"), "menubar-loaded"), nil)
				write(filepath.Join(os.Getenv("STUB_STATE"), "menubar-pid"), []byte("4343"))
			}
			snapshot, err := menuBarServiceSnapshot(context.Background(), m, u)
			if err != nil {
				t.Fatal(err)
			}
			controls := snapshot.Controls()
			if controls.Install != tc.install || controls.Start != tc.start || snapshot.Daemon.Installed != tc.daemon || snapshot.MenuBar.Installed != tc.menu {
				t.Fatalf("%+v %+v", snapshot, controls)
			}
			raw, err := os.ReadFile(os.Getenv("STUB_LOG"))
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if !strings.HasPrefix(line, "launchctl print ") {
					t.Fatalf("status caused an effect: %s", line)
				}
			}
		})
	}
}

func TestMenuBarServiceSnapshotReadErrorIsNotAbsence(t *testing.T) {
	testenv.StubServiceManagers(t)
	home := t.TempDir()
	m, _ := supervisor.New("darwin", home, "", 501)
	u := supervisor.Unit{Binary: filepath.Join(home, "Cuejack.app", "Contents", "MacOS", "cuejack"), Home: home, StateDir: filepath.Join(home, "state"), Path: "/fake"}
	if err := os.MkdirAll(filepath.Dir(m.UnitPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), m.Render(u), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_FAIL", "print")
	if _, err := menuBarServiceSnapshot(context.Background(), m, u); err == nil {
		t.Fatal("manager read failure became absence")
	}
}
