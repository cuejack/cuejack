package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"sync"

	"github.com/cuejack/cuejack/integrations/skill"
	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/harness/skills"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
)

// partAdapters names the adapter set in Settings and in the daemon's updates.
const partAdapters = "adapters"

// part is one set of files that are Cuejack's own, replaced as a whole. refresh
// brings it to this build and returns what it was: absent, current or updated.
type part struct {
	id, name, command string
	refresh           func(ctx context.Context) (string, error)
}

func (e *env) parts() []part {
	var out []part
	for _, it := range integration.All(e.plugins) {
		if own, ok := it.(integration.OwnFiles); ok {
			out = append(out, part{it.Name(), it.Integration().Title + " plugin", "cuejack integrate " + it.Name(), func(context.Context) (string, error) {
				return own.RefreshFiles(e.integrationEnv(it.Name(), nil))
			}})
		}
	}
	return append(out, part{"skill", "Skill", "cuejack setup", func(context.Context) (string, error) {
		dir, err := skills.Dir("")
		if err != nil {
			return "", err
		}
		return skills.Refresh(dir)
	}}, part{partAdapters, "Adapters", "cuejack adapter upgrade", e.refreshAdapters})
}

func (e *env) refreshAdapters(ctx context.Context) (string, error) {
	store, err := adapterStore()
	if err != nil {
		return "", err
	}
	set := adapters.Build()
	switch current, err := store.Current(); {
	case err != nil:
		return "", err
	case current == "":
		return skill.Absent, nil
	case current == set.ID:
		return skill.Current, nil
	}
	npm, _ := exec.LookPath("npm")
	r, err := adapters.Upgrade{Store: store, Set: set, NPM: npm, Unasked: true, Verify: func(ctx context.Context, dir string) error {
		// Only the set's own; discovery starts them, within its bound.
		var clis []adapters.CLI
		for _, h := range set.Harnesses {
			bin, _ := exec.LookPath(h.Command)
			clis = append(clis, adapters.CLI{Provider: h.Provider, Binary: bin})
		}
		return verifySet(e.plugins, set, clis)(ctx, dir)
	}}.Run(ctx)
	if err == nil && !r.Switched { // another upgrade was first
		return skill.Current, nil
	}
	return integration.Updated, err
}

// followParts brings each part to this build once the daemon serves, with one try
// for each start. updates is what became of them; wait ends when the work has.
func (e *env) followParts(ctx context.Context) (updates func() *service.PartUpdates, wait func()) {
	var mu sync.Mutex
	parts, done := e.parts(), make(chan struct{})
	now := service.PartUpdates{Parts: map[string]service.PartUpdate{}}
	set := func(id string, u service.PartUpdate) {
		mu.Lock()
		defer mu.Unlock()
		now.Parts[id] = u
		now.Done = len(now.Parts) == len(parts) && u.State != "updating"
	}
	go func() {
		defer close(done)
		for _, err := e.loadedProfiles(ctx, ""); err != nil; _, err = e.loadedProfiles(ctx, "") {
			if ctx.Err() != nil {
				return
			}
		}
		for _, p := range parts {
			set(p.id, service.PartUpdate{State: "updating"})
			state, err := p.refresh(ctx)
			switch {
			case errors.Is(err, adapters.ErrPinned), errors.Is(err, skills.ErrChanged):
				set(p.id, service.PartUpdate{State: "left", Reason: err.Error()})
				fmt.Fprintf(e.stderr, "%s: left as it is: %v. To replace it: %s\n", p.name, err, p.command)
			case err != nil:
				// The reason can hold a CLI's own words, so the log does not get it.
				set(p.id, service.PartUpdate{State: "failed", Reason: host.OneLine("The update failed: "+err.Error(), 1000)})
				fmt.Fprintf(e.stderr, "%s: not updated. To try again and see the reason: %s\n", p.name, p.command)
			default:
				set(p.id, service.PartUpdate{State: state})
				if state == integration.Updated {
					fmt.Fprintf(e.stderr, "%s: updated\n", p.name)
				}
			}
		}
	}()
	return func() *service.PartUpdates {
		mu.Lock()
		defer mu.Unlock()
		return &service.PartUpdates{Done: now.Done, Parts: maps.Clone(now.Parts)}
	}, func() { <-done }
}
