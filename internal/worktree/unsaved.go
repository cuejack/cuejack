package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// unsavedTime bounds Unsaved; tests shorten it.
var unsavedTime = 2 * time.Minute

// Unsaved looks through root, a folder of worktrees (`<root>/<repository>/<name>`
// or `<root>/<name>`), and names each one with files that git does not keep or a
// HEAD that no branch holds, and each entry that git cannot read. It reads the
// disk alone. It is help for a person, never proof that nothing is lost. The
// last line says when it did not look at everything.
func Unsaved(ctx context.Context, root string) (out []string) {
	ctx, cancel := context.WithTimeout(ctx, unsavedTime)
	defer cancel()
	var look func(path string, deeper bool)
	look = func(path string, deeper bool) {
		if ctx.Err() != nil {
			return
		}
		if _, ok := checkoutGitDir(path); ok {
			if why := unsaved(ctx, path); why != "" && ctx.Err() == nil {
				out = append(out, path+": "+why)
			}
			return
		}
		entries, err := os.ReadDir(path)
		switch {
		case !deeper, err != nil && !errors.Is(err, fs.ErrNotExist):
			out = append(out, path+": git cannot read it")
		default:
			for _, e := range entries {
				look(filepath.Join(path, e.Name()), path == root)
			}
		}
	}
	look(root, true)
	if ctx.Err() != nil {
		out = append(out, "the look ended before it saw every folder")
	}
	return out
}

func unsaved(ctx context.Context, path string) string {
	status, err := git(ctx, quickTimeout, path, "status", "--porcelain", "--untracked-files=normal", "--ignored=traditional", "--ignore-submodules=none")
	if err != nil {
		return "git cannot read it"
	}
	var found []string
	changed, ignored := 0, 0
	for line := range strings.Lines(status) {
		if strings.HasPrefix(line, "!!") {
			ignored++
		} else {
			changed++
		}
	}
	if changed > 0 {
		found = append(found, fmt.Sprintf("%d changed or new", changed))
	}
	if ignored > 0 {
		found = append(found, fmt.Sprintf("%d that git ignores", ignored))
	}
	if ref, err := graph(ctx, path, "for-each-ref", "--count=1", "--contains", "HEAD", "refs/heads", "refs/remotes"); err != nil || ref == "" {
		found = append(found, "commits on no branch")
	}
	return strings.Join(found, ", ")
}
