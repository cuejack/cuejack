package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Bounds of a leftover scan.
const (
	// MaxLeftovers bounds the entries one scan returns, maxNames the
	// names it reads from one directory, nameBatch one directory read.
	MaxLeftovers = 100
	maxNames     = 4 * MaxLeftovers
	nameBatch    = 128
	// leftoverWalk bounds the files one size walk counts, leftoverTime
	// one walk.
	leftoverWalk = 20000
	leftoverTime = 2 * time.Second
)

// scanTime bounds the whole scan, git included, and gitOutput what one
// git command may print (variables for tests).
var (
	scanTime  = 8 * time.Second
	gitOutput = 256 << 10
)

// Fact is a yes or no that a read can also leave unknown.
type Fact string

const (
	Yes     Fact = "yes"
	No      Fact = "no"
	Unknown Fact = "unknown"
)

// Kinds of a leftover entry, from its own metadata (links not followed).
const (
	KindDirectory = "directory"
	KindSymlink   = "symlink"
	KindFile      = "file"
	KindOther     = "other"
)

// outOfTime is the cut and the note of a scan past its deadline.
const outOfTime = "the scan ran out of time"

// Leftover is one entry directly under a worktree directory that no
// workspace record names. It holds facts only: nothing removes it, and no
// command is offered.
type Leftover struct {
	Path string `json:"path"`
	// Kind is the entry's own type; Unreadable says why it, or the
	// directory that holds it, could not be read (then Kind is "").
	Kind       string `json:"kind,omitempty"`
	Unreadable string `json:"unreadable,omitempty"`
	// Size is the bytes counted; SizeNote is "" when every file was
	// read, else why Size is only a lower bound.
	Size      int64     `json:"size"`
	SizeNote  string    `json:"sizeNote,omitempty"`
	ChangedAt time.Time `json:"changedAt,omitzero"`
	// Worktree: whether git lists the entry as a worktree of a
	// repository whose records name the directory (Repository), with
	// WorktreeNote saying why when unknown.
	Worktree     Fact   `json:"worktree"`
	WorktreeNote string `json:"worktreeNote,omitempty"`
	Repository   string `json:"repository,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Detached     bool   `json:"detached,omitempty"`
	Locked       bool   `json:"locked,omitempty"`
	// Base is the ref Merged is checked against. Merged and Clean are
	// set only for a listed worktree, each with its note when unknown.
	Base       string `json:"base,omitempty"`
	Merged     Fact   `json:"merged,omitempty"`
	MergedNote string `json:"mergedNote,omitempty"`
	Clean      Fact   `json:"clean,omitempty"`
	CleanNote  string `json:"cleanNote,omitempty"`
}

// Repo is a repository whose workspace records name a worktree
// directory, and the ref its branches are merged into ("" unknown).
type Repo struct {
	Repo string
	Base string
}

// Dir is a worktree directory, in the spelling a record gave, with the
// repositories whose records name it.
type Dir struct {
	Dir   string
	Repos []Repo
}

// Scan is what one leftover scan found. Cut is "" when the scan read
// everything, else why entries may be missing.
type Scan struct {
	Entries []Leftover
	Cut     string
}

// Leftovers scans each directory of dirs for entries that no path of
// recorded names. One filesystem identity (device and inode) decides: a
// directory spelled two ways is scanned once, an entry is recorded when a
// recorded path resolves to it, whatever its spelling or case, and git's
// listed worktrees are matched the same way. Nothing is followed or opened
// that could block: a directory is opened without following a link,
// non-blocking, and must be a directory; other entries are only stat'ed.
// Every read is bounded: names in batches up to maxNames a directory, at
// most limit entries (at most MaxLeftovers), each walk, each git output,
// and one deadline for the whole scan; a bound reached is said in Cut or in
// the entry.
func Leftovers(ctx context.Context, dirs []Dir, recorded []string, limit int) Scan {
	ctx, cancel := context.WithTimeout(ctx, scanTime)
	defer cancel()
	limit = min(max(limit, 1), MaxLeftovers)
	var out Scan
	var cuts []string
	known := recordedIDs(recorded)
	for _, d := range mergeDirs(dirs) {
		if len(out.Entries) >= limit {
			cuts = append(cuts, fmt.Sprintf("more than %d entries", limit))
			break
		}
		if ctx.Err() != nil {
			break
		}
		entries, cut := scanDir(ctx, d, known, limit-len(out.Entries))
		out.Entries = append(out.Entries, entries...)
		if cut != "" {
			cuts = append(cuts, cut)
		}
	}
	if ctx.Err() != nil {
		cuts = append(cuts, outOfTime)
	}
	out.Cut = strings.Join(cuts, "; ")
	return out
}

// fileID is a file's identity: device and inode.
func fileID(info fs.FileInfo) (string, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), true
}

// recordedIDs are the identities of the recorded paths that exist now; a
// path that cannot be stat'ed names nothing that exists.
func recordedIDs(paths []string) map[string]bool {
	out := map[string]bool{}
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil {
			if id, ok := fileID(info); ok {
				out[id] = true
			}
		}
	}
	return out
}

// mergeDirs joins the spellings of one directory (by identity) and their
// repositories; a directory that cannot be stat'ed stays as given, so its
// scan says why.
func mergeDirs(dirs []Dir) []Dir {
	var out []Dir
	at := map[string]int{}
	for _, d := range dirs {
		key := "path:" + d.Dir
		if info, err := os.Stat(d.Dir); err == nil {
			if id, ok := fileID(info); ok {
				key = id
			}
		}
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, Dir{Dir: d.Dir})
		}
		for _, r := range d.Repos {
			if !slices.ContainsFunc(out[i].Repos, func(x Repo) bool { return x.Repo == r.Repo }) {
				out[i].Repos = append(out[i].Repos, r)
			}
		}
	}
	return out
}

// openDir opens path as a directory without following a link at its last
// component and without blocking on a special file.
func openDir(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("a symbolic link: not followed")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	switch {
	case errors.Is(err, syscall.ELOOP):
		return nil, errors.New("a symbolic link: not followed")
	case errors.Is(err, syscall.ENOTDIR):
		return nil, errors.New("not a directory")
	case err != nil:
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(fd), path)
	if info, err := f.Stat(); err != nil || !info.IsDir() {
		f.Close()
		return nil, errors.New("not a directory")
	}
	return f, nil
}

// readNames reads at most limit names of an open directory in batches of
// nameBatch; more says a name was left.
func readNames(f *os.File, limit int) (names []string, more bool, _ error) {
	for len(names) <= limit {
		batch, err := f.Readdirnames(nameBatch)
		names = append(names, batch...)
		if errors.Is(err, io.EOF) || (err == nil && len(batch) == 0) {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	if len(names) > limit {
		return names[:limit], true, nil
	}
	return names, false, nil
}

// scanDir lists d's entries that no recorded identity names, at most
// limit, and says why when it stopped early.
func scanDir(ctx context.Context, d Dir, known map[string]bool, limit int) ([]Leftover, string) {
	f, err := openDir(d.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		return []Leftover{{Path: d.Dir, Unreadable: oneLine(err.Error()), Worktree: Unknown, WorktreeNote: "unreadable"}}, ""
	}
	names, more, err := readNames(f, maxNames)
	f.Close()
	if err != nil {
		return []Leftover{{Path: d.Dir, Unreadable: "reading its names: " + oneLine(err.Error()), Worktree: Unknown, WorktreeNote: "unreadable"}}, ""
	}
	var cuts []string
	if more {
		cuts = append(cuts, fmt.Sprintf("%s has more than %d names", d.Dir, maxNames))
	}
	var out []Leftover
	var infos []fs.FileInfo
	for _, n := range names {
		p := filepath.Join(d.Dir, n)
		info, err := os.Lstat(p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			out = append(out, Leftover{Path: p, Unreadable: oneLine(err.Error()), Worktree: Unknown, WorktreeNote: "unreadable"})
			infos = append(infos, nil)
			continue
		}
		if id, ok := fileID(info); ok && known[id] {
			continue
		}
		out = append(out, Leftover{Path: p, Kind: kind(info), ChangedAt: info.ModTime().UTC(), Size: info.Size()})
		infos = append(infos, info)
	}
	if len(out) > limit {
		out, infos = out[:limit], infos[:limit]
		cuts = append(cuts, fmt.Sprintf("more than %d entries", limit))
	}
	if len(out) == 0 {
		return nil, strings.Join(cuts, "; ")
	}
	trees := listTrees(ctx, d.Repos)
	for i := range out {
		l := &out[i]
		if infos[i] == nil {
			continue
		}
		if l.Kind == KindDirectory {
			l.Size, l.SizeNote = walkSize(ctx, l.Path, &l.ChangedAt)
		}
		trees.member(l, infos[i])
		if l.Worktree == Yes {
			gitFacts(ctx, l)
		}
	}
	return out, strings.Join(cuts, "; ")
}

func kind(info fs.FileInfo) string {
	switch m := info.Mode(); {
	case m.IsDir():
		return KindDirectory
	case m&fs.ModeSymlink != 0:
		return KindSymlink
	case m.IsRegular():
		return KindFile
	}
	return KindOther
}

// gitTree is a worktree a repository lists, with what the scan needs.
type gitTree struct {
	repo, base string
	listed
}

// trees are the worktrees the repositories of a directory list, by
// identity; unknown says which listing could not be read whole and why.
type trees struct {
	byID    map[string]gitTree
	unknown []string
}

func listTrees(ctx context.Context, repos []Repo) trees {
	t := trees{byID: map[string]gitTree{}}
	if len(repos) == 0 {
		t.unknown = append(t.unknown, "no repository names this directory")
	}
	for _, r := range repos {
		list, err := worktreeList(ctx, r.Repo)
		if err != nil {
			t.unknown = append(t.unknown, r.Repo+": "+oneLine(err.Error()))
			continue
		}
		for _, w := range list {
			info, err := os.Stat(w.path)
			if err != nil {
				continue
			}
			if id, ok := fileID(info); ok {
				t.byID[id] = gitTree{repo: r.Repo, base: r.Base, listed: w}
			}
		}
	}
	return t
}

// member sets l's membership: yes when a listing names it; no only when
// every listing was read whole; else unknown with why.
func (t trees) member(l *Leftover, info fs.FileInfo) {
	id, ok := fileID(info)
	if g, found := t.byID[id]; ok && found && l.Kind == KindDirectory {
		l.Worktree, l.Repository, l.Base = Yes, g.repo, g.base
		l.Branch, l.Detached, l.Locked = g.branch, g.detached, g.locked
		return
	}
	if len(t.unknown) > 0 {
		l.Worktree, l.WorktreeNote = Unknown, "git could not list the worktrees of "+strings.Join(t.unknown, "; ")
		return
	}
	l.Worktree = No
}

// listed is one record of `git worktree list --porcelain -z`.
type listed struct {
	path, branch     string
	detached, locked bool
}

// worktreeList reads repo's worktrees in the NUL-delimited porcelain
// format with its output capped: a cut or malformed listing is an
// error, never a shorter list.
func worktreeList(ctx context.Context, repo string) ([]listed, error) {
	out, _, err := gitCapped(ctx, repo, nil, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	return parseWorktreeList(out)
}

// parseWorktreeList parses porcelain -z: each attribute ends with NUL, a
// record ends with an empty attribute.
func parseWorktreeList(b []byte) ([]listed, error) {
	if len(b) == 0 {
		return nil, errors.New("git worktree list printed nothing")
	}
	if b[len(b)-1] != 0 {
		return nil, errors.New("git worktree list: the output does not end with NUL")
	}
	var out []listed
	var cur *listed
	for _, f := range strings.Split(string(b[:len(b)-1]), "\x00") {
		switch {
		case f == "":
			cur = nil
		case strings.HasPrefix(f, "worktree "):
			out = append(out, listed{path: strings.TrimPrefix(f, "worktree ")})
			cur = &out[len(out)-1]
		case cur == nil:
			return nil, errors.New("git worktree list: an attribute outside a record")
		case strings.HasPrefix(f, "branch "):
			cur.branch = strings.TrimPrefix(strings.TrimPrefix(f, "branch "), "refs/heads/")
		case f == "detached":
			cur.detached = true
		case f == "locked" || strings.HasPrefix(f, "locked "):
			cur.locked = true
		}
	}
	return out, nil
}

// capped is a git output buffer that keeps at most gitOutput bytes and
// says whether it dropped any.
type capped struct {
	b   bytes.Buffer
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := gitOutput - c.b.Len(); len(p) > room {
		c.cut = true
		c.b.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return c.b.Write(p)
}

func (c *capped) String() string { return c.b.String() }

// errCut is a git output over gitOutput.
var errCut = errors.New("git printed more than the bound of one read")

// gitCapped runs a read-only git command under the scan's deadline (and
// headTimeout), with env, optional locks off (GIT_OPTIONAL_LOCKS=0, as
// --no-optional-locks) and its output capped. It returns stdout and stderr
// as kept; a cut stdout is errCut.
func gitCapped(ctx context.Context, dir string, env []string, args ...string) (stdout, stderr []byte, _ error) {
	var out, errOut capped
	env = append([]string{"GIT_OPTIONAL_LOCKS=0"}, env...)
	err := gitTo(ctx, headTimeout, dir, "", env, &out, &errOut, args...)
	if err == nil && out.cut {
		err = errCut
	}
	return out.b.Bytes(), errOut.b.Bytes(), err
}

// gitFacts reads whether a listed worktree's branch is in its base's
// history and whether its checkout is clean: each yes, no or unknown.
func gitFacts(ctx context.Context, l *Leftover) {
	switch {
	case l.Branch == "":
		l.Merged, l.MergedNote = Unknown, "no branch (detached HEAD)"
	case l.Base == "":
		l.Merged, l.MergedNote = Unknown, "the repository has no default base and its main checkout no branch"
	default:
		_, _, err := gitCapped(ctx, l.Repository, realGraph, "merge-base", "--is-ancestor", "--end-of-options", "refs/heads/"+l.Branch, l.Base)
		switch ok, err := answer("", err); {
		case err != nil:
			l.Merged, l.MergedNote = Unknown, "git could not check it: "+oneLine(err.Error())
		case ok:
			l.Merged = Yes
		default:
			l.Merged = No
		}
	}
	l.Clean, l.CleanNote = cleanStatus(ctx, l.Path)
}

// cleanStatus reads a checkout's status without writing to it (no
// optional locks, so no index refresh). Yes needs exit 0, nothing on
// stdout and nothing on stderr (git warns there about a directory it
// could not read); anything listed is no, even when the list was cut;
// else unknown.
func cleanStatus(ctx context.Context, path string) (Fact, string) {
	out, warn, err := gitCapped(ctx, path, nil, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=none")
	switch {
	case len(out) > 0:
		return No, ""
	case err != nil:
		return Unknown, "git status failed: " + oneLine(err.Error())
	case len(warn) > 0:
		return Unknown, "git status printed a warning, so its answer may be partial"
	}
	return Yes, ""
}

// walkSize adds up the sizes under an entry's directory without
// following links: each directory is opened as openDir does and read in
// batches. It stops after leftoverWalk files, after leftoverTime or at
// the scan's deadline, and then says so; an unreadable part is counted
// and said too. changed moves to the newest change it sees.
func walkSize(ctx context.Context, path string, changed *time.Time) (int64, string) {
	w := walker{ctx: ctx, deadline: time.Now().Add(leftoverTime), changed: changed}
	w.dir(path)
	var notes []string
	if w.stopped != "" {
		notes = append(notes, w.stopped)
	}
	if w.unreadable > 0 {
		notes = append(notes, fmt.Sprintf("%d entries unreadable", w.unreadable))
	}
	if len(notes) == 0 {
		return w.size, ""
	}
	return w.size, "at least: " + strings.Join(notes, ", ")
}

type walker struct {
	ctx               context.Context
	deadline          time.Time
	changed           *time.Time
	size              int64
	files, unreadable int
	stopped           string
}

func (w *walker) stop() bool {
	switch {
	case w.stopped != "":
	case w.files >= leftoverWalk:
		w.stopped = fmt.Sprintf("the walk stopped after %d files", leftoverWalk)
	case w.ctx.Err() != nil:
		w.stopped = outOfTime
	case !time.Now().Before(w.deadline):
		w.stopped = "the walk ran out of time"
	}
	return w.stopped != ""
}

func (w *walker) dir(path string) {
	f, err := openDir(path)
	if err != nil {
		w.unreadable++
		return
	}
	defer f.Close()
	for !w.stop() {
		batch, err := f.ReadDir(nameBatch)
		for _, e := range batch {
			if w.stop() {
				return
			}
			w.files++
			info, err := e.Info()
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					w.unreadable++
				}
				continue
			}
			w.size += info.Size()
			if t := info.ModTime().UTC(); t.After(*w.changed) {
				*w.changed = t
			}
			if e.IsDir() {
				w.dir(filepath.Join(path, e.Name()))
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				w.unreadable++
			}
			return
		}
	}
}

// oneLine keeps an error's first line, at most 300 bytes.
func oneLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
