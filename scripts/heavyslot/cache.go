package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// The Go build cache's bound. Above the bound, the heavy lane's holder
// removes the cache entries that no go command used for trimAge, as Go's
// own trim does after 5 days (cmd/go/internal/cache, Trim and trimSubdir).
// Go refreshes an entry's mtime when a command uses it and the mtime is an
// hour old or more, so an entry that a running command chose is never
// trimAge old, in a lane or not, under an accepted premise: no go command
// holds a chosen entry for 11 hours without another lookup, and the clock
// does not step forward by hours. If it does not hold, that one command
// fails and passes when run again.
const (
	// trimAge is far above Go's refresh interval (1 h) plus the longest go
	// command of the checks (make race, bound 40 min).
	trimAge = 12 * time.Hour
	// measureBound and trimBound bound the walks of the cache.
	measureBound = time.Minute
	trimBound    = 5 * time.Minute
	// goReadme is the first line of the README that cmd/go writes into
	// its cache directory (cmd/go/internal/cache/default.go).
	goReadme = "This directory holds cached build artifacts from the Go build system."
)

var errStopped = errors.New("stopped")

// boundGoCache keeps the Go build cache near max bytes. Below the bound it
// says nothing. Above it, it removes the entries not used for trimAge and
// says in one line what it removed, and whether the cache is still above
// the bound. It refuses, in one line, a directory without Go's marks.
func boundGoCache(w io.Writer, max int64) {
	dir, err := goCacheDir()
	if err != nil {
		fmt.Fprintf(w, "heavyslot: Go build cache not checked: %v\n", err)
		return
	}
	if dir == "" || dir == "off" {
		return
	}
	root, err := goCacheRoot(dir)
	if err != nil {
		fmt.Fprintf(w, "heavyslot: Go build cache not checked: %v\n", err)
		return
	}
	defer root.Close()
	size, err := measure(root, max, time.Now().Add(measureBound))
	if err != nil {
		fmt.Fprintf(w, "heavyslot: Go build cache %s not checked: the measure stopped at its bound of %s after %s\n", dir, measureBound, sizeText(size))
		return
	}
	if size <= max {
		return
	}
	n, freed, trimErr := trim(root, time.Now().Add(-trimAge), time.Now().Add(trimBound))
	line := fmt.Sprintf("heavyslot: Go build cache %s was above %s; removed %d entries (%s) not used for %s", dir, sizeText(max), n, sizeText(freed), trimAge)
	if trimErr != nil {
		line += fmt.Sprintf(", then stopped at its bound of %s", trimBound)
	}
	after, err := measure(root, 1<<62, time.Now().Add(measureBound))
	switch {
	case err != nil:
		line += fmt.Sprintf("; the size after it is not known (the measure stopped at its bound of %s)", measureBound)
	case after > max:
		line += fmt.Sprintf("; it is still %s, above the bound: the rest was used in the last %s", sizeText(after), trimAge)
	}
	fmt.Fprintln(w, line)
}

func goTool() string {
	if g := os.Getenv("GO"); g != "" {
		return g
	}
	return "go"
}

func goCacheDir() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, goTool(), "env", "GOCACHE").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOCACHE: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// goCacheRoot opens dir, through a symlink as Go itself follows one, as
// the root of every later step, when it has Go's marks: the README that
// Go writes and the 256 subdirectories 00 to ff that Go makes. Every
// later read and removal goes through the returned root (os.Root), so
// nothing outside it is measured or removed.
func goCacheRoot(dir string) (*os.Root, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, err
	}
	data := make([]byte, len(goReadme))
	f, err := root.Open("README")
	if err == nil {
		_, err = io.ReadFull(f, data)
		f.Close()
	}
	if err != nil || !bytes.Equal(data, []byte(goReadme)) {
		root.Close()
		return nil, fmt.Errorf("%s has no README of the Go build cache; nothing is removed", dir)
	}
	for i := 0; i < 256; i++ {
		info, err := root.Lstat(fmt.Sprintf("%02x", i))
		if err != nil || !info.IsDir() {
			root.Close()
			return nil, fmt.Errorf("%s lacks the subdirectories 00 to ff of the Go build cache; nothing is removed", dir)
		}
	}
	return root, nil
}

// measure sums the sizes of the files under root, without following a
// symlink. It stops when the sum passes limit, and with errStopped at the
// deadline. An entry it cannot read counts as nothing.
func measure(root *os.Root, limit int64, deadline time.Time) (int64, error) {
	var sum int64
	errAbove := errors.New("above")
	err := fs.WalkDir(root.FS(), ".", func(_ string, d fs.DirEntry, err error) error {
		if time.Now().After(deadline) {
			return errStopped
		}
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			sum += info.Size()
		}
		if sum > limit {
			return errAbove
		}
		return nil
	})
	if err == errStopped {
		return sum, err
	}
	return sum, nil
}

// trim removes the cache entries whose mtime is before cutoff, in the
// layout Go's trim walks: in each subdirectory 00 to ff, a name of 64 hex
// digits that starts with the subdirectory's name and ends in -a or -d.
// A subdirectory or an executable entry is entered only when it is a real
// directory, the same one that Lstat saw, inside root; a symlink is never
// followed or removed. It stops with errStopped at the deadline, also
// inside an executable entry, and starts no removal after it.
func trim(root *os.Root, cutoff, deadline time.Time) (removed int, freed int64, err error) {
	for i := 0; i < 256; i++ {
		sub, err := openDir(root, fmt.Sprintf("%02x", i))
		if err != nil {
			continue
		}
		n, size, err := trimSubdir(sub, fmt.Sprintf("%02x", i), cutoff, deadline)
		sub.Close()
		removed += n
		freed += size
		if err != nil {
			return removed, freed, err
		}
	}
	return removed, freed, nil
}

func trimSubdir(sub *os.Root, prefix string, cutoff, deadline time.Time) (removed int, freed int64, err error) {
	names, _ := readNames(sub)
	for _, name := range names {
		if time.Now().After(deadline) {
			return removed, freed, errStopped
		}
		if !isEntryName(prefix, name) {
			continue
		}
		info, err := sub.Lstat(name)
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		switch {
		case info.Mode().IsRegular():
			if sub.Remove(name) == nil {
				removed++
				freed += info.Size()
			}
		case info.IsDir():
			gone, size, err := removeExecutable(sub, name, deadline)
			freed += size
			if gone {
				removed++
			}
			if err != nil {
				return removed, freed, err
			}
		}
	}
	return removed, freed, nil
}

// removeExecutable removes an executable entry (a directory that holds
// the one executable): its files first, the directory last. A stop
// between them leaves a directory without its one file, which Go reads as
// a miss and fills again (cmd/go/internal/cache: OutputFile names no file
// for such a directory, GetFile then fails its Stat, and copyFile reuses
// the directory). A subdirectory inside it is not Go's layout and stays,
// so the directory stays too.
func removeExecutable(sub *os.Root, name string, deadline time.Time) (gone bool, freed int64, err error) {
	entry, err := openDir(sub, name)
	if err != nil {
		return false, 0, nil
	}
	children, _ := readNames(entry)
	for _, child := range children {
		if time.Now().After(deadline) {
			entry.Close()
			return false, freed, errStopped
		}
		info, err := entry.Lstat(child)
		if err != nil || info.IsDir() {
			continue
		}
		if entry.Remove(child) == nil {
			freed += info.Size()
		}
	}
	entry.Close()
	if time.Now().After(deadline) {
		return false, freed, errStopped
	}
	return sub.Remove(name) == nil, freed, nil
}

// openDir opens name in parent as a root of its own when name is a real
// directory (Lstat: not a symlink) and the opened one is the same
// directory, so a swap after the Lstat is not followed.
func openDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		dir.Close()
		return nil, fmt.Errorf("%s changed while it was opened", name)
	}
	return dir, nil
}

// readNames reads a directory's names before any is removed, as Go's
// trimSubdir does.
func readNames(dir *os.Root) ([]string, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func isEntryName(sub, name string) bool {
	if len(name) != 66 || !strings.HasPrefix(name, sub) || (!strings.HasSuffix(name, "-a") && !strings.HasSuffix(name, "-d")) {
		return false
	}
	for _, c := range name[:64] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func sizeText(n int64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}
