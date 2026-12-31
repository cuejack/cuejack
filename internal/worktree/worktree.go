// Package worktree manages the git worktree of a Cuejack workspace, which
// one or more contexts run in. It resolves the repository and base commit at
// delegation, creates the worktree idempotently before the first executor
// session starts, and after the last one closes removes it only when no work
// would be lost, then deletes the
// branch named for the workspace when the base contains it. It never pushes
// and never forces a removal.
package worktree

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/procrun"
	"github.com/cuejack/cuejack/internal/redact"
)

// ErrNotRepo: the directory is not inside a git work tree.
var ErrNotRepo = errors.New("not inside a git work tree")

// ErrCheck: git could not say whether the directory is in a repository
// (a bad config, unsafe ownership, a timeout, git missing).
var ErrCheck = errors.New("git cannot check the directory")

// ErrBase: the base does not name a commit, or none was given while HEAD is
// detached.
var ErrBase = errors.New("invalid worktree base")

// Base is a resolved delegation base.
type Base struct {
	// Repo is the top level of the work tree that holds the requested cwd.
	Repo string
	// Subdir is the cwd relative to Repo; the executor runs in the same
	// subdirectory of the new worktree.
	Subdir string
	// Name is the base as given, or the repository's current branch.
	Name string
	// Ref is the full ref Name denotes (refs/heads/main), or "" for a commit.
	Ref string
	// Commit is the resolved base commit, recorded at delegation.
	Commit string
}

// Plan is a workspace's recorded worktree. Path lies below Root. Identity
// is recorded when the worktree is created; it is zero before. DefaultBase
// is the repository's default base now as its setter named it, or "": a
// branch it contains is merged too.
type Plan struct {
	Root, Repo, Path, Branch, BaseRef, Commit string
	DefaultBase                               string
	// Mark is the workspace's id, which no other worktree has: Ensure writes
	// it into the admin directory of the worktree it creates.
	Mark     string
	Identity Identity
	// Sessions, when set, names the sessions that are open in the directory at
	// path; one keeps the worktree, whatever its files. nil asks nobody.
	Sessions func(ctx context.Context, path string) ([]OpenSession, error)
}

// Identity tells a workspace's worktree from any other at the same path: its
// admin directory (<common git dir>/worktrees/<name>, which git links to the
// path), that directory's inode, and the mark that Ensure writes into it. A worktree removed and created again at the same path reuses the admin
// path, and on a file system that reuses inodes (ext4) the inode too, but has
// no mark. The mark is "" for a worktree recorded before there were marks:
// its folder has none either, so the path and the inode still decide. The
// device number is not part of it: the system assigns it at each mount, so it
// changes across a reboot; the pinned path already names the volume. The
// branch checked out is not part of it: an executor may create and switch
// branches in its worktree.
type Identity struct {
	AdminDir   string `json:"adminDir"`
	AdminInode uint64 `json:"adminInode"`
	AdminMark  string `json:"adminMark"`
}

// Recorded reports whether an identity was recorded.
func (id Identity) Recorded() bool { return id.AdminDir != "" }

// ErrMissing: the recorded worktree's directory is gone. Nothing is
// recreated or repaired: its registration and branch stay as they are.
var ErrMissing = errors.New("worktree directory missing; the registration and branch are kept; owner action needed")

// Timeouts for git. Creating a worktree checks out the tree and removing
// one deletes it, ignored files included (node_modules, build output):
// both take time in proportion to the tree, and longer under load.
const (
	quickTimeout = 30 * time.Second
	addTimeout   = 5 * time.Minute
)

// removeTimeout bounds one git worktree remove; tests shorten it.
var removeTimeout = addTimeout

// repoLocks holds one lock per repository, keyed by its git common
// directory. Git does not support the commands that change a
// repository's worktree registrations and branches running at the same
// time: a worktree add fails when another workspace's worktree remove
// deletes the then empty <common>/worktrees, and a branch delete fails on
// packed-refs.lock while an add's checkout holds it. The daemon is the one
// process that runs them, so a lock in this process is enough.
var repoLocks sync.Map // key: realpath of the common directory; value: chan struct{} of capacity 1

// lockWait runs when lockRepo has to wait for another holder; tests set it.
var lockWait = func() {}

// lockRepo takes the lock of the repository git finds at repo, keyed by
// the realpath of git's own answer for its common directory, so every
// checkout of one repository (linked, a symlink, or a main checkout made
// with --separate-git-dir) takes the same lock. It returns ctx's error
// while it waits. A holder keeps it only for its git commands, each
// bounded by its timeout and ended with its process group (gitInput), so
// nothing of a command can still write once it is released.
func lockRepo(ctx context.Context, repo string) (unlock func(), key string, _ error) {
	key, err := commonDir(ctx, repo)
	if err != nil {
		return nil, "", err
	}
	v, _ := repoLocks.LoadOrStore(key, make(chan struct{}, 1))
	held := v.(chan struct{})
	select {
	case held <- struct{}{}:
	default:
		lockWait()
		select {
		case held <- struct{}{}:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	return func() { <-held }, key, nil
}

// markFile is the file in a worktree's admin directory that holds its mark.
// git removes it with the directory.
const markFile = "cuejack"

// identityOf is the identity of the admin directory admin, a realpath. Only
// no entry of the mark's name is a worktree without a mark; an entry that is
// empty, a link or not readable is an error.
func identityOf(admin string) (Identity, error) {
	ino, err := inode(admin)
	if err != nil {
		return Identity{}, err
	}
	mark, err := readRegular(admin, markFile, 1<<10)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return Identity{}, fmt.Errorf("cannot read its mark: %w", err)
	case len(mark) == 0:
		return Identity{}, errors.New("its mark is empty")
	}
	return Identity{AdminDir: admin, AdminInode: ino, AdminMark: string(mark)}, nil
}

// keptFolder ends an error about a folder at the planned path that Ensure
// does not take: what happened to it, and what the owner can do.
const keptFolder = "The folder is kept unchanged. Copy what you need from it, remove it (a git worktree with git worktree remove), then try again"

// inode is the inode of the directory at path. The device number is not
// read: it changes at mount (a reboot). A file system can give a removed
// directory's inode to a new one: APFS does not, ext4 does.
func inode(path string) (uint64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Ino == 0 {
		return 0, fmt.Errorf("cannot read the identity of %s", path)
	}
	return uint64(sys.Ino), nil
}

func git(ctx context.Context, timeout time.Duration, dir string, args ...string) (string, error) {
	return gitInput(ctx, timeout, dir, "", args...)
}

// realGraph makes git read the commit graph as its objects record it: no
// replace refs and no info/grafts, which can make a commit look like an
// ancestor of a ref that does not hold it.
var realGraph = []string{"GIT_NO_REPLACE_OBJECTS=1", "GIT_GRAFT_FILE=" + os.DevNull}

// graph runs a git read whose answer proves what a removal or a branch
// delete may discard, on the real commit graph (realGraph).
func graph(ctx context.Context, dir string, args ...string) (string, error) {
	return gitRun(ctx, quickTimeout, dir, "", realGraph, args...)
}

// gitInput runs git with stdin, in its own process group, which ends with
// it (procrun.RunGroup): at the timeout or the caller's end the whole group
// is killed, hooks included, and reading its output shares that bound; once
// git is reaped what is left of its group is killed too.
func gitInput(caller context.Context, timeout time.Duration, dir, stdin string, args ...string) (string, error) {
	return gitRun(caller, timeout, dir, stdin, nil, args...)
}

// gitRun is gitInput with env added to git's environment.
func gitRun(caller context.Context, timeout time.Duration, dir, stdin string, env []string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	if err := gitTo(caller, timeout, dir, stdin, env, &stdout, &stderr, args...); err != nil {
		return "", err
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}

// output is where git's stdout and stderr go: a buffer, or a capped one.
type output interface {
	io.Writer
	String() string
}

// gitTo runs git as gitRun does, with its streams written to stdout and
// stderr.
func gitTo(caller context.Context, timeout time.Duration, dir, stdin string, env []string, stdout, stderr output, args ...string) error {
	ctx, cancel := context.WithTimeout(caller, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	// Never prompt for credentials; stable messages for errors.
	cmd.Env = append(append(environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"), env...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := procrun.RunGroup(ctx, cmd); err != nil {
		// Only a local probe keeps its stderr: any other command's can hold
		// a hook's output or a remote's token.
		e := &gitError{cmd: args[0], exit: -1}
		if localProbe[args[0]] {
			e.msg = strings.TrimSpace(stderr.String())
			if len(e.msg) > 300 {
				e.msg = e.msg[:300]
			}
		}
		// The caller's end is checked first: a caller's deadline shorter
		// than the timeout ends ctx too, and is not git's timeout.
		switch x, exited := errors.AsType[*exec.ExitError](err); {
		case caller.Err() != nil:
			e.end = endCaller
		case ctx.Err() != nil:
			e.end, e.timeout = endTimeout, timeout
		case exited:
			e.exit = x.ExitCode()
		default:
			e.end, e.cause = endNotRun, redact.Cause(err)
		}
		return e
	}
	return nil
}

// gitError is a failed git command: a local probe's stderr (no other
// command keeps it), read to classify the failure (notRepo), its exit code,
// -1 when it did not exit by itself, and then why, as typed data: its
// timeout, its caller's end, or a git that could not start. Its text and
// its description are the subcommand and the exit code or why, never the
// stderr, which can print a remote's URL with its token, what a hook
// printed or a config file's private value. The stderr of a local probe
// goes only to the caller that asks for it (GitMessage).
type gitError struct {
	cmd, msg string
	exit     int
	end      gitEnd
	timeout  time.Duration // endTimeout's bound
	cause    string        // endNotRun's class (redact.Cause)
}

// gitEnd is how a git command that did not exit by itself ended.
type gitEnd int

const (
	endExit    gitEnd = iota // git exited with its code
	endTimeout               // its own timeout killed it
	endCaller                // its caller's context ended first
	endNotRun                // it could not start
)

// localProbe are the subcommands that only read the repository's own
// files: no remote, no hook, no filter.
var localProbe = map[string]bool{"rev-parse": true, "symbolic-ref": true}

func (e *gitError) Error() string {
	switch e.end {
	case endTimeout:
		return "git " + e.cmd + " timed out after " + e.timeout.String()
	case endCaller:
		return "git " + e.cmd + " stopped: its caller ended"
	case endNotRun:
		return "git " + e.cmd + " did not run: " + e.cause
	}
	return fmt.Sprintf("git %s failed (exit %d)", e.cmd, e.exit)
}

func (e *gitError) Describe() string { return e.Error() }

// GitMessage is git's own message of a failed local probe in err (its
// stderr, at most 300 bytes), else "". It is for the one answer that tells
// the caller how to fix the repository and a branch view's unknown head;
// never for a log or a stored status.
func GitMessage(err error) string {
	e, ok := errors.AsType[*gitError](err)
	if !ok || !localProbe[e.cmd] {
		return ""
	}
	return e.msg
}

// notRepo reports git's own answer that a directory is in no repository:
// exit 128 with its leading diagnostic, "fatal: not a git repository"
// ("(or any of the parent directories): .git", "(or any parent up to
// mount point …)"). The text must start git's message: a path in another
// diagnostic (a config file's name) never counts.
func notRepo(err error) bool {
	e, ok := errors.AsType[*gitError](err)
	return ok && e.exit == 128 && strings.HasPrefix(e.msg, "fatal: not a git repository")
}

// exitedWith reports whether err is git's own exit with code.
func exitedWith(err error, code int) bool {
	e, ok := errors.AsType[*gitError](err)
	return ok && e.exit == code
}

// RepoEnv are git's repository-local variables (git rev-parse
// --local-env-vars). Inherited from a daemon started inside another
// repository's git process, they would redirect "git -C dir"; git clears
// them the same way when it enters another repository. Tests clear them
// too (testenv.Isolate).
var RepoEnv = map[string]bool{"GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_CONFIG": true, "GIT_CONFIG_PARAMETERS": true,
	"GIT_CONFIG_COUNT": true, "GIT_OBJECT_DIRECTORY": true, "GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_IMPLICIT_WORK_TREE": true,
	"GIT_GRAFT_FILE": true, "GIT_INDEX_FILE": true, "GIT_NO_REPLACE_OBJECTS": true, "GIT_REPLACE_REF_BASE": true, "GIT_PREFIX": true,
	"GIT_SHALLOW_FILE": true, "GIT_COMMON_DIR": true}

func environ() []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !RepoEnv[name] {
			out = append(out, kv)
		}
	}
	return out
}

// Resolve finds the repository at cwd and the base commit. An empty base is
// the repository's current branch; a detached HEAD then needs an explicit
// base. ErrNotRepo needs git's own "not a git repository" answer; any
// other failure of the probe is ErrCheck with git's exit code (GitMessage
// has git's message), never taken
// as outside git.
func Resolve(ctx context.Context, cwd, base string) (Base, error) {
	if strings.HasPrefix(base, "-") || strings.ContainsAny(base, "\x00\n") {
		return Base{}, fmt.Errorf("%w: %q", ErrBase, base)
	}
	out, err := git(ctx, quickTimeout, cwd, "rev-parse", "--show-toplevel", "--show-prefix")
	switch {
	case notRepo(err):
		return Base{}, fmt.Errorf("%w: %s", ErrNotRepo, cwd)
	case err != nil:
		return Base{}, fmt.Errorf("%w %s: %w", ErrCheck, cwd, err)
	}
	top, prefix, _ := strings.Cut(out, "\n")
	b := Base{Repo: top, Subdir: filepath.Clean("/" + prefix)[1:], Name: base}
	if b.Name == "" {
		ref, err := git(ctx, quickTimeout, top, "symbolic-ref", "-q", "HEAD")
		if err != nil {
			return Base{}, fmt.Errorf("%w: HEAD is detached in %s; name a base branch or commit", ErrBase, top)
		}
		b.Name = strings.TrimPrefix(ref, "refs/heads/")
	}
	if b.Commit, err = git(ctx, quickTimeout, top, "rev-parse", "--verify", "--quiet", "--end-of-options", b.Name+"^{commit}"); err != nil {
		return Base{}, fmt.Errorf("%w: %q does not name a commit in %s", ErrBase, b.Name, top)
	}
	// The name cannot start with '-' (checked above).
	if ref, err := git(ctx, quickTimeout, top, "rev-parse", "--symbolic-full-name", b.Name); err == nil && strings.HasPrefix(ref, "refs/") && !strings.Contains(ref, "\n") {
		b.Ref = ref
	}
	return b, nil
}

// Ensure makes p.Path the workspace's worktree and returns its identity.
// The planned path may not contain a symbolic link below the root. An
// existing worktree at the path is reused only when its identity is the
// recorded one or, before one was recorded, when it has exactly the
// workspace's mark (a crash between the mark and the record); anything else
// is an error and stays as it is, and never gets a mark. A crash or a failed
// write between git's add and the mark so leaves a folder that the owner
// removes. A recorded worktree whose directory is gone is ErrMissing: it
// is never recreated, and no registration is touched. A branch of the
// workspace's name is taken only as a failed add of this workspace leaves
// it, at the plan's commit and checked out nowhere; any other is refused,
// unchanged. A worktree it creates gets copies of the ignored paths
// .worktreeinclude lists; only then is Created set.
func Ensure(ctx context.Context, p Plan) (Identity, *Created, error) {
	if p.Mark == "" {
		return Identity{}, nil, errors.New("the worktree's plan has no mark")
	}
	if err := checkPath(p.Root, p.Path); err != nil {
		return Identity{}, nil, err
	}
	if _, err := os.Lstat(p.Path); err == nil {
		id, err := identify(ctx, p.Repo, p.Path)
		if p.Identity.Recorded() {
			if err == nil && id != p.Identity {
				err = fmt.Errorf("%s is a worktree, but not the one created for this workspace", p.Path)
			}
		} else {
			// Not recorded yet: only a run that ended after it wrote the
			// mark and before it recorded the identity leaves ours.
			if err == nil && id.AdminMark != p.Mark {
				err = errors.New("it does not have this workspace's mark")
			}
			if err != nil {
				err = fmt.Errorf("a folder is already at %s, and nothing shows that Cuejack made it for this workspace: %w. %s", p.Path, err, keptFolder)
			}
		}
		if err != nil {
			return Identity{}, nil, err
		}
		return id, nil, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Identity{}, nil, err
	}
	if p.Identity.Recorded() {
		return Identity{}, nil, fmt.Errorf("%s: %w", p.Path, ErrMissing)
	}
	if err := os.MkdirAll(filepath.Dir(p.Path), 0o700); err != nil {
		return Identity{}, nil, err
	}
	if err := addWorktree(ctx, p); err != nil {
		return Identity{}, nil, err
	}
	id, err := identify(ctx, p.Repo, p.Path)
	if err == nil {
		err = atomicfile.Write(filepath.Join(id.AdminDir, markFile), []byte(p.Mark), 0o600)
	}
	if err != nil {
		return Identity{}, nil, fmt.Errorf("Cuejack made the worktree %s, but could not mark it as its own: %w. %s", p.Path, err, keptFolder)
	}
	id.AdminMark = p.Mark
	return id, &Created{Include: include(ctx, p.Repo, p.Path)}, nil
}

// addWorktree creates the workspace's worktree under the repository's lock.
// The plan, recorded in the ledger at delegation when no branch of its name
// existed, says that this workspace creates branch p.Branch at p.Commit;
// this reads the branch exactly first. Absent, `git worktree add -b`
// creates it. Present as a plain branch at p.Commit that no worktree has
// checked out, it is the branch a failed add of this workspace left, and
// the worktree is added on it. Anything else refuses with a *BranchError
// and changes nothing. Nothing here deletes a branch: a failed add leaves
// the branch as git left it.
func addWorktree(ctx context.Context, p Plan) error {
	unlock, _, err := lockRepo(ctx, p.Repo)
	if err != nil {
		return err
	}
	defer unlock()
	ref := "refs/heads/" + p.Branch
	refuse := func(why BranchRefusal, cause error) error {
		return &BranchError{Branch: p.Branch, Reason: why, Cause: redact.Cause(cause)}
	}
	// symbolic-ref -q exits 1, silently, only for a ref that is not
	// symbolic; it sees a dangling symbolic ref, which rev-parse would
	// call absent.
	switch _, err := git(ctx, quickTimeout, p.Repo, "symbolic-ref", "-q", ref); {
	case err == nil:
		return refuse(BranchSymbolic, nil)
	case !exitedWith(err, 1):
		return refuse(BranchUnchecked, err)
	}
	// show-ref --verify takes only the exact ref (rev-parse would also find
	// refs/tags/<ref>); with --quiet it exits 1 only when it is absent.
	_, err = git(ctx, quickTimeout, p.Repo, "show-ref", "--verify", "--quiet", ref)
	switch {
	case exitedWith(err, 1):
		_, err = git(ctx, addTimeout, p.Repo, "worktree", "add", "-b", p.Branch, "--end-of-options", p.Path, p.Commit)
		return err
	case err != nil:
		return refuse(BranchUnchecked, err)
	}
	tip, err := git(ctx, quickTimeout, p.Repo, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	switch {
	case err != nil:
		return refuse(BranchUnchecked, err)
	case tip != p.Commit:
		return refuse(BranchMoved, nil)
	}
	switch out, err := checkedOut(ctx, p.Repo, ref); {
	case err != nil:
		return refuse(BranchUnchecked, err)
	case out:
		return refuse(BranchCheckedOut, nil)
	}
	// git itself refuses a branch another worktree has checked out, so a
	// checkout after the listing fails the add; nothing is forced.
	_, err = git(ctx, addTimeout, p.Repo, "worktree", "add", "--end-of-options", p.Path, p.Branch)
	return err
}

// checkedOut reports whether a worktree of the repository has ref checked
// out, by git's own listing. A listing without the main worktree's entry
// first is no evidence: an error.
func checkedOut(ctx context.Context, repo, ref string) (bool, error) {
	list, err := git(ctx, quickTimeout, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(list, "worktree ") {
		return false, errors.New("git worktree list gave no worktree")
	}
	for _, line := range strings.Split(list, "\n") {
		if line == "branch "+ref {
			return true, nil
		}
	}
	return false, nil
}

// BranchError: Ensure did not add the worktree, because the workspace's
// branch exists in a state that is not the one a failed add of this
// workspace leaves. Nothing was changed.
type BranchError struct {
	Branch string
	Reason BranchRefusal
	// Cause is why git could not check, for BranchUnchecked: a git error's
	// text (subcommand and exit or end), never its stderr.
	Cause string
}

// BranchRefusal is why Ensure did not take an existing branch.
type BranchRefusal string

const (
	BranchMoved      BranchRefusal = "moved"      // not at the plan's commit
	BranchCheckedOut BranchRefusal = "checkedOut" // a worktree has it checked out
	BranchSymbolic   BranchRefusal = "symbolic"   // a symbolic ref, dangling or not
	BranchUnchecked  BranchRefusal = "unchecked"  // git could not read it: unknown, never absent
)

func (e *BranchError) Error() string {
	why := map[BranchRefusal]string{
		BranchMoved:      "it is not at the base commit",
		BranchCheckedOut: "a worktree has it checked out",
		BranchSymbolic:   "it is a symbolic ref",
		BranchUnchecked:  "git could not check it: " + e.Cause,
	}[e.Reason]
	return "branch " + e.Branch + " exists and is not taken for this workspace: " + why + "; nothing was changed"
}

func (e *BranchError) Describe() string { return e.Error() }

// Created is what Ensure did besides creating a worktree: what its
// .worktreeinclude copied and skipped, "" for nothing.
type Created struct {
	Include string
}

// Check verifies that the recorded worktree is still there and is still the
// one created for the workspace, before the executor works in it.
func Check(ctx context.Context, p Plan) error {
	if err := checkPath(p.Root, p.Path); err != nil {
		return err
	}
	if _, err := os.Lstat(p.Path); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", p.Path, ErrMissing)
	} else if err != nil {
		return err
	}
	id, err := identify(ctx, p.Repo, p.Path)
	if err != nil {
		return err
	}
	if id != p.Identity {
		return fmt.Errorf("%s is no longer the worktree created for this workspace (its registration is %s)", p.Path, id.AdminDir)
	}
	return nil
}

// checkPath refuses a planned path outside root or with a symbolic link (or
// anything but a directory) in a component below root.
func checkPath(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return fmt.Errorf("%s is not below the worktree root %s", path, root)
	}
	at := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		st, err := os.Lstat(at)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("%s is a symbolic link or not a directory; a worktree path is never redirected", at)
		}
	}
	return nil
}

// identify returns the identity of the linked worktree whose top level is
// path, after checking that it belongs to repo's git directory and that git's
// own link from its admin directory names path.
func identify(ctx context.Context, repo, path string) (Identity, error) {
	out, err := git(ctx, quickTimeout, path, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir", "--show-toplevel")
	if err != nil {
		return Identity{}, fmt.Errorf("%s exists and is not a worktree: %w", path, err)
	}
	parts := strings.Split(out, "\n")
	want, err := commonDir(ctx, repo)
	if err != nil {
		return Identity{}, err
	}
	if len(parts) != 3 || realpath(parts[1]) != want || realpath(parts[2]) != realpath(path) || realpath(parts[0]) == want {
		return Identity{}, fmt.Errorf("%s exists and is not a linked worktree of %s", path, repo)
	}
	admin := realpath(parts[0])
	link, err := os.ReadFile(filepath.Join(admin, "gitdir"))
	if err != nil || realpath(filepath.Dir(strings.TrimSpace(string(link)))) != realpath(path) {
		return Identity{}, fmt.Errorf("the registration of %s does not name it", path)
	}
	return identityOf(admin)
}

func commonDir(ctx context.Context, repo string) (string, error) {
	out, err := git(ctx, quickTimeout, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return realpath(out), nil
}

func realpath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	// A path just removed (a preview racing the cleanup) still compares
	// equal to git's resolved listing through its parent.
	if r, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
		return filepath.Join(r, filepath.Base(p))
	}
	return filepath.Clean(p)
}

// Outcome is what cleanup did with a worktree.
type Outcome struct {
	Removed bool
	// Detail says why a worktree was kept, which ignored files a removal
	// deleted, or that it was already gone.
	Detail string
	// Kept says why it was kept, as typed data: nil when it
	// was removed or was already gone.
	Kept *Kept
	// Sessions are the open sessions of RefusedSession.
	Sessions []OpenSession
	// Branch, after a removal, is the workspace's branch when it was kept
	// for commits the base lacks, or because it or the base changed or git
	// could not check: a later look decides (LookAgain). Zero
	// when it was deleted, gone, symbolic, checked out, in a preview, or
	// when the repository's identity could not be read.
	Branch KeptBranch
	// BranchKept, in a preview of a removal, is why the branch would stay
	// ("kept: ..."); "" when it would be deleted or is gone.
	BranchKept string
}

// KeptBranch is a branch a removal kept for a later look: its tip, and the
// repository it is in, by its key (the realpath of its common directory, as
// Repository) and that directory's inode, so a later look acts only in that
// repository.
type KeptBranch struct {
	Tip, Repository string
	RepositoryInode uint64
}

// Kept is why a worktree was kept: the work in it (Files uncommitted,
// untracked included; StrayCommits on no branch and not in the base;
// Operation, a git operation in progress, such as "a merge"), or a
// Refusal, which no removal by Cuejack overrides; with RefusedSession the work
// in it too.
type Kept struct {
	Files        int    `json:"files,omitempty"`
	StrayCommits int    `json:"strayCommits,omitempty"`
	Operation    string `json:"operation,omitempty"`
	Refusal      string `json:"refusal,omitempty"`
}

// Refusals of Kept: the path is not a plain directory below the root, no
// worktree was recorded, the directory is another worktree, it is locked,
// git could not check it, git refused the removal, the removal was cut
// before it ended, or a session is open in it.
const (
	RefusedPath       = "path"
	RefusedUnrecorded = "unrecorded"
	RefusedIdentity   = "identity"
	RefusedLocked     = "locked"
	RefusedUnchecked  = "unchecked"
	RefusedGit        = "git"
	RefusedCut        = "cut"
	RefusedSession    = "session"
)

// OpenSession is a session that is open in a worktree. Forget: the owner can end
// its entry (cuejack agent forget), for one that never says that it ended.
type OpenSession struct {
	Handle string `json:"handle"`
	Forget bool   `json:"forget,omitempty"`
}

// Handles names the sessions in one line.
func Handles(list []OpenSession) string {
	var out []string
	for _, s := range list {
		out = append(out, s.Handle)
	}
	return strings.Join(out, ", ")
}

// SessionAdvice is what the owner does about the sessions that keep a
// worktree; "" without any.
func SessionAdvice(list []OpenSession) string {
	if len(list) == 0 {
		return ""
	}
	advice, gone := "End session "+Handles(list)+".", "it is"
	if len(list) > 1 {
		advice, gone = "End sessions "+Handles(list)+".", "one is"
	}
	for _, s := range list {
		if s.Forget {
			handle := s.Handle
			if len(list) > 1 {
				handle = "HANDLE"
			}
			return advice + " If " + gone + " long gone: cuejack agent forget " + handle + ` --reason "..."`
		}
	}
	return advice
}

// AtRisk: kept for the work in it, which only the owner's Remove would
// remove.
func (o Outcome) AtRisk() bool {
	return o.Kept != nil && o.Kept.Refusal == "" && *o.Kept != (Kept{})
}

func refused(why, detail string) Outcome {
	return Outcome{Detail: "kept: " + detail, Kept: &Kept{Refusal: why}}
}

// Clean removes the workspace's worktree when no work is at risk: no git
// operation in progress (operation), no
// uncommitted files (untracked included) and no commit reachable from its HEAD
// that neither the base (the recorded base commit or the base ref's current
// tip) nor any local branch contains. Commits on a branch are not at risk:
// removing a worktree never removes a branch. Ignored files are disposable by
// the repository's own declaration, as for git worktree remove; the top-level
// ignored paths a removal deletes are listed in Detail. Otherwise it keeps the
// directory and says why. Nothing is removed unless the worktree is the one
// recorded for the workspace: its path holds no symbolic link and its identity
// (admin directory with its inode and backlink) is the recorded one. A check
// git cannot run also keeps it, with git's reason: keeping is always safe, and
// the outcome is final rather than retried. After a removal the workspace's own
// branch is deleted when the base contains its tip (deleteBranch).
func Clean(ctx context.Context, p Plan) (Outcome, error) {
	return cleanUp(ctx, p, cleanMode)
}

// Preview says what Clean would do now, with the same checks, and changes
// nothing: it neither removes the worktree nor deletes its branch. A kept
// outcome has Clean's detail; a removal is conditional on git's own
// refusals, which only the removal finds ("would be removed if git allows
// it; branch x would be deleted"). Work done after it can change the
// outcome.
func Preview(ctx context.Context, p Plan) (Outcome, error) {
	return cleanUp(ctx, p, previewMode)
}

// Remove is the owner's forced removal of a kept worktree: Clean's checks
// of the path and identity, then `git worktree remove --force` whatever
// work is at risk, which its detail lists. Its branch is deleted only as
// Clean deletes it, so commits on it stay.
func Remove(ctx context.Context, p Plan) (Outcome, error) {
	return cleanUp(ctx, p, forceMode)
}

// mode is what cleanUp does once its checks pass: remove when no work is at
// risk, remove regardless (the owner's force), or only say what Clean would
// do.
type mode int

const (
	cleanMode mode = iota
	forceMode
	previewMode
)

func cleanUp(ctx context.Context, p Plan, m mode) (Outcome, error) {
	if err := checkPath(p.Root, p.Path); err != nil {
		return refused(RefusedPath, err.Error()), nil
	}
	if _, err := os.Lstat(p.Path); errors.Is(err, os.ErrNotExist) {
		if m == previewMode {
			return Outcome{Removed: true, Detail: "the worktree directory is gone"}, nil
		}
		// Nothing to remove; a registration left behind is the owner's.
		return Outcome{Removed: true, Detail: "the worktree directory was already gone; its registration and branch are kept"}, nil
	} else if err != nil {
		return Outcome{}, err
	}
	if !p.Identity.Recorded() {
		return refused(RefusedUnrecorded, "no worktree was recorded as created for this workspace; left untouched"), nil
	}
	out, err := clean(ctx, p, m)
	if err != nil {
		return refused(RefusedUnchecked, "could not check: "+err.Error()), nil
	}
	return out, nil
}

func clean(ctx context.Context, p Plan, m mode) (Outcome, error) {
	force := m == forceMode
	if id, err := identify(ctx, p.Repo, p.Path); err != nil || id != p.Identity {
		return refused(RefusedIdentity, "the directory is no longer the worktree created for this workspace; left untouched"), nil
	}
	// git worktree remove refuses a locked worktree, even with one --force:
	// the lock is the owner's to lift.
	if _, err := os.Lstat(filepath.Join(p.Identity.AdminDir, "locked")); err == nil {
		return refused(RefusedLocked, "the worktree is locked (git worktree lock); left untouched"), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return Outcome{}, err
	}
	// The checks, the removal and the branch's delete hold the repository's
	// lock, so no wait comes between the checks and the removal.
	var common string
	if m != previewMode {
		unlock, key, err := lockRepo(ctx, p.Repo)
		if err != nil {
			return Outcome{}, err
		}
		defer unlock()
		common = key
	}
	status, err := git(ctx, quickTimeout, p.Path, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return Outcome{}, err
	}
	var reasons []string
	risk := Kept{}
	if status != "" {
		risk.Files = strings.Count(status, "\n") + 1
		reasons = append(reasons, plural(risk.Files, "uncommitted file"))
	}
	// Commits that no surviving branch ref holds (held), the
	// recorded base commit never: it is no ref.
	refs, err := refList(ctx, p.Repo)
	if err != nil {
		return Outcome{}, err
	}
	n, err := gitRun(ctx, quickTimeout, p.Path, held(refs), realGraph, "rev-list", "--count", "--stdin", "HEAD")
	if err != nil {
		return Outcome{}, err
	}
	if count, _ := strconv.Atoi(n); count > 0 {
		risk.StrayCommits = count
		reasons = append(reasons, plural(count, "commit")+" on no branch and not in the base")
	}
	var ignored []string
	if len(reasons) == 0 || force {
		if ignored, err = ignoredTopLevel(ctx, p.Path); err != nil {
			return Outcome{}, err
		}
	}
	// A session's directory never goes, the owner's force or not. Asking can take
	// seconds, so the quick check of an operation comes after it.
	var open []OpenSession
	if p.Sessions != nil {
		if open, err = p.Sessions(ctx, p.Path); err != nil {
			return Outcome{}, err
		}
		if len(open) > 0 {
			risk.Refusal = RefusedSession
			reasons = append(reasons, "a session is open in it: "+Handles(open))
		}
	}
	// The last check, right before the removal: git's own removal checks the
	// files again, but not an operation.
	if risk.Operation, err = operation(p.Identity.AdminDir); err != nil {
		return Outcome{}, err
	}
	if risk.Operation != "" {
		reasons = append(reasons, risk.Operation+" in progress")
	}
	if len(reasons) > 0 && !force || risk.Refusal != "" {
		return Outcome{Detail: "kept: " + strings.Join(reasons, ", "), Kept: &risk, Sessions: open}, nil
	}
	if m == previewMode {
		// git may still refuse, as for a worktree with submodules.
		branch, end, tip := deleteBranch(ctx, p, true, "")
		out := Outcome{Removed: true, Detail: withIgnored("would be removed if git allows it", ignored) + "; branch " + p.Branch + " " + branch}
		if end != branchDeleted && (tip != "" || end == branchUnknown) {
			out.BranchKept = branch
		}
		return out, nil
	}
	// Clean never forces: git refuses itself if anything changed since the
	// check. Only the owner's Remove does.
	args := []string{"worktree", "remove", "--end-of-options", p.Path}
	if force {
		args = []string{"worktree", "remove", "--force", "--end-of-options", p.Path}
	}
	if _, err := git(ctx, removeTimeout, p.Repo, args...); err != nil {
		if cut(err) {
			// Git deletes the tree before its registration: part of it
			// can be gone. Nothing finishes it on its own.
			return refused(RefusedCut, "the removal was cut before it ended ("+err.Error()+
				"); the directory may be partly deleted; the owner's forced close (cuejack workspace close --force) finishes it"), nil
		}
		return refused(RefusedGit, err.Error()), nil
	}
	detail := "removed"
	if force {
		detail = "removed by the owner's force"
		if len(reasons) > 0 {
			detail += ", with " + strings.Join(reasons, ", ")
		}
	}
	branch, end, tip := deleteBranch(ctx, p, false, "")
	out := Outcome{Removed: true, Detail: withIgnored(detail, ignored) + "; branch " + p.Branch + " " + branch}
	if (end == branchAgain || end == branchUnknown) && tip != "" {
		// A later look decides, in this repository only.
		if ino, err := inode(common); err == nil {
			out.Branch = KeptBranch{Tip: tip, Repository: common, RepositoryInode: ino}
		}
	}
	return out, nil
}

// cut reports that git was ended rather than exiting by itself: its bound,
// the caller's end or a signal.
func cut(err error) bool {
	e, ok := errors.AsType[*gitError](err)
	return ok && (e.end == endTimeout || e.end == endCaller || (e.end == endExit && e.exit == -1))
}

// withIgnored adds to a removal's detail the ignored files it deletes.
func withIgnored(detail string, ignored []string) string {
	if len(ignored) > 0 {
		detail += " with its ignored files: " + strings.Join(ignored, ", ")
	}
	return detail
}

// plainBranch is the one notion of a ref that holds commits: a branch,
// refs/heads/… or refs/remotes/…, that git lists under exactly that name
// and that is not symbolic. Its listed value holds the commits it reaches,
// loose or packed; a bare commit id holds nothing.
func plainBranch(name string, e refEntry) bool {
	return (strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/remotes/")) && e.symref == ""
}

// held is rev-list's stdin that leaves out every commit a plain branch
// holds: one "^oid" line per plain branch.
func held(refs map[string]refEntry) string {
	var b strings.Builder
	for name, e := range refs {
		if plainBranch(name, e) {
			b.WriteString("^" + e.oid + "\n")
		}
	}
	return b.String()
}

// beforeDelete runs between the containment check and the deletion of a
// branch; tests set it to move the branch.
var beforeDelete = func() {}

// branchEnd is what deleteBranch found, as typed data.
type branchEnd int

const (
	branchDeleted branchEnd = iota // deleted; in a preview, would be
	branchAgain                    // kept with commits the proof lacks, or changed during the delete: a later look decides
	branchDone                     // gone, symbolic, moved or checked out: no look decides it again
	branchUnknown                  // git could not check
)

// deleteBranch deletes the branch named for the workspace, after its worktree
// was removed, when every condition of an allow-list holds,
// and says what it did; anything else keeps it. It never uses git branch
// -d, which compares with the main checkout's HEAD. The conditions:
//
//   - A merge is proved only by refs that the delete's transaction
//     verifies by name and OID; no bare commit counts (not the recorded
//     base commit, not a default base given as a hex).
//   - The OID git lists under the branch's exact name, the OID a
//     lookup of that name gives, and the recorded tip agree.
//   - A proof ref is a branch (refs/heads/ or refs/remotes/), the one
//     git itself resolves the name to, listed under exactly that name, not
//     symbolic, with its listed OID the lookup's, and not the branch.
//   - The branch's name is ASCII.
//   - No other listed ref and no worktree's branch equals the
//     branch's name under a simple case fold (strings.EqualFold).
//   - Every other worktree names a branch git lists under exactly
//     that name, and none names this one.
//
// The first two conditions protect commits, with no knowledge of the file
// system's aliases: git locks each ref of a transaction by its name, so a
// proof ref that is an alias of the branch collides with the delete's lock
// and git refuses; a delete removes the loose file the name resolves to
// (whose value is the agreed tip) and the packed entry of exactly that
// name. With want (a later look) the tip must still be the recorded one; at
// a close it is the one listed now. It also returns the tip it read, ""
// when none.
func deleteBranch(ctx context.Context, p Plan, preview bool, want string) (string, branchEnd, string) {
	ref := "refs/heads/" + p.Branch
	if !plainName(p.Branch) {
		return "kept: its name is not plain ASCII, which Cuejack does not judge", branchDone, ""
	}
	refs, err := refList(ctx, p.Repo)
	if err != nil {
		return "kept: could not check: " + err.Error(), branchUnknown, ""
	}
	tip, err := lookup(ctx, p.Repo, ref)
	switch {
	case exitedWith(err, 1):
		return "already gone", branchDone, ""
	case err != nil:
		return "kept: could not check: " + err.Error(), branchUnknown, ""
	}
	e, ok := refs[ref]
	switch {
	case ok && e.symref != "":
		return "kept: it is a symbolic ref", branchDone, ""
	case !ok:
		return "kept: git lists it under another spelling", branchDone, tip
	case want != "" && e.oid != want:
		return "kept: it moved after the cleanup", branchDone, e.oid
	case e.oid != tip:
		// Another spelling's loose file shadows the stored branch; that
		// ref can go.
		return "kept: git stores and resolves it differently", branchAgain, e.oid
	}
	for name := range refs {
		if name != ref && strings.EqualFold(name, ref) {
			return "kept: another ref has its name in another case", branchAgain, tip
		}
	}
	// The proof: the base ref, then the default base when that is not
	// enough; each accepted proof ref is verified by the delete.
	// Each configured candidate gets a state (proofState); the wait ends
	// for good only when every one is proofNever.
	var not, verify, names, refused []string
	waits := false // a candidate that cannot prove now but can later
	count := func() (int, error) {
		n, err := graph(ctx, p.Repo, append([]string{"rev-list", "--count", tip, "--not"}, not...)...)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(n)
	}
	add := func(name, shown string) (bool, error) {
		r, state, why, err := proofRef(ctx, p.Repo, refs, name, ref)
		switch {
		case err != nil:
			return false, err
		case state != proofProves:
			refused, waits = append(refused, shown+" "+why), waits || state == proofCannotNow
			return false, nil
		case slices.Contains(verify, "verify "+r.full+" "+r.oid+"\n"):
			return false, nil // the same ref as the base: counted once
		}
		not, names = append(not, r.oid), append(names, shown)
		verify = append(verify, "verify "+r.full+" "+r.oid+"\n")
		return true, nil
	}
	n, merged := -1, ""
	if p.BaseRef != "" {
		ok, err := add(p.BaseRef, strings.TrimPrefix(p.BaseRef, "refs/heads/"))
		if err != nil {
			return "kept: could not check: " + err.Error(), branchUnknown, tip
		}
		if ok {
			if n, err = count(); err != nil {
				return "kept: could not check: " + err.Error(), branchUnknown, tip
			}
		}
	}
	if def := p.DefaultBase; n != 0 && def != "" {
		ok, err := add(def, def)
		if err != nil {
			return "kept: could not check: " + err.Error(), branchUnknown, tip
		}
		if ok {
			if n, err = count(); err != nil {
				return "kept: could not check: " + err.Error(), branchUnknown, tip
			}
			if n == 0 {
				merged = ": merged into " + def
			}
		}
	}
	switch {
	case len(not) == 0 && len(refused) == 0:
		// Neither a base ref (the base was a commit) nor a default base:
		// nothing in the repository can come to prove it.
		return "kept: no base is configured to prove the merge", branchDone, tip
	case len(not) == 0 && !waits:
		return "kept: no branch proves the merge: " + strings.Join(refused, "; "), branchDone, tip
	case len(not) == 0:
		return "kept: no branch proves the merge now: " + strings.Join(refused, "; "), branchAgain, tip
	case n > 0:
		return "kept: " + plural(n, "commit") + " not in " + strings.Join(names, " or "), branchAgain, tip
	}
	list, err := git(ctx, quickTimeout, p.Repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "kept: could not check: " + err.Error(), branchUnknown, tip
	}
	// Every worktree that names a branch; a detached one names none, so it
	// cannot hold this branch checked out. The workspace's own worktree is
	// gone after a removal; a preview skips it, since the removal comes
	// first. A later look skips nothing: a new worktree can be at the same
	// path. A checkout can end, so each of these waits.
	own := false
	for _, line := range strings.Split(list, "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			own = preview && realpath(path) == realpath(p.Path)
		}
		name, ok := strings.CutPrefix(line, "branch ")
		switch {
		case !ok || own:
		case name == ref:
			return "kept: checked out in another worktree", branchAgain, tip
		case strings.EqualFold(name, ref):
			return "kept: another worktree names it in another case", branchAgain, tip
		default:
			if _, ok := refs[name]; !ok {
				// An unborn branch, an alias spelling or a ref gone since.
				return "kept: another worktree names a branch that git does not list under that name", branchAgain, tip
			}
		}
	}
	if preview {
		return "would be deleted" + merged, branchDeleted, tip
	}
	beforeDelete()
	tx := "start\n" + strings.Join(verify, "") + "option no-deref\ndelete " + ref + " " + tip + "\ncommit\n"
	if _, err := gitInput(ctx, quickTimeout, p.Repo, tx, "update-ref", "--stdin"); err != nil {
		return "kept: it or the base changed during cleanup", branchAgain, tip
	}
	return "deleted" + merged, branchDeleted, tip
}

// plainName reports whether a branch name is printable ASCII.
func plainName(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] < 0x21 || name[i] > 0x7e {
			return false
		}
	}
	return name != ""
}

// refEntry is a ref as git lists it: its OID and, for a symbolic ref, the
// ref it names.
type refEntry struct{ oid, symref string }

// refList is every ref git lists, by the name it stores (for-each-ref
// prints the stored spelling, loose or packed). Its size is the number of
// refs; the read has the bound of every git call (quickTimeout).
func refList(ctx context.Context, repo string) (map[string]refEntry, error) {
	out, err := git(ctx, quickTimeout, repo, "for-each-ref", "--format=%(objectname)%09%(symref)%09%(refname)")
	if err != nil {
		return nil, err
	}
	refs := map[string]refEntry{}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 {
			return nil, errors.New("git for-each-ref printed an unexpected line")
		}
		refs[f[2]] = refEntry{oid: f[0], symref: f[1]}
	}
	return refs, nil
}

// lookup is the OID git resolves name to; git's own exit 1 when it names
// nothing.
func lookup(ctx context.Context, repo, name string) (string, error) {
	return graph(ctx, repo, "rev-parse", "--verify", "--quiet", "--end-of-options", name)
}

// proofRead is an accepted proof ref: its full name and OID.
type proofRead struct{ full, oid string }

// proofState is what a configured proof candidate (the base ref, the
// default base) is now: it proves, it cannot now but can become a proof by
// ordinary repository activity (absent: a fetch or a branch creation brings
// it; shadowed or unlisted: the other ref can go), or it never can (its
// name is no branch, or is the branch itself).
type proofState int

const (
	proofProves proofState = iota
	proofCannotNow
	proofNever
)

// proofRef reads the proof ref name. git resolves the name itself
// (rev-parse --symbolic-full-name); the ref counts only when that is
// refs/heads/<name> or refs/remotes/<name> for a short name, or the name
// itself for a full one under refs/heads/ or refs/remotes/; a symbolic ref
// resolves to its target, so it never matches. The ref must be a plain
// branch (plainBranch) listed under exactly that name with the listed OID
// the lookup's, and must not be the branch. Its state (proofState) and,
// when it does not prove, why: a name that names nothing now is absent,
// proofCannotNow; a short name that another ref of the same name shadows (a
// tag beside origin/dev), or a branch whose loose alias spelling shadows
// its stored value, is proofCannotNow; a name that is itself no branch (a
// tag, a root ref, HEAD, a hex, a symbolic ref) or the branch itself is
// proofNever.
func proofRef(ctx context.Context, repo string, refs map[string]refEntry, name, branch string) (r proofRead, state proofState, why string, err error) {
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, "\x00\n") {
		return proofRead{}, proofNever, "is not a branch", nil
	}
	oid, err := lookup(ctx, repo, name)
	switch {
	case exitedWith(err, 1):
		return proofRead{}, proofCannotNow, "is absent", nil
	case err != nil:
		return proofRead{}, 0, "", err
	}
	full, err := git(ctx, quickTimeout, repo, "rev-parse", "--symbolic-full-name", name)
	if err != nil {
		return proofRead{}, 0, "", err
	}
	short := !strings.HasPrefix(name, "refs/")
	branchRef := strings.HasPrefix(full, "refs/heads/") || strings.HasPrefix(full, "refs/remotes/")
	switch {
	case !short && !strings.HasPrefix(name, "refs/heads/") && !strings.HasPrefix(name, "refs/remotes/"):
		return proofRead{}, proofNever, "is not a branch", nil
	case !short && full != name:
		return proofRead{}, proofNever, "is not a branch", nil // symbolic
	case short && (!branchRef || (full != "refs/heads/"+name && full != "refs/remotes/"+name)):
		for _, c := range []string{"refs/heads/" + name, "refs/remotes/" + name} {
			if e, ok := refs[c]; ok && plainBranch(c, e) {
				return proofRead{}, proofCannotNow, "is shadowed by another ref of that name", nil
			}
		}
		return proofRead{}, proofNever, "is not a branch", nil
	}
	e, ok := refs[full]
	switch {
	case full == branch:
		return proofRead{}, proofNever, "is the branch itself", nil
	case !ok || !plainBranch(full, e) || e.oid != oid:
		// Resolved through another spelling, or shadowed by one.
		return proofRead{}, proofCannotNow, "is not listed as that branch", nil
	}
	return proofRead{full: full, oid: oid}, proofProves, "", nil
}

// Look is what a later look at a kept branch did: Deleted, or Again when a
// later look must decide (its commits are not all in the base yet, or git
// could not check); neither when nothing ever will (the branch is gone,
// moved, symbolic or checked out). Detail says which.
type Look struct {
	Deleted, Again bool
	Detail         string
}

// LookAgain looks again at the workspace's branch, which the cleanup kept
// (Outcome.Branch). Under the repository's lock it first checks
// that the repository at p.Repo is the one the cleanup recorded, by its key
// and its common directory's inode: another one (a repository made or
// linked at the path since) is not this branch's, and no later look acts
// there (neither Again nor Deleted); an identity git or the file system
// cannot read is unknown: Again. Then it runs the close's own proof
// (deleteBranch) and deletes the branch only while it is still a plain ref
// at the recorded tip, checked out nowhere, with every commit in the base.
func LookAgain(ctx context.Context, p Plan, k KeptBranch) Look {
	unlock, common, err := lockRepo(ctx, p.Repo)
	if err != nil {
		return Look{Again: true, Detail: "branch " + p.Branch + " kept: could not check: " + err.Error()}
	}
	defer unlock()
	ino, err := inode(common)
	if err != nil {
		return Look{Again: true, Detail: "branch " + p.Branch + " kept: could not check: " + redact.Cause(err)}
	}
	if common != k.Repository || ino != k.RepositoryInode {
		return Look{Detail: "branch " + p.Branch + " kept: the repository is no longer the one the cleanup recorded"}
	}
	detail, end, _ := deleteBranch(ctx, p, false, k.Tip)
	return Look{Deleted: end == branchDeleted, Again: end == branchAgain || end == branchUnknown, Detail: "branch " + p.Branch + " " + detail}
}

// ignoredTopLevel lists the top-level paths of the ignored files in dir, at
// most 20 and a count of the rest.
func ignoredTopLevel(ctx context.Context, dir string) ([]string, error) {
	out, err := git(ctx, quickTimeout, dir, "status", "--porcelain", "-z", "--ignored", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var list []string
	for _, entry := range strings.Split(out, "\x00") {
		name, ok := strings.CutPrefix(entry, "!! ")
		if !ok {
			continue
		}
		top, _, _ := strings.Cut(strings.TrimSuffix(name, "/"), "/")
		if !seen[top] {
			seen[top] = true
			list = append(list, top)
		}
	}
	sort.Strings(list)
	if len(list) > 20 {
		list = append(list[:20], fmt.Sprintf("and %d more", len(list)-20))
	}
	return list, nil
}

func exists(ctx context.Context, dir, ref string) bool {
	_, err := git(ctx, quickTimeout, dir, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// CheckBranch reports whether git accepts name as a new branch name
// (`git check-ref-format --branch`).
func CheckBranch(ctx context.Context, repo, name string) bool {
	out, err := git(ctx, quickTimeout, repo, "check-ref-format", "--branch", name)
	return err == nil && out == name
}

// BranchExists reports whether the repository has the local branch.
func BranchExists(ctx context.Context, repo, branch string) bool {
	return exists(ctx, repo, "refs/heads/"+branch)
}

// headTimeout bounds one branch head read, which a listing runs per branch.
var headTimeout = 5 * time.Second

// Head is the commit the repository's local branch points at, as git reads
// it now. An error is unknown, never a head.
func Head(ctx context.Context, repo, branch string) (string, error) {
	return git(ctx, headTimeout, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}")
}

// IsCommit reports whether sha is itself a commit object in the repository
// holding dir: ^{commit} peels an annotated tag, so the commit it resolves
// to must be sha. An error is unknown, never an answer: dir outside git,
// git missing, a timeout.
func IsCommit(ctx context.Context, dir, sha string) (bool, error) {
	commit, err := git(ctx, headTimeout, dir, "rev-parse", "--verify", "--quiet", sha+"^{commit}")
	ok, err := answer(commit, err)
	return ok && commit == sha, err
}

// InHistory reports whether commit is tip or one of its ancestors in the
// repository holding dir, on the real commit graph (realGraph), as the
// cleanup judges it. An error is unknown, as for IsCommit; a commit
// git does not have is an error too.
func InHistory(ctx context.Context, dir, commit, tip string) (bool, error) {
	return answer(gitRun(ctx, headTimeout, dir, "", realGraph, "merge-base", "--is-ancestor", commit, tip))
}

// DefaultBranch is the repository's default branch for a caller without a
// recorded default base: the branch that origin/HEAD names, else the one that
// repo has checked out; "" when git names none. When the local branch and
// origin's differ, it is the one that has the other's commits: a merge can be
// on either side first.
func DefaultBranch(ctx context.Context, repo string) string {
	const origin = "refs/remotes/origin/"
	remote, err := git(ctx, headTimeout, repo, "symbolic-ref", "-q", origin+"HEAD")
	name, ok := strings.CutPrefix(remote, origin)
	if err != nil || !ok {
		name, _, _ = DirectoryHead(ctx, repo)
		return name
	}
	if behind, err := InHistory(ctx, repo, "refs/heads/"+name, remote); err != nil || !behind {
		if BranchExists(ctx, repo, name) {
			return name
		}
	}
	return "origin/" + name
}

// Merged reports whether p's base branch, or else its default base, has commit.
// The default base counts as it does for the branch's deletion (proofRef). An
// error is unknown: neither proves the merge, and git could not check one.
func Merged(ctx context.Context, p Plan, commit string) (bool, error) {
	var base error
	if p.BaseRef != "" {
		ok, err := InHistory(ctx, p.Repo, commit, p.BaseRef)
		if ok || p.DefaultBase == "" {
			return ok, err
		}
		base = err
	}
	if p.DefaultBase == "" {
		return false, nil
	}
	refs, err := refList(ctx, p.Repo)
	if err != nil {
		return false, err
	}
	r, state, _, err := proofRef(ctx, p.Repo, refs, p.DefaultBase, "refs/heads/"+p.Branch)
	if err != nil || state != proofProves {
		return false, cmp.Or(err, base)
	}
	ok, err := InHistory(ctx, p.Repo, commit, r.oid)
	if ok {
		return true, nil
	}
	return false, cmp.Or(err, base)
}

// answer is a yes or no question to git: exit 0 is yes, git's own exit 1
// is no, anything else is unknown.
func answer(_ string, err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case exitedWith(err, 1):
		return false, nil
	}
	return false, err
}

// DirectoryHead reads the checkout at dir now: the branch its HEAD names
// ("" when detached) and HEAD's commit. ErrNotRepo needs git's own answer
// on an existing directory: "not a git repository", or that it is not in a
// work tree. Detached needs symbolic-ref's exit 1. Every other failure (a
// missing directory, a timeout, another exit) is an error: unknown, never a
// head.
func DirectoryHead(ctx context.Context, dir string) (branch, commit string, _ error) {
	if st, err := os.Stat(dir); err != nil {
		return "", "", fmt.Errorf("directory unreadable: %w", err)
	} else if !st.IsDir() {
		return "", "", fmt.Errorf("not a directory: %s", dir)
	}
	inside, err := git(ctx, headTimeout, dir, "rev-parse", "--is-inside-work-tree")
	switch {
	case err == nil && inside == "false", notRepo(err):
		return "", "", fmt.Errorf("%w: %s", ErrNotRepo, dir)
	case err != nil:
		return "", "", err
	case inside != "true":
		return "", "", fmt.Errorf("git rev-parse: unexpected answer %q", inside)
	}
	if commit, err = git(ctx, headTimeout, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return "", "", err
	}
	// symbolic-ref -q exits 1, silently, only when HEAD is detached.
	switch ref, err := git(ctx, headTimeout, dir, "symbolic-ref", "-q", "HEAD"); {
	case err == nil:
		branch = strings.TrimPrefix(ref, "refs/heads/")
	case !exitedWith(err, 1):
		return "", "", err
	}
	return branch, commit, nil
}

// RepoName is the name of the repository holding dir: the directory of its
// main checkout (the parent of a .git common dir), or a bare repository's
// directory without ".git"; "" when dir is not in a repository.
func RepoName(ctx context.Context, dir string) string {
	common, err := commonDir(ctx, dir)
	if err != nil {
		return ""
	}
	if filepath.Base(common) == ".git" {
		common = filepath.Dir(common)
	}
	return strings.TrimSuffix(filepath.Base(common), ".git")
}

// Repository is the repository key of dir: the git common dir of the
// repository holding it, which its main checkout, its linked worktrees and
// Cuejack's context worktrees share, or dir's realpath outside git. It runs
// git once; the roster computes it at registration, never per listing.
func Repository(ctx context.Context, dir string) string {
	if common, err := commonDir(ctx, dir); err == nil {
		return common
	}
	return realpath(dir)
}

// IsGitDir reports whether path is a Git directory (a common dir, a bare
// repository or a separate git dir) by the layout Git itself checks: a HEAD
// file and objects and refs directories. It runs no git, so a status
// snapshot can call it for every repository key it shows.
func IsGitDir(path string) bool {
	if head, err := os.Stat(filepath.Join(path, "HEAD")); err != nil || !head.Mode().IsRegular() {
		return false
	}
	for _, dir := range []string{"objects", "refs"} {
		if info, err := os.Stat(filepath.Join(path, dir)); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// IsGitCheckout reports positive Git evidence at a checkout's top, including
// linked and separate git directories. It reads files only, as Checkout does.
func IsGitCheckout(top string) bool {
	admin, ok := checkoutGitDir(top)
	if !ok {
		return false
	}
	if b, err := os.ReadFile(filepath.Join(admin, "commondir")); err == nil {
		common := strings.TrimSpace(string(b))
		if common == "" {
			return false
		}
		if !filepath.IsAbs(common) {
			common = filepath.Join(admin, common)
		}
		return IsGitDir(common)
	}
	return IsGitDir(admin)
}

// IsMainCheckout reports whether dir's own .git entry names the repository's
// common directory. A linked worktree names its own admin directory instead.
// This also handles separate git directories and submodules, without running git.
// Missing or unreadable metadata is not evidence of a main checkout.
func IsMainCheckout(repository, dir string) bool {
	if repository == "" || dir == "" {
		return false
	}
	gitDir, ok := checkoutGitDir(dir)
	if !ok {
		return false
	}
	// File identity, not path strings: a case alias of the same directory
	// (macOS) names it too.
	admin, err := os.Stat(gitDir)
	if err != nil {
		return false
	}
	common, err := os.Stat(repository)
	return err == nil && os.SameFile(admin, common)
}

func checkoutGitDir(top string) (string, bool) {
	// A gitdir file's relative link is based at the real checkout, not at
	// the parent of a symlink through which the owner opened it.
	resolved, err := filepath.EvalSymlinks(top)
	if err != nil {
		return "", false
	}
	top = resolved
	gitPath := filepath.Join(top, ".git")
	fi, err := os.Stat(gitPath)
	if err != nil {
		return "", false
	}
	if fi.IsDir() {
		return gitPath, true
	}
	b, err := os.ReadFile(gitPath)
	link, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok || link == "" {
		return "", false
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(top, link)
	}
	return link, true
}

func headBranch(gitDir string) string {
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(head, "ref: "); ok {
		return strings.TrimPrefix(ref, "refs/heads/")
	}
	if len(head) >= 12 {
		return head[:12]
	}
	return ""
}

// Vanished reports that a workspace's worktree directory and its branch
// were both removed outside Cuejack. It needs positive proof: path does not
// exist, and the reference store of the repository that owns the branch is
// found and readable and holds the branch neither as a loose ref nor in
// packed-refs. That repository's common dir is the parent of the recorded
// admin directory's worktrees directory (<common>/worktrees/<id>), so it
// is found even when the checkout the work was delegated from is gone;
// without an admin directory it is the common dir of repo. It reads files
// only and never runs git, so a status read can call it. Whenever it
// cannot tell it answers false: a path it cannot stat, a common dir that
// is missing (a moved or removed repository) or has no HEAD and refs, a
// reftable store, or a ref it cannot read.
func Vanished(repo, adminDir, path, branch string) bool {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	common, ok := ownerCommonDir(repo, adminDir)
	if !ok || !refStore(common) {
		return false
	}
	ref := "refs/heads/" + branch
	if _, err := os.Lstat(filepath.Join(common, filepath.FromSlash(ref))); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	packed, err := os.ReadFile(filepath.Join(common, "packed-refs"))
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for _, line := range strings.Split(string(packed), "\n") {
		if _, name, ok := strings.Cut(strings.TrimSpace(line), " "); ok && name == ref {
			return false
		}
	}
	return true
}

// ownerCommonDir is the common dir of the repository that owns a
// workspace's branch: from its admin directory when one was recorded, else
// from repo's .git.
func ownerCommonDir(repo, adminDir string) (string, bool) {
	if adminDir != "" {
		worktrees := filepath.Dir(adminDir)
		if filepath.Base(worktrees) != "worktrees" {
			return "", false
		}
		return filepath.Dir(worktrees), true
	}
	return commonDirOf(repo)
}

// refStore reports that common is a git common dir whose files-backend
// reference store can be read: a HEAD file, a refs directory, no reftable.
func refStore(common string) bool {
	head, err := os.Stat(filepath.Join(common, "HEAD"))
	if err != nil || !head.Mode().IsRegular() {
		return false
	}
	refs, err := os.Stat(filepath.Join(common, "refs"))
	if err != nil || !refs.IsDir() {
		return false
	}
	if _, err := os.Lstat(filepath.Join(common, "reftable")); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	return true
}

// commonDirOf reads the git common dir of the work tree top: its .git
// directory, or for a linked worktree the commondir its .git file leads to.
func commonDirOf(top string) (string, bool) {
	gitPath := filepath.Join(top, ".git")
	fi, err := os.Stat(gitPath)
	if err != nil {
		return "", false
	}
	if fi.IsDir() {
		return gitPath, true
	}
	b, err := os.ReadFile(gitPath)
	link, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
	if err != nil || !ok {
		return "", false
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(top, link)
	}
	c, err := os.ReadFile(filepath.Join(link, "commondir"))
	if err != nil {
		return "", false
	}
	common := strings.TrimSpace(string(c))
	if !filepath.IsAbs(common) {
		common = filepath.Join(link, common)
	}
	return filepath.Clean(common), true
}
