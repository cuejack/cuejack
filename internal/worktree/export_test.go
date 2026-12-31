package worktree

import (
	"context"
	"time"
)

// SetBeforeDelete sets the hook that runs between a branch's containment
// check and its deletion, and restores it with the returned function.
func SetBeforeDelete(f func()) (restore func()) {
	old := beforeDelete
	beforeDelete = f
	return func() { beforeDelete = old }
}

// SetLockWait sets the hook that runs when a git command that changes a
// repository's worktrees has to wait for its lock, and restores it with the
// returned function.
func SetLockWait(f func()) (restore func()) {
	old := lockWait
	lockWait = f
	return func() { lockWait = old }
}

// SetHeadTimeout sets the bound of a head read, and restores it with the
// returned function.
func SetHeadTimeout(d time.Duration) (restore func()) {
	old := headTimeout
	headTimeout = d
	return func() { headTimeout = old }
}

// SetIncludeLimit sets the copy limit of .worktreeinclude, and restores it
// with the returned function.
func SetIncludeLimit(files int, bytes int64) (restore func()) {
	old := includeLimit
	includeLimit.files, includeLimit.bytes = files, bytes
	return func() { includeLimit = old }
}

// IncludeReport is the report of the cloned, copied and skipped
// ("path: why") entries.
func IncludeReport(cloned, copied, skipped []string) string {
	return includeReport{cloned: cloned, copied: copied, skipped: skipped}.String()
}

// SetClone sets how an entry is cloned, and restores it with the returned
// function.
func SetClone(f func(ctx context.Context, from, to string) error) (restore func()) {
	old := clone
	clone = f
	return func() { clone = old }
}

// NoClone makes include clone nothing, so it copies within the limit, and
// restores it with the returned function.
func NoClone() (restore func()) {
	return SetClone(func(context.Context, string, string) error { return notCloneable("fixture: no clone") })
}

// Cloneable says why include cannot clone within dir, "" when it can.
func Cloneable(dir string) string {
	_, why := cloneCommand(dir, dir)
	return why
}

// SetCloneTimeout sets the bound of all clones of one worktree, and
// restores it with the returned function.
func SetCloneTimeout(d time.Duration) (restore func()) {
	old := cloneTimeout
	cloneTimeout = d
	return func() { cloneTimeout = old }
}

// IncludeNoteMax is the report's cap in bytes.
const IncludeNoteMax = includeNoteMax

// CopyEntry copies rel from src to dst with what is left of the limit.
func CopyEntry(src, dst, rel string, files int, bytes int64) error {
	return copyEntry(src, dst, rel, &budget{files, bytes})
}

// ErrGrew: a copy went over what was left of the limit.
var ErrGrew = errGrew

// SetRemoveAll sets how a failed entry's partial copy is removed, and
// restores it with the returned function.
func SetRemoveAll(f func(string) error) (restore func()) {
	old := removeAll
	removeAll = f
	return func() { removeAll = old }
}

// SetBeforeOpen sets the hook that runs between readRegular's checks and
// its open, and restores it with the returned function.
func SetBeforeOpen(f func()) (restore func()) {
	old := beforeOpen
	beforeOpen = f
	return func() { beforeOpen = old }
}

// SetScanBounds sets the leftover scan's deadline and git output bound,
// and restores them with the returned function.
func SetScanBounds(scan time.Duration, output int) (restore func()) {
	oldScan, oldOutput := scanTime, gitOutput
	scanTime, gitOutput = scan, output
	return func() { scanTime, gitOutput = oldScan, oldOutput }
}

// ParseWorktreeList is parseWorktreeList with each record's path.
func ParseWorktreeList(b []byte) ([]string, error) {
	list, err := parseWorktreeList(b)
	var paths []string
	for _, l := range list {
		paths = append(paths, l.path)
	}
	return paths, err
}

// SetRemoveTimeout sets the bound of git worktree remove, and restores it
// with the returned function.
func SetRemoveTimeout(d time.Duration) (restore func()) {
	old := removeTimeout
	removeTimeout = d
	return func() { removeTimeout = old }
}

// SetEUID sets the user Checkout compares owners with, and restores it
// with the returned function.
func SetEUID(uid int) (restore func()) {
	old := euid
	euid = func() int { return uid }
	return func() { euid = old }
}

// HoldRepo takes the lock of the repository at repo (lockRepo).
func HoldRepo(ctx context.Context, repo string) (release func(), _ error) {
	release, _, err := lockRepo(ctx, repo)
	return release, err
}

// SetUnsavedTime sets the bound of Unsaved.
func SetUnsavedTime(d time.Duration) (restore func()) {
	old := unsavedTime
	unsavedTime = d
	return func() { unsavedTime = old }
}
