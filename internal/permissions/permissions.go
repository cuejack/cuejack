// Package permissions checks the macOS privacy grants the daemon's agents
// need: the protected folders (Desktop, Documents, Downloads, network
// volumes) that a repository, a workspace or a service PATH entry lies in,
// and whether the daemon can read each. macOS judges a read by the
// responsible process, and the daemon starts every agent, so the daemon
// itself must make the read. A read can make macOS ask the owner, so a
// folder is read only when the owner asks for it. It reads only, never
// writes.
package permissions

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Folder states.
const (
	NotUsed = "not used"
	// NotChecked: used, and the owner has not asked for a check since the
	// daemon started.
	NotChecked = "used, not checked"
	Allowed    = "allowed"
	Denied     = "denied"
	Unreadable = "unreadable"
	// Waiting: the read did not finish in time and still runs. macOS
	// holds a protected-folder read while it asks the owner on screen.
	Waiting = "waiting"
)

// System Settings panes (x-apple.systempreferences URLs); `open` shows them.
const (
	paneSecurity      = "x-apple.systempreferences:com.apple.preference.security?"
	PaneDesktop       = paneSecurity + "Privacy_DesktopFolder"
	PaneDocuments     = paneSecurity + "Privacy_DocumentsFolder"
	PaneDownloads     = paneSecurity + "Privacy_DownloadsFolder"
	PaneFiles         = paneSecurity + "Privacy_FilesAndFolders"
	PaneFullDisk      = paneSecurity + "Privacy_AllFiles"
	PaneScreen        = paneSecurity + "Privacy_ScreenCapture"
	PaneControl       = paneSecurity + "Privacy_Accessibility"
	PaneBackground    = "x-apple.systempreferences:com.apple.LoginItems-Settings.extension"
	PaneNotifications = "x-apple.systempreferences:com.apple.Notifications-Settings.extension"
)

// Grants of macOS for the whole of Cuejack, which no agent's work names: seeing
// the screen, clicking and typing, and all files (Full Disk Access).
const (
	Screen   = "screen"
	Control  = "control"
	AllFiles = "files"
)

// Use is a path an agent works in or a command lookup touches, and why.
type Use struct {
	Path string `json:"path"`
	// Why is "repository", "workspace", "profile worktree root",
	// "service PATH entry" or a plugin's own words ("Codex home").
	Why string `json:"why"`
	// Harness is the name of the harness whose configuration it is.
	Harness string `json:"harness,omitempty"`
}

// Folder is one protected folder: what uses it and whether the daemon can
// read it.
type Folder struct {
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
	Pane   string `json:"pane"`
	Uses   []Use  `json:"uses,omitempty"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// FS is the file system as the check sees it.
type FS interface {
	// Read opens dir and reads at most one entry. It never writes.
	Read(dir string) error
	// IsNetwork reports whether the volume mounted at root is not a
	// local file system.
	IsNetwork(root string) (bool, error)
}

// errTimeout is a check that did not finish within the read's budget, and
// errRunning one that also still runs.
var (
	errTimeout = errors.New("the check did not finish in time")
	errRunning = errors.New("the check did not finish in time and still runs")
)

// waitingDetail is a folder read that still runs: macOS shows its prompt
// to the owner and holds the read until it is answered.
const waitingDetail = "macOS may be asking you on screen; answer it, then read again"

// Checker checks folders on an FS within a context. A check that
// outlives its read keeps running, and a later read of the same folder
// reports it at once rather than start another or wait again: at most one
// check per folder is outstanding. It keeps each check's last result, which
// a later read that does not ask for a check reports.
type Checker struct {
	fs       FS
	mu       sync.Mutex
	inflight map[string]*op
	last     map[string]error
}

type op struct {
	done    chan struct{}
	network bool
	err     error
	// outlived: a read stopped waiting for it; c.mu guards it.
	outlived bool
}

func NewChecker(fsys FS) *Checker {
	return &Checker{fs: fsys, inflight: map[string]*op{}, last: map[string]error{}}
}

// do runs fn for key, or joins the one in flight, and waits for it until
// ctx ends (errRunning). One that already outlived a read is errRunning
// at once.
func (c *Checker) do(ctx context.Context, key string, fn func() (bool, error)) (bool, error) {
	c.mu.Lock()
	o := c.inflight[key]
	if o != nil && o.outlived {
		c.mu.Unlock()
		return false, errRunning
	}
	if o == nil {
		if ctx.Err() != nil {
			c.mu.Unlock()
			return false, errTimeout
		}
		o = &op{done: make(chan struct{})}
		c.inflight[key] = o
		go func() {
			o.network, o.err = fn()
			c.mu.Lock()
			delete(c.inflight, key)
			c.last[key] = o.err
			c.mu.Unlock()
			close(o.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-o.done:
		return o.network, o.err
	case <-ctx.Done():
		c.mu.Lock()
		o.outlived = true
		c.mu.Unlock()
		return false, errRunning
	}
}

// known reports the last result of the check for key, or errRunning while
// one runs, without starting or waiting for one.
func (c *Checker) known(key string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.inflight[key] != nil {
		return true, errRunning
	}
	err, ok := c.last[key]
	return ok, err
}

// Check places every use in its protected folder, all within ctx:
// Desktop, Documents and Downloads always appear (not used when nothing
// lies in them and none was asked for), then each network volume in use, or one "Network
// volumes" row when none is. It reads a folder only when check names
// its path; another used one shows its last check, or waiting while that
// check runs, else not checked. A volume whose statfs fails, or whose
// statfs does not finish in time, is unreadable with why; a folder read
// that does not finish in time is waiting.
func (c *Checker) Check(ctx context.Context, home string, uses []Use, check []string) []Folder {
	var out []Folder
	for _, f := range []struct{ name, pane string }{
		{"Desktop", PaneDesktop}, {"Documents", PaneDocuments}, {"Downloads", PaneDownloads},
	} {
		dir := filepath.Join(home, f.name)
		out = append(out, Folder{Name: f.name, Path: dir, Pane: f.pane, Uses: within(dir, uses)})
	}
	volumes := map[string][]Use{}
	for _, u := range uses {
		if root := volumeRoot(u.Path); root != "" {
			volumes[root] = append(volumes[root], u)
		}
	}
	roots := make([]string, 0, len(volumes))
	for r := range volumes {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	vols := make([]Folder, len(roots))
	var wg sync.WaitGroup
	for i, r := range roots {
		vols[i] = Folder{Name: "Volume " + filepath.Base(r), Path: r, Pane: PaneFiles, Uses: volumes[r]}
		wg.Go(func() {
			network, err := c.do(ctx, "statfs:"+r, func() (bool, error) { return c.fs.IsNetwork(r) })
			switch {
			case errors.Is(err, errRunning):
				vols[i].State, vols[i].Detail = Unreadable, errTimeout.Error()
			case err != nil:
				vols[i].State, vols[i].Detail = Unreadable, err.Error()
			case !network:
				vols[i].State = "" // local: not a protected folder
			default:
				vols[i].Name = "Network volume " + filepath.Base(r)
				c.read(ctx, &vols[i], slices.Contains(check, r))
			}
		})
	}
	for i := range out {
		wg.Go(func() { c.read(ctx, &out[i], slices.Contains(check, out[i].Path)) })
	}
	wg.Wait()
	shown := false
	for _, v := range vols {
		if v.State != "" {
			out, shown = append(out, v), true
		}
	}
	if !shown {
		out = append(out, Folder{Name: "Network volumes", Pane: PaneFiles, State: NotUsed})
	}
	return out
}

// read reads a folder when asked: the read itself can make macOS ask. A read that still runs past ctx is
// waiting, most likely on the owner's answer to macOS's prompt. Unasked,
// it reports what it knows and reads nothing.
func (c *Checker) read(ctx context.Context, f *Folder, asked bool) {
	key := "read:" + f.Path
	var err error
	if asked {
		_, err = c.do(ctx, key, func() (bool, error) { return false, c.fs.Read(f.Path) })
	} else if ok, last := c.known(key); ok {
		err = last
	} else if len(f.Uses) == 0 {
		f.State = NotUsed
		return
	} else {
		f.State = NotChecked
		return
	}
	switch {
	case err == nil:
		f.State = Allowed
	case errors.Is(err, errRunning):
		f.State, f.Detail = Waiting, waitingDetail
	case errors.Is(err, fs.ErrPermission):
		f.State = Denied
	default:
		f.State, f.Detail = Unreadable, err.Error()
	}
}

// volumeRoot is the /Volumes/<name> that holds path, or "".
func volumeRoot(path string) string {
	rest, ok := strings.CutPrefix(filepath.Clean(path), "/Volumes/")
	if !ok || rest == "" {
		return ""
	}
	return "/Volumes/" + strings.SplitN(rest, "/", 2)[0]
}

// within lists the uses that lie in dir, each path once.
func within(dir string, uses []Use) []Use {
	var out []Use
	seen := map[string]bool{}
	for _, u := range uses {
		p := filepath.Clean(u.Path)
		if (p == dir || strings.HasPrefix(p, dir+string(filepath.Separator))) && !seen[p+"\x00"+u.Why] {
			seen[p+"\x00"+u.Why] = true
			out = append(out, Use{Path: p, Why: u.Why, Harness: u.Harness})
		}
	}
	return out
}

// PathUses are the absolute entries of a PATH value.
func PathUses(path string) []Use {
	var out []Use
	for _, p := range filepath.SplitList(path) {
		if filepath.IsAbs(p) {
			out = append(out, Use{Path: p, Why: "service PATH entry"})
		}
	}
	return out
}

// Disk is the real file system.
type Disk struct{}

// Read opens dir and reads one entry.
func (Disk) Read(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.ReadDir(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
