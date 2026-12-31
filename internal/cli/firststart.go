package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/supervisor"
)

// cuejackNew says that no Cuejack was ever here: the ledger of the state directory
// and our unit files are each known to be absent. What cannot be read is not absent.
func (e *env) cuejackNew() bool {
	m, err := e.manager()
	return err == nil && !slices.ContainsFunc([]string{filepath.Join(e.dir, "tasks.db"), m.UnitPath(), m.MenuBarPath()}, func(p string) bool {
		_, err := os.Lstat(p)
		return !errors.Is(err, fs.ErrNotExist)
	})
}

// handOverFile says "show Permissions": the menu bar whose setup finished leaves it
// for the one that takes over, and it stays until the owner leaves the pages.
func (e *env) handOverFile() string { return filepath.Join(e.dir, "show-permissions") }

// handedOver reads the file and leaves it: a start is no leaving. It is never opened:
// all that it says is that it is there, a small regular file.
func (e *env) handedOver() bool {
	info, err := os.Lstat(e.handOverFile())
	return err == nil && info.Mode().IsRegular() && info.Size() < 64
}

// endHandOver is the owner's Done or Later.
func (e *env) endHandOver() error {
	if err := os.Remove(e.handOverFile()); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// firstStart is `cuejack setup` for the menu bar's first-start page. takeOver
// installs the menu bar's job, last, and reports whether that one takes over.
func (e *env) firstStart(takeOver func(ctx context.Context, left func() bool) (bool, error)) menubar.FirstStart {
	// The page runs one look or setup at a time, and a setup after its look.
	var found setupFound
	begun := false // a retry goes on over what the first try left
	return menubar.FirstStart{
		New: e.cuejackNew,
		Look: func(ctx context.Context, slow func(string)) (menubar.StartFacts, error) {
			// An app opened from the Finder has a bare PATH.
			envErr := serviceEnvironment(ctx, e.stdout, e.stderr)
			var err error
			if found, err = e.findSetup(ctx, slow); err != nil {
				return menubar.StartFacts{}, err
			}
			facts, err := e.startFacts(ctx, found)
			if envErr != nil {
				facts.Warning = "Your login shell did not give its settings, so an installed agent can be missing here: " + envErr.Error()
			}
			return facts, err
		},
		Run: func(ctx context.Context, tell func(menubar.SetupStep), left func() bool) (handed bool, err error) {
			unlock, err := e.lockSetup(ctx, false)
			if err == nil {
				defer unlock()
			}
			if !begun && !errors.Is(err, adapters.ErrLocked) && !e.cuejackNew() {
				return false, menubar.ErrNotNew
			}
			if err != nil {
				return false, err
			}
			begun = true
			err = e.setup(ctx, found, tell, func(ctx context.Context) (err error) {
				handed, err = takeOver(ctx, left)
				return err
			})
			return handed && err == nil, err
		},
		Remaining: e.leftToOwner,
		Finished:  e.handedOver(),
		Leave:     e.endHandOver,
	}
}

// startFacts are the page's facts: the agents found, the steps the setup has
// for them, and the places it writes, each from what the install itself uses.
func (e *env) startFacts(ctx context.Context, found setupFound) (menubar.StartFacts, error) {
	f := menubar.StartFacts{Agents: []menubar.StartAgent{}}
	m, err := e.manager()
	if err != nil {
		return f, err
	}
	u, err := e.unit()
	if err != nil {
		return f, err
	}
	store, err := adapterStore()
	if err != nil {
		return f, err
	}
	f.Node = adapters.Version(found.node[0].Version)
	if missing := found.missingNode(); len(missing) > 0 {
		f.NodeMissing, f.Node = true, strings.Join(missing, " and ")+" not found"
	}
	// macOS runs an app that was not moved after its download from a copy that
	// goes away, so nothing may be installed from there.
	if strings.Contains(u.Binary, "/AppTranslocation/") {
		f.Place = "Move Cuejack to the Applications folder, then open it again."
	}
	home, _ := os.UserHomeDir()
	change := func(path, what string) {
		if rel, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok && home != "" {
			path = "~/" + rel
		}
		f.Changes = append(f.Changes, menubar.StartChange{Path: path, What: what})
	}
	var connect []menubar.SetupStep
	for _, c := range found.clis {
		name := e.plugins.DisplayName(c.Provider)
		f.CanStart = append(f.CanStart, name)
		if c.Binary == "" {
			continue
		}
		a := menubar.StartAgent{Harness: c.Provider, Name: name, Version: adapters.Version(c.Version)}
		if (host.Profile{Provider: c.Provider, Path: c.Binary}).SaysSignedOut(ctx, e.plugins) {
			a.SignIn = e.plugins.SignIn(c.Provider).Command
		}
		f.Agents = append(f.Agents, a)
		connect = append(connect, menubar.SetupStep{ID: stepConnect + c.Provider, Title: "Connect " + name, Agent: c.Provider})
		if it, ok := integration.Get(e.plugins, c.Provider); ok {
			for _, use := range it.SetupUses() {
				change(use.Path, "the entry of Cuejack")
				if consent := it.Integration().Consent; consent != "" {
					change(use.Path, consent)
				}
			}
		}
	}
	if found.needsSet() {
		title, detail := "Download the adapters", "The first time takes a minute or two"
		if current, err := store.Current(); err == nil && current == found.set.ID {
			title, detail = "Check the adapters", ""
		}
		f.Steps = append(f.Steps, menubar.SetupStep{ID: stepAdapters, Title: title, Detail: detail})
		change(store.Dir, "the adapters")
	}
	f.Steps = append(f.Steps, menubar.SetupStep{ID: stepService, Title: "Start the background service", Detail: "macOS may show a notice"})
	f.Steps = append(f.Steps, connect...)
	change(e.dir, "your tasks")
	change(m.UnitPath(), "starts the service at login")
	if _, bundled := supervisor.BundleBinary(u.Binary); bundled {
		f.Steps = append(f.Steps, menubar.SetupStep{ID: stepMenuBar, Title: "Keep Cuejack in the menu bar"})
		change(m.MenuBarPath(), "opens Cuejack at login")
	}
	return f, nil
}
