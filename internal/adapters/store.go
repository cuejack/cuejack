package adapters

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/procrun"
)

// The pointers in the store directory: symlinks to a set's directory.
const (
	currentLink  = "current"
	previousLink = "previous"
	// retiredLink names the directory a repair or a rollback moved
	// current off, which hosts started before may still run from, until
	// the next switch or repair replaces it. It is never a rollback target.
	retiredLink = "retired"
	// pinFile says that a rollback chose the current set: only an upgrade that a
	// person asks for replaces it.
	pinFile = "pinned"
)

// installTimeout bounds one npm ci, progressEvery spaces its signs of life;
// tests shorten them.
var installTimeout, progressEvery = 15 * time.Minute, 20 * time.Second

// ciArgs installs the set without optional packages: in its lock these are only
// the harness programs per platform, about 700 MB, which Cuejack never runs
// (a profile's path names the person's own).
var ciArgs = []string{"ci", "--no-audit", "--no-fund", "--omit=optional"}

// npmLogNote ends an npm ci failure: a fixed sentence, no path from the
// environment. The log's place and retention are the owner's npm
// configuration, not Cuejack's.
const npmLogNote = "npm's own log of the run is in npm's log directory (npm config get logs-dir; by default ~/.npm/_logs)"

// InstallAdvice is what to do when an install gets nothing or fails; the
// progress says it too.
const InstallAdvice = "check the network or HTTPS_PROXY, and run the command again"

// errInstallBound is the cause of an npm ci that installTimeout stopped.
var errInstallBound = errors.New("the install bound")

// Store is the directory of installed sets, <data>/acp. Each installed set
// has its own directory, <set id>.<random>, made fresh for each install and
// never renamed; the links current and previous name directories, and a
// set's identity comes from the manifests inside its directory, not from
// the name. Before sets the store held one install (package.json,
// package-lock.json, node_modules); that install is left as it is.
type Store struct{ Dir string }

// DefaultDir is ~/.local/share/cuejack/acp.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "cuejack", "acp"), nil
}

// Command is the stable path of an adapter executable through the current
// set; it follows each switch.
func (s Store) Command(adapter string) string {
	return filepath.Join(s.Dir, currentLink, "node_modules", ".bin", adapter)
}

// ref is what a link names: its directory (a name in the store; "" when
// the link is absent) and the set read there, or why it does not read.
type ref struct {
	dir string
	set Set
	err error
}

func (r ref) ok() bool { return r.dir != "" && r.err == nil }

// ref reads a link. An error is a link that cannot be read or does not
// name a set directory in the store; a directory that does not read is
// r.err.
func (s Store) ref(name string) (ref, error) {
	dir, err := os.Readlink(filepath.Join(s.Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return ref{}, nil
	}
	if err != nil {
		return ref{}, err
	}
	if !setDir(dir) {
		return ref{}, fmt.Errorf("%s names %q, not a set directory", filepath.Join(s.Dir, name), dir)
	}
	r := ref{dir: dir}
	r.set, r.err = s.read(dir)
	return r, nil
}

// pointer is the id of the set a link names: "" when the link is absent,
// an error when its directory does not read.
func (s Store) pointer(name string) (string, error) {
	r, err := s.ref(name)
	if err == nil {
		err = r.err
	}
	return r.set.ID, err
}

// Current is the id of the current set; "" when there is none.
func (s Store) Current() (string, error) { return s.pointer(currentLink) }

// Previous is the id of the set before the current one; "" when none.
func (s Store) Previous() (string, error) { return s.pointer(previousLink) }

// read reads the set in a directory of the store from its manifests.
func (s Store) read(dir string) (Set, error) {
	path := filepath.Join(s.Dir, dir)
	files := map[string][]byte{}
	for _, name := range setFiles {
		b, err := atomicfile.ReadRegular(filepath.Join(path, name))
		if err != nil {
			return Set{}, err
		}
		files[name] = b
	}
	set, err := load(files)
	if err == nil {
		_, err = os.Stat(filepath.Join(path, "node_modules"))
	}
	return set, err
}

// setDir reports whether a name in the store is a set directory.
func setDir(name string) bool {
	return strings.HasPrefix(name, "set-") && !strings.ContainsAny(name, `/\`) && len(name) > len("set-")
}

// lock holds the store's lock file until the returned function runs, so
// two runs do not install or switch at once.
func (s Store) lock() (func(), error) {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return nil, err
	}
	return Lock(filepath.Join(s.Dir, ".lock"))
}

// ErrPinned: Upgrade.Unasked met a set that a rollback chose.
var ErrPinned = errors.New("a rollback chose this set")

// ErrLocked: another run holds the lock.
var ErrLocked = errors.New("another cuejack setup or adapter upgrade is running")

// Lock holds the lock file path until the returned function runs: the store's,
// or the one of a whole cuejack setup.
func Lock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("%w (%s is locked); wait for its end", ErrLocked, f.Name())
	}
	return func() { f.Close() }, nil
}

// stage installs the set with npm ci into a new directory,
// <set id>.<random>. Nothing outside the new directory changes; on an
// error it is removed. The caller checks it and points a link at it, or
// removes it. progress, when set, hears the directory's size while npm runs.
func (s Store) stage(ctx context.Context, set Set, npm string, progress Progress) (dir string, err error) {
	if npm == "" {
		return "", errors.New("npm is not on PATH")
	}
	path, err := os.MkdirTemp(s.Dir, set.ID+".")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(path)
		}
	}()
	if err := os.Chmod(path, 0o755); err != nil {
		return "", err
	}
	for _, name := range []string{packageFile, lockFile} {
		if err := os.WriteFile(filepath.Join(path, name), set.files[name], 0o644); err != nil {
			return "", err
		}
	}
	// npm's output is never read: with the owner's login environment it
	// can hold a secret (an authenticated proxy URL), and an error is
	// printed. npm's own debug log, where the owner's npm configuration
	// puts and keeps it, is the account of what happened.
	ctx, cancel := context.WithTimeoutCause(ctx, installTimeout, errInstallBound)
	defer cancel()
	cmd := exec.CommandContext(ctx, npm, ciArgs...)
	cmd.Dir = path
	start := time.Now()
	stop := watch(path, start, progress)
	err = procrun.RunGroup(ctx, cmd) // npm starts children
	stop()
	if err != nil {
		var how string
		var exit *exec.ExitError
		switch {
		case errors.Is(context.Cause(ctx), errInstallBound):
			how = fmt.Sprintf("did not finish within %v and was stopped after %v; the cause is usually the network or a missing proxy: "+InstallAdvice,
				installTimeout, time.Since(start).Round(time.Second))
		case ctx.Err() != nil:
			how = fmt.Sprintf("was stopped: %v", context.Cause(ctx))
		case errors.As(err, &exit):
			how = "failed: " + exit.String() + "; if the network is the cause, " + InstallAdvice // "exit status N" or "signal: ..."
		default:
			return "", fmt.Errorf("npm ci did not start: %w", err) // a path, not output
		}
		return "", fmt.Errorf("npm ci %s; %s", how, npmLogNote)
	}
	// The manifests last: a directory whose manifests read is complete.
	for _, name := range setFiles {
		if err := os.WriteFile(filepath.Join(path, name), set.files[name], 0o644); err != nil {
			return "", err
		}
	}
	return filepath.Base(path), nil
}

// Progress hears that an install starts (0, 0, 0), then, while npm runs, the
// size of its files, for how long it runs and for how long that size is the
// same. A same size is no proof that the download stopped: a mirror that gives
// a package only when it has all of it looks like this too. So nothing acts on
// it.
type Progress func(size int64, after, quiet time.Duration)

// watch tells progress at once and every progressEvery, until stop returns.
func watch(path string, start time.Time, progress Progress) (stop func()) {
	if progress == nil {
		return func() {}
	}
	progress(0, 0, 0)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(progressEvery)
		defer tick.Stop()
		last, grown := int64(-1), time.Duration(0)
		for {
			select {
			case <-quit:
				return
			case <-tick.C:
				n, after := size(path), time.Since(start)
				if n != last {
					last, grown = n, after
				}
				progress(n, after, after-grown)
			}
		}
	}()
	return func() { close(quit); <-done }
}

// size is the bytes of the files under path; one that goes away while npm
// moves it counts as nothing.
func size(path string) (n int64) {
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() {
			n += info.Size()
		}
		return nil
	})
	return n
}

// link points name at a set directory atomically: a new symlink renamed
// over the old.
func (s Store) link(name, dir string) error {
	tmp := filepath.Join(s.Dir, "."+name+".tmp")
	_ = os.Remove(tmp)
	if err := os.Symlink(dir, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Dir, name))
}

// unlink removes a link; an absent one is no error.
func (s Store) unlink(name string) error {
	if err := os.Remove(filepath.Join(s.Dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// prune removes every set directory that no link names, and the links'
// temporary files: what an earlier switch left, and what a run that
// stopped midway (a crash, a failed check) left. A directory a link names
// is never removed. The install before sets is not a set directory and is
// never touched. It runs under the lock before an install and after every
// successful change.
func (s Store) prune() error {
	keep := map[string]bool{}
	for _, name := range []string{currentLink, previousLink, retiredLink} {
		r, err := s.ref(name)
		if err != nil {
			return err
		}
		keep[r.dir] = true
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if (setDir(name) && e.IsDir() && !keep[name]) || strings.HasPrefix(name, ".install-") || strings.HasPrefix(name, ".old-") ||
			name == "."+currentLink+".tmp" || name == "."+previousLink+".tmp" || name == "."+retiredLink+".tmp" {
			errs = append(errs, os.RemoveAll(filepath.Join(s.Dir, name)))
		}
	}
	return errors.Join(errs...)
}

// boundary is a test hook between the steps of a run, where a test stops
// the run as a crash would; nil in production.
var boundary func(step string)

func at(step string) {
	if boundary != nil {
		boundary(step)
	}
}

// Upgrade installs a set beside the current one, verifies it and switches
// to it only when the check passes.
type Upgrade struct {
	Store Store
	Set   Set
	// NPM is the npm executable; empty when npm is not on PATH.
	NPM string
	// Unasked: no person asked. It leaves a store without a set, a set that does
	// not read and a pinned one (ErrPinned), and checks no set that is current.
	Unasked bool
	// Verify checks a set in its directory (discovery against its
	// adapters, in temporary state). An error keeps the current set.
	Verify   func(ctx context.Context, dir string) error
	Progress Progress // nil: nobody listens
}

// Result says what an upgrade did.
type Result struct {
	From, To string // set ids; From is "" without a current set that reads
	// Prepared says how the set's directory was made: installed with npm
	// ci, or already installed; "" when the set was current and read.
	Prepared string
	Switched bool
}

// Run upgrades to the set and checks it, also when it is current already,
// so a repeat is the check.
func (u Upgrade) Run(ctx context.Context) (_ Result, err error) {
	s := u.Store
	unlock, err := s.lock()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	if u.Unasked {
		cur, err := s.Current()
		if err != nil || cur == "" || cur == u.Set.ID {
			return Result{From: cur, To: cur}, err
		}
		if _, err := os.Lstat(filepath.Join(s.Dir, pinFile)); !errors.Is(err, fs.ErrNotExist) {
			return Result{From: cur, To: cur}, ErrPinned
		}
	} else {
		defer func() {
			if err == nil {
				err = s.unlink(pinFile)
			}
		}()
	}
	if err := s.prune(); err != nil {
		return Result{}, err
	}
	at("pruned")
	cur, err := s.ref(currentLink)
	if err != nil {
		return Result{}, err
	}
	prev, err := s.ref(previousLink)
	if err != nil {
		return Result{}, err
	}
	r := Result{From: cur.set.ID, To: u.Set.ID}
	if cur.ok() && cur.set.ID == u.Set.ID {
		if err := u.Verify(ctx, filepath.Join(s.Dir, cur.dir)); err != nil {
			return r, fmt.Errorf("the current set failed its check; it stays current: %w", err)
		}
		return r, nil
	}
	var dir string
	if prev.ok() && prev.set.ID == u.Set.ID {
		dir, r.Prepared = prev.dir, "already installed"
		if err := u.Verify(ctx, filepath.Join(s.Dir, dir)); err != nil {
			return r, fmt.Errorf("the new set failed its check: %w", err)
		}
	} else {
		if dir, err = s.stage(ctx, u.Set, u.NPM, u.Progress); err != nil {
			return r, err
		}
		r.Prepared = "installed with npm ci"
		at("staged")
		if err := u.Verify(ctx, filepath.Join(s.Dir, dir)); err != nil {
			os.RemoveAll(filepath.Join(s.Dir, dir))
			return r, fmt.Errorf("the new set failed its check: %w", err)
		}
	}
	at("checked")
	switch {
	case cur.dir != "" && !cur.ok():
		// A repair: the current directory does not read. retired keeps
		// it for the hosts that run from it; every other link that names
		// it moves to the new directory.
		if err := s.link(retiredLink, cur.dir); err != nil {
			return r, err
		}
		at("retired linked")
		if prev.dir == cur.dir {
			if err := s.link(previousLink, dir); err != nil {
				return r, err
			}
		}
	case cur.ok() && cur.dir != dir:
		// A crash after this link and before the next leaves the old set
		// current, with both links naming it.
		if err := s.link(previousLink, cur.dir); err != nil {
			return r, err
		}
		r.Switched = true
	}
	at("previous linked")
	if err := s.link(currentLink, dir); err != nil {
		return r, err
	}
	at("current linked")
	if cur.dir == "" {
		r.Switched = true
	}
	if r.Switched {
		// A switch keeps the old current set as previous; a set retired
		// before has now outlived two switches.
		if err := s.unlink(retiredLink); err != nil {
			return r, err
		}
	}
	return r, s.prune()
}

// Rollback makes the previous set current again after verify passes on
// it; the set that was current becomes the previous one (when its
// directory reads; else the previous link goes). It holds the same lock
// as an upgrade and prunes after a switch. On any failure the current set
// stays current.
func (s Store) Rollback(ctx context.Context, verify func(ctx context.Context, set Set, dir string) error) (Result, error) {
	unlock, err := s.lock()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	cur, err := s.ref(currentLink)
	if err != nil {
		return Result{}, err
	}
	prev, err := s.ref(previousLink)
	if err != nil {
		return Result{From: cur.set.ID}, err
	}
	r := Result{From: cur.set.ID, To: prev.set.ID}
	if prev.dir == "" || prev.dir == cur.dir {
		return r, errors.New("there is no previous set to go back to")
	}
	if prev.err != nil {
		return r, fmt.Errorf("the previous set in %s cannot be read: %w", prev.dir, prev.err)
	}
	if err := verify(ctx, prev.set, filepath.Join(s.Dir, prev.dir)); err != nil {
		return r, fmt.Errorf("the previous set failed its check: %w", err)
	}
	// Each step leaves a link on both directories: retired keeps the set
	// that was current until current names the checked previous set,
	// which previous keeps until then.
	if cur.dir != "" {
		if err := s.link(retiredLink, cur.dir); err != nil {
			return r, err
		}
	}
	if err := os.WriteFile(filepath.Join(s.Dir, pinFile), nil, 0o600); err != nil {
		return r, err
	}
	at("rollback retired")
	if err := s.link(currentLink, prev.dir); err != nil {
		return r, err
	}
	at("rollback published")
	if cur.ok() {
		err = s.link(previousLink, cur.dir)
	} else {
		err = s.unlink(previousLink)
	}
	if err != nil {
		return r, err
	}
	at("rollback previous")
	r.Switched = true
	return r, s.prune()
}
