package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/supervisor"
)

// caskrooms are where Homebrew keeps a folder for each cask, by its default
// prefixes on macOS; tests replace it.
var caskrooms = []string{"/opt/homebrew/Caskroom", "/usr/local/Caskroom"}

// uninstallLooks is how many looks in a row, after the first, must find the
// program and Homebrew's folder gone: 2 minutes.
const uninstallLooks = 12

// homebrewFolder is the folder that Homebrew keeps for the program at path as
// long as it is installed, through each upgrade: the formula's in the Cellar, or the
// cask's in the Caskroom, whose link leads to the app around path. "" when
// Homebrew does not own path, or that cannot be read.
func homebrewFolder(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	if rack := integration.Rack(real); filepath.Base(rack) == "cuejack" {
		return rack
	}
	app, err := os.Stat(filepath.Join(real, "..", "..", ".."))
	if err != nil {
		return ""
	}
	for _, room := range caskrooms {
		folder := filepath.Join(room, "cuejack")
		links, _ := filepath.Glob(filepath.Join(folder, "*", "Cuejack.app"))
		for _, link := range links {
			if to, err := os.Stat(link); err == nil && os.SameFile(to, app) {
				return folder
			}
		}
	}
	return ""
}

// folderOf is homebrewFolder; tests replace it.
var folderOf = homebrewFolder

// uninstalled waits until Homebrew has removed the program at path, and returns
// the folder that Homebrew had for it; "" when ctx ends. Homebrew owned the
// program when it was last there (or folder says so), and both have been gone at
// each look for 2 minutes. Anything else is unknown: a program that is moved or in
// the Trash keeps Homebrew's folder, and a prefix that cannot be read tells nothing.
func uninstalled(ctx context.Context, path, folder string) string {
	for looks := 0; ; {
		_, err := os.Stat(path)
		switch {
		case err == nil:
			now := folderOf(path)
			if _, err := os.Stat(path); err == nil { // else it went during the read
				folder = now
			}
			looks = 0
		case folder != "" && errors.Is(err, fs.ErrNotExist) && folderGone(folder):
			if looks++; looks > uninstallLooks {
				return folder
			}
		default:
			looks = 0
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(followLook):
		}
	}
}

// folderGone says that folder is not in its parent, which is there.
func folderGone(folder string) bool {
	if _, err := os.Stat(filepath.Dir(folder)); err != nil {
		return false
	}
	_, err := os.Lstat(folder)
	return errors.Is(err, fs.ErrNotExist)
}

// followUninstall takes out what the setup installed once Homebrew has removed
// the program at path, and calls end when the service is out. While the service
// cannot be removed, it tries again after the same time. The reasons can hold a
// CLI's own words, so the log does not get them.
func (e *env) followUninstall(ctx context.Context, path string, end func()) {
	quiet := e.withOutput(io.Discard)
	quiet.stderr = io.Discard
	stays := func(left, unchecked []string) {
		var what []string
		if len(left) > 0 {
			what = append(what, "not removed: "+strings.Join(left, ", "))
		}
		if len(unchecked) > 0 {
			what = append(what, "not checked, its program was not found: "+strings.Join(unchecked, ", "))
		}
		if len(what) > 0 {
			fmt.Fprintf(e.stderr, "%s. To remove it and see the reason, install Cuejack and what was not found again, then run: cuejack setup --remove\n", strings.Join(what, "; "))
		}
	}
	for folder := uninstalled(ctx, path, ""); folder != ""; folder = uninstalled(ctx, path, folder) {
		fmt.Fprintf(e.stderr, "Homebrew removed %s: this daemon removes what the setup installed\n", path)
		// stays comes before the service goes: launchd ends this process in that step.
		left, err := quiet.removeParts(ctx, stays, func(m supervisor.Manager) error { return m.UninstallOwn(ctx) })
		switch {
		case err != nil:
			fmt.Fprintln(e.stderr, "nothing was removed; it tries again in 2 minutes")
		case slices.Contains(left, partService):
			stays([]string{partService}, nil)
		default:
			end()
			return
		}
	}
}
