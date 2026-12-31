package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// euid is the user git compares a repository's owner with.
var euid = os.Geteuid

// Checkout names the checkout that holds dir: its top (the nearest
// directory at or above dir with a .git entry that git would take) and the
// branch its HEAD names, or the first 12 hex of a detached HEAD's commit.
// Outside a checkout top is dir and branch is "". Missing reports that dir
// does not exist.
//
// A status snapshot calls it for every directory it shows, so in the plain
// case it runs no git: no GIT_CEILING_DIRECTORIES in the environment and
// the nearest .git entry plainly ours (plainlyOurs). Otherwise git decides,
// through one git read bounded by ctx (a status snapshot's budget): a ceiling (git
// reads its entries, their spelling and the physical directory its own
// way), a candidate owned by another user (safe.directory lives in git's
// configuration), one on another file system. When that read fails, is
// refused or does not end in time the answer is unknown: err wraps
// ErrCheck, top is the directory with the .git entry and branch is "", as
// for a .git entry that cannot be read. With no .git entry at or above dir
// it is outside git without asking.
func Checkout(ctx context.Context, dir string) (top, branch string, missing bool, err error) {
	info, err := os.Stat(dir)
	if err != nil {
		return dir, "", true, nil
	}
	ceiling := os.Getenv("GIT_CEILING_DIRECTORIES") != ""
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			gitDir, ok := checkoutGitDir(d)
			if !ok {
				return d, "", false, nil
			}
			if ceiling || !plainlyOurs(info, d, gitDir) {
				return gitCheckout(ctx, dir, d)
			}
			return d, headBranch(gitDir), false, nil
		}
		if parent := filepath.Dir(d); parent == d {
			return dir, "", false, nil
		}
	}
}

// gitCheckout asks git which checkout holds dir, for a candidate at d that
// Checkout does not decide alone. Git's top is named as d when it is the
// same directory (an alias, another case of the name).
func gitCheckout(ctx context.Context, dir, d string) (top, branch string, missing bool, err error) {
	out, err := git(ctx, quickTimeout, dir, "rev-parse", "--show-toplevel")
	switch {
	case notRepo(err):
		return dir, "", false, nil
	case err == nil && !filepath.IsAbs(out):
		err = fmt.Errorf("git rev-parse gave no top: %q", out)
	}
	if err != nil {
		return d, "", false, fmt.Errorf("%w %s: %w", ErrCheck, dir, err)
	}
	top = out
	if a, errA := os.Stat(d); errA == nil {
		if b, errB := os.Stat(out); errB == nil && os.SameFile(a, b) {
			top = d
		}
	}
	if gitDir, ok := checkoutGitDir(top); ok {
		branch = headBranch(gitDir)
	}
	return top, branch, false, nil
}

// plainlyOurs reports whether git takes the candidate at top without a rule
// Checkout leaves to git: top, its .git entry and gitDir are owned by this
// user (git's ownership check, which safe.directory relaxes), and top is on
// dir's file system (git stops at a file system boundary unless
// GIT_DISCOVERY_ACROSS_FILESYSTEM). A root process is never plainly the
// owner: git then compares with SUDO_UID.
func plainlyOurs(dir os.FileInfo, top, gitDir string) bool {
	uid := euid()
	if uid == 0 {
		return false
	}
	for _, p := range []string{top, filepath.Join(top, ".git"), gitDir} {
		fi, err := os.Lstat(p)
		if err != nil {
			return false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != uid {
			return false
		}
	}
	fi, err := os.Stat(top)
	if err != nil {
		return false
	}
	a, okA := dir.Sys().(*syscall.Stat_t)
	b, okB := fi.Sys().(*syscall.Stat_t)
	return okA && okB && a.Dev == b.Dev
}

// Observation is one look at the checkout that holds a directory, made on
// its physical path (symbolic links resolved). Top is the checkout's
// physical top (Real itself outside git), Rel is Real's place under Top.
// Err wraps ErrCheck when git could not tell (Checkout): the observation
// is unknown, with no branch, for every consumer.
type Observation struct {
	Real, Top, Branch, Rel string
	Missing                bool
	Err                    error
}

// Checkouts observes checkouts for one status snapshot: one observation
// per physical path, unknown included, and every git read it needs shares
// ctx (the snapshot's one live deadline).
type Checkouts struct {
	ctx  context.Context
	seen map[string]Observation
}

// NewCheckouts starts the observations of one snapshot.
func NewCheckouts(ctx context.Context) *Checkouts {
	return &Checkouts{ctx: ctx, seen: map[string]Observation{}}
}

// Observe is the checkout that holds path. The path is resolved once; a
// physical path seen before gives the recorded observation without a
// second look. A path that cannot be resolved is missing.
func (c *Checkouts) Observe(path string) Observation {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Observation{Real: path, Top: path, Missing: true}
	}
	if o, ok := c.seen[real]; ok {
		return o
	}
	top, branch, missing, err := Checkout(c.ctx, real)
	o := Observation{Real: real, Top: top, Branch: branch, Missing: missing, Err: err}
	if rel, errRel := filepath.Rel(top, real); errRel == nil && filepath.IsLocal(rel) {
		o.Rel = rel
	}
	c.seen[real] = o
	return o
}

// Spelled names o's checkout as path spells it: the nearest directory at
// or above path (path included) that is o.Top by file identity, with ".";
// else path itself with its place under Top (a symbolic link from outside
// into the checkout).
func (o Observation) Spelled(path string) (top, rel string) {
	switch {
	case o.Missing:
		return o.Top, ""
	case path == o.Real:
		return o.Top, "."
	}
	want, err := os.Stat(o.Top)
	if err != nil {
		return path, o.Rel
	}
	for d := path; ; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil && os.SameFile(fi, want) {
			return d, "."
		}
		if filepath.Dir(d) == d {
			return path, o.Rel
		}
	}
}

// InMain is path's place in the repository's main checkout: "." for the
// checkout itself or an alias of it, else its path below it; "" when path
// is not in it, or its observation is missing or unknown. The checkout is
// compared by file identity (IsMainCheckout).
func (c *Checkouts) InMain(repository, path string) string {
	return c.Observe(path).InMain(repository)
}

// InMain is the observed path's place in the repository's main checkout
// (Checkouts.InMain).
func (o Observation) InMain(repository string) string {
	if !o.Main(repository) {
		return ""
	}
	return o.Rel
}

// Main reports whether the observed checkout is the repository's main
// checkout; a missing or unknown observation is not.
func (o Observation) Main(repository string) bool {
	return !o.Missing && o.Err == nil && IsMainCheckout(repository, o.Top)
}

// Holds reports whether path is dir or lies below it, by file identity: a
// symbolic link or another spelling of a name does not hide it. Parts of path
// that are gone are skipped.
func Holds(dir, path string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for ; ; path = filepath.Dir(path) {
		if fi, err := os.Stat(path); err == nil && os.SameFile(fi, want) {
			return true
		}
		if filepath.Dir(path) == path {
			return false
		}
	}
}
