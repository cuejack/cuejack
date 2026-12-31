package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/menubar/appkit"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/supervisor"
)

func init() { register(command{"menubar", "", "Open the macOS menu bar (owner socket)", runMenuBar}) }
func runMenuBar(ctx context.Context, e *env, args []string) error {
	f := e.flags("menubar", unscoped)
	wait := f.Bool("wait-for-instance", false, "wait for an explicit menu bar installation handoff (launchd)")
	if err := f.parse(args); err != nil {
		return err
	}
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("cuejack menubar is not available on Linux; use the CLI")
	}
	e.resident = true
	// Opened by hand: the installed job is the menu bar, so an install's
	// restart reaches it. This process gives way only once the job runs.
	if !*wait {
		if bin, err := os.Executable(); err == nil {
			bin, _ = filepath.EvalSymlinks(bin)
			if m, err := e.manager(); err == nil && m.RunMenuBar(ctx, bin, e.dir) {
				return nil
			}
		}
	}
	instance, err := menubar.AcquireInstance(ctx, e.dir, *wait)
	if errors.Is(err, menubar.ErrInstanceRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	defer instance.Close()
	// Under launchd stdout and stderr are <state>/menubar.log: it rotates
	// as daemon.log does, at start and when a play line finds it over the
	// limit. The play lines are written off the event loop, with their
	// time; a failed rotation is one fixed line without a path.
	rotating := &supervisor.RotatingLog{Dir: e.dir, Name: "menubar.log", Prefix: "menubar: ", W: os.Stderr}
	rotating.Check()
	playLog := menubar.NewLineLog(rotating, menubar.LineLogQueue, time.Now)
	defer playLog.Close(time.Second)
	client := local.NewClient(e.dir, service.Owner)
	defer client.Close()
	controller := &menubar.Controller{Client: client, Themes: menubar.ThemeStore{Dir: e.dir}, Plugins: e.plugins, Version: e.version, Model: menubar.Model{Loading: true, Icon: "idle", Version: e.version, Needs: []ownerview.Need{}}}
	if configs, err := e.mcpClientConfigs(); err == nil {
		controller.Model.MCP = menubar.MCPSection{Note: mcp.ClientNote(e.plugins), Clients: configs}
		// The same binary for a command to copy: it runs without a link on PATH.
		command, state, _ := e.mcpServer()
		if command = shellWord(command); state != "" {
			command += " --state-dir " + shellWord(state)
		}
		controller.Model.MCP.Command = command
	}
	// job is the menu bar job's facts for an install that may replace this process.
	job := func(ctx context.Context) (m supervisor.Manager, u supervisor.Unit, handoff bool, err error) {
		if m, err = e.manager(); err != nil {
			return
		}
		if u, err = e.unit(); err != nil {
			return
		}
		handoff, err = menuBarNeedsHandoff(ctx, m, u, os.Getpid())
		return
	}
	controller.InstallPlan = func(ctx context.Context) (string, error) {
		m, u, needs, err := job(ctx)
		if err != nil {
			return "", err
		}
		controller.QuitAfterInstall = needs
		handoff := "The running menu bar keeps running."
		if controller.QuitAfterInstall {
			handoff = "The running menu bar exits after success; launchd takes over."
		}
		return fmt.Sprintf("Binary: %s\nState: %s\nDaemon unit: %s\nMenu bar unit (bundled installs): %s\n%s\nExisting services for another binary or state are refused.\nRun: cuejack --state-dir %s service install", u.Binary, u.StateDir, m.UnitPath(), m.MenuBarPath(), handoff, e.dir), nil
	}
	if *wait { // the job: launchd starts what stands at its path
		var replaced atomic.Bool
		controller.Replaced = replaced.Load
		go func() {
			any := func(context.Context) bool { return true }
			replaced.Store(follow(ctx, os.Args[0], e.version, any, func(string) {}) != "")
		}()
	}
	controller.Log = playLog
	controller.CancelHandoff = instance.CancelHandoff
	quiet := e.withOutput(io.Discard)
	controller.Connect = quiet.connect
	controller.FirstStart = quiet.firstStart(func(ctx context.Context, left func() bool) (bool, error) {
		m, u, handoff, err := job(ctx)
		if err != nil {
			return false, err
		}
		return handoff, e.takeOver(ctx, instance, handoff, left, func() error {
			_, err := m.InstallMenuBar(ctx, u, false)
			return err
		})
	})
	controller.Service = func(ctx context.Context, verb string) error {
		// These are the exact same commands, including unmanaged-daemon and
		// profile preflight checks. The UI never runs an arbitrary command.
		switch verb {
		case "install":
			_, _, handoff, err := job(ctx)
			if err != nil {
				return err
			}
			if handoff != controller.QuitAfterInstall {
				return fmt.Errorf("the menu bar job changed; review the install again")
			}
			return e.takeOver(ctx, instance, handoff, nil, func() error { return serviceInstall(ctx, e, nil) })
		case "start":
			return serviceStart(ctx, e, nil)
		case "restart":
			return serviceRestart(ctx, e, nil)
		}
		return fmt.Errorf("unknown service action")
	}
	controller.ServiceStatus = func(ctx context.Context) (menubar.ServiceSnapshot, error) {
		m, err := e.manager()
		if err != nil {
			return menubar.ServiceSnapshot{}, err
		}
		u, err := e.unit()
		if err != nil {
			return menubar.ServiceSnapshot{}, err
		}
		return menuBarServiceSnapshot(ctx, m, u)
	}

	return appkit.Run(ctx, controller)
}

// takeOver runs install, with handoff as i's hand-over to the menu bar that it
// starts. With left, a setup's, that one opens the permissions, unless the owner left.
func (e *env) takeOver(ctx context.Context, i *menubar.Instance, handoff bool, left func() bool, install func() error) error {
	if !handoff {
		return install()
	}
	if err := i.BeginHandoff(); err != nil {
		return err
	}
	err := install()
	if err == nil && left != nil {
		if err = atomicfile.Write(e.handOverFile(), nil, 0o600); errors.Is(err, atomicfile.ErrNotDurable) {
			err = nil
		}
		// First the file, then this look: a Later before it shows here, and one after it
		// ends the file itself.
		if err == nil && left() {
			err = e.endHandOver()
		}
	}
	if err == nil {
		err = i.CommitHandoff(ctx)
	}
	if err != nil {
		if left != nil {
			os.Remove(e.handOverFile())
		}
		i.CancelHandoff()
	}
	return err
}

// A current launchd instance must not quit on a no-op reinstall: successful
// exit suppresses its restart. Replacing its own loaded job must use the CLI,
// which survives launchd bootout and can finish bootstrapping the new job.
func menuBarNeedsHandoff(ctx context.Context, m supervisor.Manager, u supervisor.Unit, pid int) (bool, error) {
	if _, bundled := supervisor.BundleBinary(u.Binary); !bundled {
		return false, nil
	}
	s, err := m.MenuBarStatus(ctx)
	if err != nil {
		return false, err
	}
	if s.Loaded && s.PID == pid {
		data, err := os.ReadFile(m.MenuBarPath())
		if err != nil {
			return false, err
		}
		if !bytes.Equal(data, m.RenderMenuBar(u)) {
			return false, fmt.Errorf("the running menu bar job needs replacement; run cuejack service install from the CLI")
		}
		return false, nil
	}
	return true, nil
}

// Use the manager's typed state and the same unit comparisons as installation.
func menuBarServiceSnapshot(ctx context.Context, m supervisor.Manager, u supervisor.Unit) (menubar.ServiceSnapshot, error) {
	s, err := m.Status(ctx)
	if err != nil {
		return menubar.ServiceSnapshot{}, err
	}
	ms, err := m.MenuBarStatus(ctx)
	if err != nil {
		return menubar.ServiceSnapshot{}, err
	}
	view := menubar.ServiceSnapshot{
		Summary: fmt.Sprintf("%s · %s", s.Service, loadedText(s.Loaded, s.PID)),
		Daemon:  menubar.JobState{Installed: s.Installed, Running: s.Loaded && s.PID > 0},
		MenuBar: menubar.JobState{Installed: ms.Installed, Running: ms.Loaded && ms.PID > 0},
	}
	if s.Installed {
		data, err := os.ReadFile(s.Unit)
		if err != nil {
			return menubar.ServiceSnapshot{}, err
		}
		view.Daemon.Current, _ = m.Current(data, u)
	}
	if ms.Installed {
		data, err := os.ReadFile(ms.Unit)
		if err != nil {
			return menubar.ServiceSnapshot{}, err
		}
		view.MenuBar.Current = bytes.Equal(data, m.RenderMenuBar(u))
	}
	return view, nil
}
