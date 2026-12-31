package service

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// Untracked is an entry under a known repository's worktree directory that
// no workspace record names. It holds facts only: Cuejack never removes it
// and offers no command.
type Untracked = worktree.Leftover

// untracked scans the worktree directory of each repository that workspace
// records name for entries no record names: the parent of a path laid out
// as `<root>/<repository>/<name>`. A record from before that layout
// (`<root>/<context id>`) names its path but gives no
// directory to scan: its parent is the root, which holds repository
// directories, not workspaces. cut says why entries may be missing. A
// repository's base is its defaultBase; none is unknown.
func (s *Service) untracked(ctx context.Context) (_ []Untracked, cut string, _ error) {
	records, more, err := s.store.WorktreeRecords(ctx)
	if err != nil {
		return nil, "", err
	}
	if more {
		return nil, fmt.Sprintf("more than %d workspace records: the read cannot tell which entries are untracked", task.MaxWorktreeRecords), nil
	}
	var dirs []worktree.Dir
	at := map[string]int{}
	bases := map[string]string{}
	paths := make([]string, 0, len(records))
	for _, r := range records {
		paths = append(paths, r.Path)
		dir := filepath.Dir(r.Path)
		if filepath.Dir(dir) != filepath.Clean(r.Root) {
			continue
		}
		i, ok := at[dir]
		if !ok {
			i = len(dirs)
			at[dir] = i
			dirs = append(dirs, worktree.Dir{Dir: dir})
		}
		base, ok := bases[r.Repo]
		if !ok {
			if base, err = s.defaultBase(ctx, r.Repo); err != nil {
				return nil, "", err
			}
			bases[r.Repo] = base
		}
		if !hasRepo(dirs[i].Repos, r.Repo) {
			dirs[i].Repos = append(dirs[i].Repos, worktree.Repo{Repo: r.Repo, Base: base})
		}
	}
	scan := worktree.Leftovers(ctx, dirs, paths, worktree.MaxLeftovers)
	return scan.Entries, scan.Cut, nil
}

func hasRepo(list []worktree.Repo, repo string) bool {
	for _, r := range list {
		if r.Repo == repo {
			return true
		}
	}
	return false
}
