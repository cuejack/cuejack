package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/supervisor"
	"github.com/cuejack/cuejack/internal/worktree"
)

// removeSetup is `cuejack setup --remove`: it takes the parts out, deletes no
// data, and says what stays and what it found there.
func (e *env) removeSetup(ctx context.Context) error {
	// Each integration finds its harness as setup did.
	_ = serviceEnvironment(ctx, e.stdout, e.stderr)
	left, err := e.removeParts(ctx, func(_, _ []string) {}, func(m supervisor.Manager) error { _, err := m.Uninstall(ctx); return err })
	if err != nil {
		return err
	}
	e.kept(ctx)
	if len(left) > 0 {
		return fmt.Errorf("not removed: %s; the reasons are above", strings.Join(left, ", "))
	}
	// Homebrew moves the folder away after a success.
	if running, err := local.Running(e.dir); err != nil {
		return fmt.Errorf("cannot tell whether a daemon still runs for %s: %w", e.dir, err)
	} else if running {
		return fmt.Errorf("a Cuejack daemon still runs for %s, for example in a terminal; stop it and run this again", e.dir)
	}
	return nil
}

// partMenuBar and partService name the two jobs among the parts.
const (
	partMenuBar = "Menu bar"
	partService = "Service"
)

// removeParts takes out each integration, then the menu bar job, then the
// service with the caller's way to stop it. What fails, and what is not of this
// state directory or cannot be read, stays and is in left; the others go on.
// last hears, before the service goes, what stays so far, and what could not be
// checked because the harness's program, which alone can say, was not found.
func (e *env) removeParts(ctx context.Context, last func(left, unchecked []string), service func(supervisor.Manager) error) (left []string, err error) {
	w := e.stdout
	m, err := e.manager()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(e.dir); err == nil {
		unlock, err := e.lockSetup(ctx, false)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	var unchecked []string
	part := func(name string, run func(*env) error) {
		fmt.Fprintln(w, name)
		if err := run(e.withOutput(indent(w))); err != nil {
			fmt.Fprintf(w, "   not removed: %v\n", err)
			left = append(left, name)
		}
	}
	for _, it := range integration.All(e.plugins) {
		part(it.Integration().Title, func(e *env) error {
			for _, use := range it.SetupUses() {
				if _, err := os.Stat(use.Path); errors.Is(err, fs.ErrNotExist) {
					fmt.Fprintf(e.stdout, "nothing to remove: there is no %s\n", use.Path)
					return nil
				}
			}
			// Nothing of it is here, or its CLI, which alone could say, is not.
			if in := it.SetupRead(ctx, e.integrationEnv(it.Name(), nil)); in.State == "absent" && in.Binary == "" && (in.Skill == "" || in.Skill == skill.Absent) {
				for _, f := range in.Facts[:min(1, len(in.Facts))] {
					fmt.Fprintf(e.stdout, "nothing found to remove (%s: %s)\n", f.Label, f.Value)
				}
				if in.NoProgram {
					unchecked = append(unchecked, it.Integration().Title)
				}
				return nil
			}
			return e.install(ctx, it, []string{"--remove"}, nil)
		})
	}
	unit := func(name string, read func() (supervisor.Unit, error), remove func(context.Context) error) {
		part(name, func(e *env) error {
			u, err := read()
			switch {
			case errors.Is(err, fs.ErrNotExist):
				fmt.Fprintln(e.stdout, "not installed")
				return nil
			case err != nil:
				return err
			case u.StateDir != e.dir:
				return fmt.Errorf("it runs for the state directory %s; remove it with cuejack --state-dir %s setup --remove", u.StateDir, shellWord(u.StateDir))
			}
			if err := remove(ctx); err != nil {
				return err
			}
			fmt.Fprintln(e.stdout, "stopped and removed")
			return nil
		})
	}
	unit(partMenuBar, m.InstalledMenuBar, m.UninstallMenuBar)
	// Its guide goes with it, else the next setup would show it.
	if !slices.Contains(left, partMenuBar) {
		if err := e.endHandOver(); err != nil {
			fmt.Fprintf(w, "   not removed: %v\n", err)
			left = append(left, partMenuBar)
		}
	}
	last(left, unchecked)
	unit(partService, m.Installed, func(context.Context) error { return service(m) })
	return left, nil
}

// kept names what stays on this computer, and what a look found in the state
// directory that can be nowhere else. The look is help, not proof: so no command
// that deletes stands here.
func (e *env) kept(ctx context.Context) {
	w := e.stdout
	keeps := func(path, what string) bool {
		_, err := os.Lstat(path)
		if there := !errors.Is(err, fs.ErrNotExist); !there {
			return false
		}
		fmt.Fprintf(w, "Kept: %s (%s)\n", path, what)
		return true
	}
	if store, err := adapterStore(); err == nil {
		keeps(filepath.Dir(store.Dir), "the adapters")
	}
	if home, err := os.UserHomeDir(); err == nil {
		keeps(filepath.Join(home, ".local", "bin", "cuejack"), "the command, or your link to it")
	}
	if !keeps(e.dir, "your tasks and files, and the sessions and worktrees of your executors") {
		return
	}
	fmt.Fprintf(w, "Look through %s before you delete it.\n", e.dir)
	list := func(head string, lines []string) {
		if len(lines) > 0 {
			fmt.Fprintf(w, "%s\n   %s\n", head, strings.Join(lines, "\n   "))
		}
	}
	list("These folders have files or commits that can be nowhere else:", worktree.Unsaved(ctx, filepath.Join(e.dir, "worktrees")))
	list("These executors are running, or could not be checked. One that runs can still write; a restart of the computer ends it:", e.runningHosts())
}

// runningHosts names each executor whose host runs, with its folder. One that
// cannot be read counts as one that runs.
func (e *env) runningHosts() (out []string) {
	hosts := filepath.Join(e.dir, "hosts")
	sessions, err := os.ReadDir(hosts)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return []string{hosts + " cannot be read"}
	}
	for _, s := range sessions {
		dir := filepath.Join(hosts, s.Name())
		if on, err := host.Running(dir); err != nil || on {
			spec, _ := host.ReadSpec(e.plugins, dir)
			out = append(out, strings.TrimSuffix(s.Name()+" in "+spec.Cwd, " in "))
		}
	}
	return out
}
