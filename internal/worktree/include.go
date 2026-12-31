package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// IncludeFile, at the root of a repository's main checkout, names the
// ignored files and directories a new worktree gets a copy of,
// the convention of Orca and Claude Code.
const IncludeFile = ".worktreeinclude"

// includeLimit bounds what one new worktree copies byte by byte, so an
// entry such as node_modules cannot copy gigabytes where it cannot be
// cloned. An entry over what is left is skipped whole.
var includeLimit = struct {
	files int
	bytes int64
}{files: 10000, bytes: 256 << 20}

const (
	includeFileMax  = 64 << 10 // bytes of .worktreeinclude read
	includeEntryMax = 1000     // entries read from it
	includeNoteMax  = 2000     // bytes of the report
)

// cloneTimeout bounds the time of all clones of one new worktree;
// an entry not cloned in time takes the bounded copy.
var cloneTimeout = 5 * time.Minute

// include copies into the new worktree dst the paths that the main
// checkout's .worktreeinclude lists, when git ignores them both in the main
// checkout and in dst: a clone where the volume can clone, else a copy
// within includeLimit. It returns what it cloned, copied and skipped, ""
// when the repository has no main checkout or no .worktreeinclude. A
// failure skips the entry it happened in, never the worktree.
func include(ctx context.Context, repo, dst string) string {
	var r includeReport
	src, err := MainCheckout(ctx, repo)
	if err != nil {
		r.skip(IncludeFile, "cannot find the main checkout: "+err.Error())
		return r.String()
	}
	if src == "" {
		return ""
	}
	data, err := readRegular(src, IncludeFile, includeFileMax)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	} else if err != nil {
		r.skip(IncludeFile, err.Error())
		return r.String()
	}
	type entry struct {
		rel string
		dir bool
	}
	var entries []entry
	for _, rel := range parseInclude(data, &r) {
		info, ok, why := lstatBelow(src, rel)
		switch {
		case why != "":
			r.skip(rel, why)
		case !ok:
			// Missing in the main checkout: nothing to copy.
		case !info.Mode().IsRegular() && !info.IsDir() && info.Mode()&fs.ModeSymlink == 0:
			r.skip(rel, "not a file, directory or symbolic link")
		default:
			entries = append(entries, entry{rel, info.IsDir()})
		}
	}
	if len(entries) == 0 {
		return r.String()
	}
	// git tells a directory pattern (build/) only from a path that ends
	// in a slash when the directory is not there (dst).
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.rel
		if e.dir {
			names[i] += "/"
		}
	}
	inSrc, err := ignored(ctx, src, names)
	if err != nil {
		r.skip(IncludeFile, "cannot ask git what it ignores: "+err.Error())
		return r.String()
	}
	inDst, err := ignored(ctx, dst, names)
	if err != nil {
		r.skip(IncludeFile, "cannot ask git what the new worktree ignores: "+err.Error())
		return r.String()
	}
	left := budget{includeLimit.files, includeLimit.bytes}
	cloneCtx, cancel := context.WithTimeout(ctx, cloneTimeout)
	defer cancel()
	for i, e := range entries {
		switch {
		case !inSrc[names[i]]:
			// Tracked or not ignored in the main checkout: not copied.
			continue
		case !inDst[names[i]]:
			r.skip(e.rel, "the new worktree does not ignore it")
			continue
		}
		if _, ok, why := lstatBelow(dst, e.rel); why != "" {
			r.skip(e.rel, why)
			continue
		} else if ok {
			r.skip(e.rel, "it is in the new worktree already")
			continue
		}
		from, to := filepath.Join(src, e.rel), filepath.Join(dst, e.rel)
		// discard removes what a failed clone or copy left: nothing of a
		// failed entry stays, it was not in dst before. What a failed
		// removal leaves is not counted, so nothing more is copied: false.
		discard := func(why string) bool {
			rerr := removeAll(to)
			if rerr == nil {
				return true
			}
			r.skip(e.rel, why+"; its partial copy was not removed: "+bounded(rerr.Error(), 300))
			if rest := len(entries) - i - 1; rest > 0 {
				r.skip(IncludeFile, fmt.Sprintf("copying stopped, %d more entries not copied", rest))
			}
			return false
		}
		if err := makeParents(src, dst, e.rel); err != nil {
			r.skip(e.rel, "copy failed: "+err.Error())
			continue
		}
		err := clone(cloneCtx, from, to)
		if err == nil {
			r.cloned = append(r.cloned, e.rel)
			continue
		}
		notCloned := err.Error()
		if _, untried := err.(notCloneable); !untried && !discard(notCloned) {
			return r.String()
		}
		n, size, err := measure(from, left.files, left.bytes)
		if err != nil {
			r.skip(e.rel, err.Error())
			continue
		}
		if n > left.files || size > left.bytes {
			r.skip(e.rel, overLimit()+", not cloned: "+notCloned)
			continue
		}
		// The copy takes from what is left as it copies, so an entry that
		// grows after it was measured stops at the limit.
		before := left
		if err := copyEntry(src, dst, e.rel, &left); err != nil {
			why := "copy failed: " + err.Error()
			if errors.Is(err, errGrew) {
				why = "it grew during the copy, " + overLimit()
			}
			if !discard(why) {
				return r.String()
			}
			left = before
			r.skip(e.rel, why)
			continue
		}
		r.copied = append(r.copied, e.rel)
	}
	return r.String()
}

// notCloneable is why clone did not start a clone: nothing was made.
type notCloneable string

func (n notCloneable) Error() string { return string(n) }

// clone clones from to the new path to with the system's cp, which keeps
// modes and copies links as links, within ctx. Where cloneCommand says the
// volume cannot clone, it is notCloneable. Tests replace it.
var clone = func(ctx context.Context, from, to string) error {
	args, why := cloneCommand(from, filepath.Dir(to))
	if why != "" {
		return notCloneable(why)
	}
	var out head
	cmd := exec.CommandContext(ctx, args[0], append(args[1:], "-n", "--", from, to)...)
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("the clones took longer than %v", cloneTimeout)
	case ctx.Err() != nil:
		return fmt.Errorf("the clone stopped: %w", ctx.Err())
	}
	msg := strings.TrimSpace(strings.ToValidUTF8(string(out), ""))
	if msg == "" {
		msg = err.Error()
	}
	return errors.New("the clone failed: " + bounded(msg, 300))
}

// head keeps the first 400 bytes written to it.
type head []byte

func (h *head) Write(p []byte) (int, error) {
	if room := 400 - len(*h); room > 0 {
		*h = append(*h, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// sameVolume says why path and dir are not on one volume, "" when they are.
func sameVolume(path, dir string) string {
	a, err := os.Lstat(path)
	if err != nil {
		return err.Error()
	}
	b, err := os.Stat(dir)
	if err != nil {
		return err.Error()
	}
	if a.Sys().(*syscall.Stat_t).Dev != b.Sys().(*syscall.Stat_t).Dev {
		return "it is on another volume"
	}
	return ""
}

// removeAll removes a failed entry's partial copy; tests replace it.
var removeAll = os.RemoveAll

// bounded is s cut to at most n bytes.
func bounded(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n-len(" …")], "") + " …"
}

func overLimit() string {
	return fmt.Sprintf("over the copy limit (%d files or directories, %d MiB, for all entries)", includeLimit.files, includeLimit.bytes>>20)
}

// budget is what is left of the copy limit.
type budget struct {
	files int
	bytes int64
}

// errGrew: an entry copied more than what was left of the limit.
var errGrew = errors.New("over the copy limit")

// take takes from the budget, and errGrew once it is spent.
func (b *budget) take(files int, bytes int64) error {
	b.files, b.bytes = b.files-files, b.bytes-bytes
	if b.files < 0 || b.bytes < 0 {
		return errGrew
	}
	return nil
}

// includeReport is what include cloned, copied and skipped.
type includeReport struct {
	cloned, copied, skipped []string
}

func (r *includeReport) skip(rel, why string) {
	r.skipped = append(r.skipped, rel+": "+why)
}

// String puts what was skipped first, then what was cloned and copied,
// each list with its count, within includeNoteMax bytes: what does not fit
// is counted ("and 3 more"), so a skip is never lost behind the names
// copied.
func (r includeReport) String() string {
	lists := []struct {
		head, sep string
		items     []string
	}{{"skipped", "; ", r.skipped}, {"cloned", ", ", r.cloned}, {"copied", ", ", r.copied}}
	var out []string
	for i, l := range lists {
		if len(l.items) == 0 {
			continue
		}
		room := includeNoteMax - len(strings.Join(out, "; "))
		if len(out) > 0 {
			room -= len("; ")
		}
		// Room for at least the counts of the lists after it.
		for _, next := range lists[i+1:] {
			if len(next.items) > 0 {
				room -= len("; ") + len(fmt.Sprintf("%s %d (not shown)", next.head, len(next.items)))
			}
		}
		out = append(out, list(fmt.Sprintf("%s %d: ", l.head, len(l.items)), l.items, l.sep, room))
	}
	return strings.Join(out, "; ")
}

// list is head and as many items as fit in max bytes, then how many did
// not ("and 3 more"), or when none fits, head without its ": " and
// "(not shown)"; limit must hold that.
func list(head string, items []string, sep string, limit int) string {
	s := head
	for i, item := range items {
		more := ""
		if rest := len(items) - i - 1; rest > 0 {
			more = fmt.Sprintf("%sand %d more", sep, rest)
		}
		next := s + item
		if i > 0 {
			next = s + sep + item
		}
		if len(next)+len(more) > limit {
			if i == 0 {
				return strings.TrimSuffix(head, ": ") + " (not shown)"
			}
			return fmt.Sprintf("%s%sand %d more", s, sep, len(items)-i)
		}
		s = next
	}
	return s
}

// Errors of readRegular.
var (
	errNotRegular = errors.New("not a regular file")
	errLarger     = errors.New("larger")
	errChanged    = errors.New("it changed while it was read")
)

// readRegular reads the regular file rel below dir, at most max bytes. It
// opens it through an os.Root, so no path that leaves dir through a
// symbolic link (one swapped in after earlier checks) is read; the file it
// opened must be the regular file that Lstat saw, unchanged, so a link in the last
// component is refused; the bound holds for a file that grows while it is
// read.
func readRegular(dir, rel string, max int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	seen, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !seen.Mode().IsRegular() {
		return nil, errNotRegular
	}
	beforeOpen()
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, errNotRegular
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	// ext4 gives a new file the inode of one just removed, so the inode alone
	// does not say that it is the same file.
	if !os.SameFile(seen, info) || seen.Size() != info.Size() || !seen.ModTime().Equal(info.ModTime()) {
		return nil, errChanged
	}
	tooLarge := fmt.Errorf("%w than %d KiB", errLarger, max>>10)
	if info.Size() > max {
		return nil, tooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err == nil && int64(len(data)) > max {
		return nil, tooLarge
	}
	return data, err
}

// beforeOpen runs between readRegular's checks and its open; tests swap
// files there.
var beforeOpen = func() {}

// parseInclude returns the literal repository paths of a .worktreeinclude,
// once each. Blank lines and # comments are allowed; a "./" prefix and a
// trailing slash are removed. Patterns, absolute paths, paths that leave
// the repository or name git's own files are skipped in r.
func parseInclude(data []byte, r *includeReport) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if len(seen) == includeEntryMax {
			r.skip(IncludeFile, fmt.Sprintf("only its first %d entries are read", includeEntryMax))
			break
		}
		rel := strings.TrimRight(strings.TrimPrefix(line, "./"), "/")
		switch {
		case strings.ContainsAny(line, `*?[\`) || line[0] == '!':
			r.skip(line, "patterns are not supported, only literal paths")
			continue
		case strings.HasPrefix(line, "/"):
			r.skip(line, "absolute paths are not supported")
			continue
		case !filepath.IsLocal(rel) || filepath.Clean(rel) != rel:
			r.skip(line, "not a path in the repository")
			continue
		case gitOwn(rel):
			r.skip(line, "git's own files are not copied")
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	return out
}

func gitOwn(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

// lstatBelow reads rel below root without following a symbolic link: each
// directory on the way must be a real directory. ok is false when rel or a
// directory on the way is missing; why says why rel is refused.
func lstatBelow(root, rel string) (info fs.FileInfo, ok bool, why string) {
	at := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		at = filepath.Join(at, part)
		st, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, ""
		} else if err != nil {
			return nil, false, err.Error()
		}
		if i == len(parts)-1 {
			return st, true, ""
		}
		if !st.IsDir() {
			return nil, false, "a symbolic link or a file is in its path"
		}
	}
	return nil, false, ""
}

// ignored asks git which of names it ignores in dir. Tracked paths are
// never ignored.
func ignored(ctx context.Context, dir string, names []string) (map[string]bool, error) {
	out, err := gitInput(ctx, quickTimeout, dir, strings.Join(names, "\x00")+"\x00", "check-ignore", "--stdin", "-z")
	if err != nil && !exitedWith(err, 1) {
		return nil, err
	}
	set := map[string]bool{}
	for _, name := range strings.Split(out, "\x00") {
		if name != "" {
			set[name] = true
		}
	}
	return set, nil
}

// measure counts the entries (files, directories, links) and file bytes
// below path without following links, and stops once either is over its
// limit.
func measure(path string, files int, bytes int64) (n int, size int64, err error) {
	err = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		n++
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			size += info.Size()
		}
		if n > files || size > bytes {
			return filepath.SkipAll
		}
		return nil
	})
	return n, size, err
}

// makeParents creates in the worktree dst the missing directories above
// rel, with the modes they have in the main checkout src.
func makeParents(src, dst, rel string) error {
	dir := filepath.Dir(rel)
	if dir == "." {
		return nil
	}
	at := dst
	for _, part := range strings.Split(dir, "/") {
		at = filepath.Join(at, part)
		if _, err := os.Lstat(at); err == nil {
			continue
		}
		info, err := os.Stat(filepath.Join(src, strings.TrimPrefix(at, dst)))
		if err != nil {
			return err
		}
		if err := mkdir(at, info.Mode()); err != nil {
			return err
		}
	}
	return nil
}

// copyEntry copies rel from the main checkout src into the worktree dst,
// whose directories above rel exist. A file keeps its mode; a symbolic
// link is copied as a link, never followed; other files (sockets, devices)
// inside a directory are left out.
func copyEntry(src, dst, rel string, left *budget) error {
	from, to := filepath.Join(src, rel), filepath.Join(dst, rel)
	var dirs []string
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(to, strings.TrimPrefix(path, from))
		if err := left.take(1, 0); err != nil {
			return err
		}
		switch t := d.Type(); {
		case t.IsDir():
			// Written into first; its mode is set after its contents.
			dirs = append(dirs, path, target)
			return os.Mkdir(target, 0o700)
		case t&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case t.IsRegular():
			return copyFile(path, target, left)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 2; i >= 0; i -= 2 {
		info, err := os.Lstat(dirs[i])
		if err != nil {
			return err
		}
		if err := os.Chmod(dirs[i+1], info.Mode().Perm()); err != nil {
			return err
		}
	}
	return nil
}

func mkdir(path string, mode fs.FileMode) error {
	if err := os.Mkdir(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, mode.Perm())
}

// copyFile copies a regular file, never through a link, to a new file
// with its mode, and takes its bytes from left: a file that grew past what
// is left is errGrew.
func copyFile(from, to string, left *budget) error {
	in, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is no longer a regular file", from)
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(in, max(left.bytes, 0)+1))
	if err == nil {
		err = left.take(0, n)
	}
	if err != nil {
		out.Close()
		return err
	}
	if err := out.Chmod(info.Mode().Perm()); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
