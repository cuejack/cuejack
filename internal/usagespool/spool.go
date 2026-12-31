// Package usagespool is the spool of token usage reports: a directory
// under the agent directory where a harness's hook command publishes one
// report a file, and the daemon's timer, the only sender, drains them into
// the ledger. The hook
// needs no socket; no post races a drain. The package knows files only:
// what a body means and where it goes is the Applier's (the service).
package usagespool

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Bounds of the spool.
const (
	// Name is the spool directory's name in the agent directory.
	Name = "usage-spool"
	// MaxEntries and MaxBytes bound the whole directory, temporary files
	// and flags included. A publisher that finds it full writes no item.
	MaxEntries = 512
	MaxBytes   = 1 << 20
	// MaxFile bounds one report file.
	MaxFile = 2 << 10
	// MaxFlag bounds a flag's content, the session key.
	MaxFlag = 256
	// PassEntries bounds one drain pass; the next pass continues. After
	// PassTime a pass starts no entry; the entry in progress finishes
	// (its ledger lock wait is the ledger's busy timeout).
	PassEntries = 256
	PassTime    = 2 * time.Second
	// Interval is the time between two passes: the next drain
	// opportunity, not an end-to-end bound.
	Interval = 15 * time.Second
	// TempAge is the age after which a temporary file is a dead
	// publisher's and is removed.
	TempAge = 60 * time.Second
	// ReportWait is how long a report waits for its session or load to
	// register before it is refused for that: a first turn can
	// end before its session's registration lands, and a daemon that
	// starts drains before its sessions register again (a Mod's retry wait
	// is at most 30 s).
	ReportWait = 60 * time.Second
	// LostAny is the one flag of a loss that had no room for its own.
	LostAny = "lost-any"
)

// Dir is the spool directory of a state directory.
func Dir(state string) string { return filepath.Join(state, "agent", Name) }

var (
	reportName = regexp.MustCompile(`^[0-9a-f]{32}\.json$`)
	tempName   = regexp.MustCompile(`^tmp-[0-9a-f]{32}$`)
	flagName   = regexp.MustCompile(`^lost-[0-9a-f]{32}$`)
)

// FlagName is the loss flag of a session: one per series. Its content is
// the session key.
func FlagName(session string) string {
	sum := sha256.Sum256([]byte(session))
	return "lost-" + hex.EncodeToString(sum[:16])
}

// ErrFull says that a publisher found the spool full: the item was not
// written and its loss is declared by a flag.
var ErrFull = errors.New("the usage spool is full; the loss is flagged")

// Publish writes one report body, verbatim: the producer builds it from an
// allowlist of fields, never from a raw hook envelope. Every entry it
// makes, a report or a loss flag, is published the same way (publish):
// written to tmp-<nonce> and synced, renamed to its final name, then the
// directory synced, so a final name is visible only with its whole content.
// A crash before the directory's sync can leave nothing. A spool over its
// bounds gets no item: the session's loss flag is made sure to exist
// (holding the session key), or, with no room for it, the one flag
// lost-any; the result is ErrFull. Concurrent publishers can pass the
// bounds by their number. The caller bounds the whole call by its own
// deadline (a hook's timeout).
func Publish(dir, session string, body []byte) error {
	if len(body) == 0 || len(body) > MaxFile || session == "" || len(session) > MaxFlag {
		return fmt.Errorf("a usage spool report is 1 to %d bytes with a session key of at most %d", MaxFile, MaxFlag)
	}
	entries, size, err := measure(dir)
	if err != nil {
		return err
	}
	if entries+1 <= MaxEntries && size+int64(len(body)) <= MaxBytes {
		nonce, err := newNonce()
		if err != nil {
			return err
		}
		return publish(dir, nonce+".json", body)
	}
	flag := FlagName(session)
	if entries+1 > MaxEntries || size+int64(len(session)) > MaxBytes {
		flag, session = LostAny, ""
	}
	// A flag that exists sets the state when a pass reads it; a pass that
	// removed it had committed the state, which is sticky.
	if _, err := os.Lstat(filepath.Join(dir, flag)); err == nil {
		return ErrFull
	}
	if err := publish(dir, flag, []byte(session)); err != nil {
		return err
	}
	return ErrFull
}

// PublishLostAny makes sure the flag lost-any exists: a publisher's claim
// that it lost an observation whose session it cannot name. The flag is one
// fixed name with no content, so it takes one entry of the spool whatever
// the spool holds; a flag that is there already is the same claim (the
// state it sets is sticky).
func PublishLostAny(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, LostAny)); err == nil {
		return nil
	}
	return publish(dir, LostAny, nil)
}

// beforeRename runs between a published entry's sync and its rename;
// tests stage a pass there.
var beforeRename = func() {}

// publish makes final appear in dir with content, whole: a new
// tmp-<nonce> file written and synced, renamed to final (replacing an
// equal flag), then the directory synced.
func publish(dir, final string, content []byte) error {
	nonce, err := newNonce()
	if err != nil {
		return err
	}
	temp := filepath.Join(dir, "tmp-"+nonce)
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		beforeRename()
		err = os.Rename(temp, filepath.Join(dir, final))
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	return syncDir(dir)
}

func newNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// measure counts the directory's entries and their files' sizes, reading at most
// MaxEntries+1 of them: past that it is full whatever the rest holds.
func measure(dir string) (entries int, size int64, err error) {
	d, err := os.Open(dir)
	if err != nil {
		return 0, 0, err
	}
	defer d.Close()
	list, err := d.ReadDir(MaxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, 0, err
	}
	for _, e := range list {
		// A directory's own size is the file system's: 4 KiB on ext4.
		if info, err := e.Info(); err == nil && !info.IsDir() {
			size += info.Size()
		}
	}
	return len(list), size, nil
}

// An Applier takes what a pass reads. Each method returns nil
// once its result is committed, and only then does the pass remove the
// entry; an error (the ledger's) leaves it for a later pass. A crash
// between the commit and the removal replays as a repeat.
type Applier interface {
	// ApplySpoolReport applies one report file, named name. young says
	// the file is younger than ReportWait: a report refused only because
	// its session or load is not registered yet is then not recorded, and
	// wait is true: the file stays for a later pass.
	ApplySpoolReport(ctx context.Context, name string, body []byte, young bool) (wait bool, err error)
	// ApplySpoolLoss applies a loss flag: of the session, or of the ledger
	// as a whole when session is "" (lost-any).
	ApplySpoolLoss(ctx context.Context, name, session string) error
	// CountSpool counts an entry the pass refused, with its reason, once
	// per name: a name counted before changes nothing.
	CountSpool(ctx context.Context, reason, name string) error
}

// Reasons a pass counts itself.
const (
	CountHostile     = "hostile"      // a link, not a regular file, too large or a bad name
	CountStaleTemp   = "stale_temp"   // a temporary file older than TempAge
	CountInvalidFlag = "invalid_flag" // a flag whose content is not the session its name hashes
)

// Pass is the result of one pass. Every entry it reached has one
// typed outcome.
type Pass struct {
	Applied int // applied (committed), then removed
	Refused int // counted as refused (committed), then removed
	// Kept counts the entries that stay for a later pass: a temporary
	// file still young, an entry that could not be read now, an entry
	// whose removal failed after its committed result.
	Kept int
	// Left counts the selected entries the pass did not reach: its time
	// budget, its context, or a ledger error.
	Left int
	// Err is what stopped the pass: the directory's error (it could not
	// be prepared, opened or listed) or a ledger error. An entry's own
	// file error never stops a pass.
	Err error
	// Problem is the first file error of an entry that was kept, for the
	// log.
	Problem error
}

// A Drainer passes over one spool directory again and again,
// keeping in memory where its last pass stopped: each pass selects the
// PassEntries smallest names after that point, so entries that stay on
// disk do not hold back the ones behind them. After the last name it
// starts again from the first. A new Drainer (a daemon restart) begins at
// the first name. A Drainer is not for concurrent use.
type Drainer struct {
	dir   string
	a     Applier
	after string // the last name the previous pass reached; "" for none
}

// NewDrainer is a Drainer of dir that applies through a.
func NewDrainer(dir string, a Applier) *Drainer { return &Drainer{dir: dir, a: a} }

// Pass runs one pass: at most PassEntries entries, selected
// by name after the previous pass's last one among at most MaxScan names
// of the directory. It starts no entry after PassTime from its start; an
// entry in progress finishes, and its ledger transaction may wait for the
// ledger's lock up to the store's own busy timeout. Every entry takes one
// order: its result (applied, or refused with its reason) is committed
// through the Applier, then the entry is removed. A ledger error stops
// the pass and leaves the entry; an entry's own file error keeps that
// entry for a later pass and the pass goes on. A file that is gone is
// benign. The pass makes the directory when it is absent. No link is
// followed: every entry is opened under the directory without following a
// link and checked on the open descriptor (a regular file within its
// bound).
func (d *Drainer) Pass(ctx context.Context) Pass {
	// The budget decides only whether an entry starts: an entry in
	// progress runs under ctx, so the budget never cancels its ledger
	// transaction half way.
	stop := time.Now().Add(PassTime)
	var p Pass
	if err := Prepare(d.dir); err != nil {
		p.Err = err
		return p
	}
	root, err := os.OpenRoot(d.dir)
	if err != nil {
		p.Err = err
		return p
	}
	defer root.Close()
	list, whole, err := selectNames(root, d.after)
	if err != nil {
		p.Err = err
		return p
	}
	if len(list) == 0 && d.after != "" {
		d.after = ""
		if list, whole, err = selectNames(root, ""); err != nil {
			p.Err = err
			return p
		}
	}
	for i, name := range list {
		if ctx.Err() != nil || time.Now().After(stop) {
			p.Left += len(list) - i
			return p
		}
		r, err := one(ctx, root, name, d.a)
		if err != nil {
			p.Err, p.Left = err, p.Left+len(list)-i
			return p
		}
		d.after = name
		if r.kind == applied || r.kind == refused {
			if err := root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				r = result{kind: unremoved, problem: err}
			}
		}
		switch r.kind {
		case applied:
			p.Applied++
		case refused:
			p.Refused++
		case waiting, unreadable, unremoved:
			p.Kept++
		}
		if r.problem != nil && p.Problem == nil {
			p.Problem = r.problem
		}
	}
	if whole {
		// The pass reached the last name: the next starts at the first.
		d.after = ""
	}
	return p
}

// MaxScan bounds the names a pass reads from the directory to select its
// entries: past the spool's own bound, so a full spool is read whole.
const MaxScan = 8 * MaxEntries

// selectNames reads at most MaxScan names of the directory and returns
// the PassEntries smallest after after, in order, and whether they are
// all the names after it (the selection reaches the end).
func selectNames(root *os.Root, after string) ([]string, bool, error) {
	d, err := root.Open(".")
	if err != nil {
		return nil, false, err
	}
	defer d.Close()
	var names []string
	for scanned := 0; scanned < MaxScan; {
		list, err := d.ReadDir(PassEntries)
		for _, e := range list {
			if e.Name() > after {
				names = append(names, e.Name())
			}
		}
		scanned += len(list)
		if errors.Is(err, io.EOF) || (err == nil && len(list) == 0) {
			break
		}
		if err != nil {
			return nil, false, err
		}
	}
	slices.Sort(names)
	if len(names) > PassEntries {
		return names[:PassEntries], false, nil
	}
	return names, true, nil
}

// What a pass did with an entry.
type outcome int

const (
	gone       outcome = iota // the entry was not there any more
	waiting                   // a temporary file still young: a publisher may rename it
	applied                   // its result is committed
	refused                   // its refusal is counted
	unreadable                // a file error before any result: kept for a later pass
	unremoved                 // its result is committed and its removal failed: kept
)

// result is an entry's outcome, with the file error of a kept entry.
type result struct {
	kind    outcome
	problem error
}

// one commits an entry's result and returns it. Its error is a ledger
// error (the Applier's), which stops the pass; a file error keeps the
// entry as unreadable. The stage, not the error's text, tells them apart.
func one(ctx context.Context, root *os.Root, name string, a Applier) (result, error) {
	refuse := func(reason string) (result, error) {
		return result{kind: refused}, a.CountSpool(ctx, reason, settled(name))
	}
	keep := func(err error) (result, error) {
		if errors.Is(err, fs.ErrNotExist) {
			return result{kind: gone}, nil
		}
		return result{kind: unreadable, problem: err}, nil
	}
	info, err := root.Lstat(name)
	if err != nil {
		return keep(err)
	}
	switch {
	case !info.Mode().IsRegular():
		return refuse(CountHostile)
	case tempName.MatchString(name):
		if time.Since(info.ModTime()) < TempAge {
			return result{kind: waiting}, nil
		}
		return refuse(CountStaleTemp)
	case reportName.MatchString(name), flagName.MatchString(name), name == LostAny:
	default:
		return refuse(CountHostile)
	}
	limit := int64(MaxFile)
	if name != LostAny && !reportName.MatchString(name) {
		limit = MaxFlag
	}
	body, ok, err := read(root, name, limit)
	if err != nil {
		return keep(err)
	}
	switch {
	case !ok:
		return refuse(CountHostile)
	case reportName.MatchString(name):
		// The age is of the entry as first seen; a time in the future is
		// not young, so a file cannot wait for ever by its own time.
		age := time.Since(info.ModTime())
		wait, err := a.ApplySpoolReport(ctx, name, body, age >= 0 && age < ReportWait)
		if err == nil && wait {
			return result{kind: waiting}, nil
		}
		return result{kind: applied}, err
	case name == LostAny:
		return result{kind: applied}, a.ApplySpoolLoss(ctx, name, "")
	case FlagName(string(body)) == name:
		return result{kind: applied}, a.ApplySpoolLoss(ctx, name, string(body))
	default:
		return refuse(CountInvalidFlag)
	}
}

// settled is the name under which the ledger settles an entry's result:
// the entry's own name when it is one of the spool's forms,
// else a digest of it, so a bad name of any length or bytes has a bounded
// identity.
func settled(name string) string {
	if reportName.MatchString(name) || tempName.MatchString(name) || flagName.MatchString(name) || name == LostAny {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	return "other-" + hex.EncodeToString(sum[:16])
}

// read opens name without following a link and without blocking, and
// reads it when the open descriptor is a regular file of at most limit
// bytes; ok is false otherwise. A file error (an open that fails: no
// permission, an entry swapped meanwhile) is returned, and the entry is
// kept for a later pass.
func read(root *os.Root, name string, limit int64) ([]byte, bool, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, false, nil
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > limit {
		return nil, false, nil
	}
	return body, true, nil
}

// checkDir refuses a spool directory that is a link or not a private
// directory.
func checkDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("the usage spool must be a private directory (mode 0700): %s", filepath.Base(dir))
	}
	return nil
}

// Prepare makes the spool directory (mode 0700) in the agent directory
// when it is absent, and checks it.
func Prepare(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return checkDir(dir)
}

// Run drains dir at once and then every interval (the daemon's is
// Interval) until ctx ends, writing a pass's failure to log.
func Run(ctx context.Context, dir string, a Applier, interval time.Duration, log io.Writer) {
	if log == nil {
		log = io.Discard
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	d := NewDrainer(dir, a)
	for {
		p := d.Pass(ctx)
		for _, err := range []error{p.Err, p.Problem} {
			if err != nil && ctx.Err() == nil {
				fmt.Fprintf(log, "cuejack usage spool: %s\n", strings.TrimSpace(err.Error()))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
