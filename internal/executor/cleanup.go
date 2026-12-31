package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// Closed sessions' host directories.

// retire retires each closed session's host directory whose host has
// stopped, and reports pending while a host still runs or a retirement
// failed, so a later pass tries again.
func (d *driver) retire(ctx context.Context) (pending bool) {
	list, err := d.store.Unretired(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.report("retire", err)
		}
		return true
	}
	for _, s := range list {
		if purging(d.opt.Root, s.ID) {
			pending = true // its purge retires it
			continue
		}
		done, err := retireHost(ctx, d.opt.Plugins, d.store, d.opt.Root, s.ID)
		if ctx.Err() != nil {
			return true
		}
		d.report("retire "+s.ID, err)
		if err != nil || !done {
			pending = true
			continue
		}
		d.queueDelete(ctx, s.ID)
	}
	return d.backgroundDeletes(ctx) || pending
}

// Background deletes, a few at a time. Whether a session waits is its
// ledger's cleanup state alone, never memory: the queue only says what runs
// now, so a daemon restart loses nothing.
const backgroundParallel = 2

// autoPending reports whether a closed session's delete waits for an
// automatic try.
func autoPending(s task.Session) bool {
	return s.Cleanup == task.CleanupPending && s.CleanupTries != nil
}

// queueDelete queues a retired session whose delete waits (autoPending)
// and wakes the driver's loop, so queued work never waits for a ledger
// change.
func (d *driver) queueDelete(ctx context.Context, sessionID string) {
	if !d.deleteWaits(ctx, sessionID) {
		return
	}
	d.mu.Lock()
	queued := d.enqueueLocked(sessionID)
	d.mu.Unlock()
	if queued {
		d.kick()
	}
}

// deleteWaits reads the ledger row: whether the retired session's delete
// waits for an automatic try.
func (d *driver) deleteWaits(ctx context.Context, sessionID string) bool {
	s, err := d.store.Session(ctx, sessionID)
	return err == nil && s.Retired && autoPending(s)
}

// enqueueLocked queues the session unless its tries that journaled
// nothing are used up; it reports whether the session is queued. d.mu is
// held.
func (d *driver) enqueueLocked(sessionID string) bool {
	if d.unrecorded[sessionID] >= task.AutoDeleteTries {
		return false
	}
	if d.deletes == nil {
		d.deletes = map[string]*backgroundDelete{}
	}
	if d.deletes[sessionID] == nil {
		d.deletes[sessionID] = &backgroundDelete{}
	}
	return true
}

// kick wakes the driver's loop (Run's sleep); a kick while one is pending
// merges with it.
func (d *driver) kick() {
	select {
	case d.kicks <- struct{}{}:
	default:
	}
}

// requeue queues, at the driver's start, every retired candidate whose
// delete waits.
func (d *driver) requeue(ctx context.Context) {
	list, err := d.store.PurgeCandidates(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.report("requeue", err)
		}
		return
	}
	// What the ledger does not know is read from the journals first.
	for _, err := range reconcileUnknown(ctx, d.opt.Plugins, d.store, d.opt.Root, list) {
		d.report("reconcile", err)
	}
	for _, s := range list {
		d.queueDelete(ctx, s.ID)
	}
}

type backgroundDelete struct{ running bool }

// backgroundDeletes starts the queued deletes that may run now and reports
// whether any is still queued, so a later pass comes. A try keeps its entry
// until it ended and the durable facts say whether its session still waits;
// then, in one hold of d.mu, the entry is queued again or dropped, so no pass
// sees the queue empty while a retry is due. A daemon stop leaves the decision
// to the next start.
func (d *driver) backgroundDeletes(ctx context.Context) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	running := 0
	for _, b := range d.deletes {
		if b.running {
			running++
		}
	}
	for id, b := range d.deletes {
		if b.running || running >= backgroundParallel {
			continue
		}
		b.running = true
		running++
		d.spawn(d.wg, "background delete", id, func() {
			dir, _ := host.Dir(d.opt.Root, id)
			before, _ := host.Inspect(dir)
			_, err := d.purger.purge(ctx, id, host.DeleteOptions{Auto: true})
			if err != nil && ctx.Err() == nil && !errors.Is(err, ErrNotPending) {
				fmt.Fprintf(d.opt.Log, "cuejack executor %s background delete: %v\n", id, err)
			}
			if d.opt.afterTry != nil {
				d.opt.afterTry(id)
			}
			after, _ := host.Inspect(dir)
			// A try that journaled nothing (the delete-only host refused:
			// an earlier adapter process still runs) counts in memory
			// only, so it cannot repeat on every pass; the next daemon
			// tries again.
			unrecorded := err != nil && !errors.Is(err, ErrNotPending) && after.Cleanups == before.Cleanups
			again := ctx.Err() == nil && d.deleteWaits(ctx, id)
			d.mu.Lock()
			if unrecorded {
				if d.unrecorded == nil {
					d.unrecorded = map[string]int{}
				}
				d.unrecorded[id]++
			}
			delete(d.deletes, id)
			queued := again && d.enqueueLocked(id)
			d.mu.Unlock()
			if queued {
				d.kick()
			}
		})
	}
	return len(d.deletes) > 0
}

// retireHost imports what is left of a stopped host's journal, removes the
// host directory when the ledger says nothing in the harness is left to
// keep and no spool was kept for lack of evidence, then records
// the session retired. done is false while the host runs.
func retireHost(ctx context.Context, plugins *harness.Registry, store *task.Store, root, sessionID string) (done bool, _ error) {
	dir, err := host.Dir(root, sessionID)
	if err != nil {
		return false, err
	}
	switch running, err := host.Running(dir); {
	case errors.Is(err, fs.ErrNotExist):
		// No host ever ran, or its directory is gone already.
		return true, store.Retire(ctx, sessionID)
	case err != nil:
		return false, err
	case running:
		return false, nil
	}
	kept, err := importFile(ctx, plugins, store, sessionID, dir)
	if errors.Is(err, host.ErrHostRunning) {
		// A host took the directory since the check above: not gone.
		return false, nil
	} else if err != nil {
		return false, err
	}
	s, err := store.Session(ctx, sessionID)
	if err != nil {
		return false, err
	}
	// The ledger decides from what its imports recorded: the file is never
	// read for an absence here.
	remove := s.Cleanup == task.CleanupDeleted ||
		(s.KeepSession != nil && !*s.KeepSession && s.Cleanup == task.CleanupKept && s.HarnessSeen != nil && *s.HarnessSeen == task.HarnessSeenNone)
	// A spool kept because the journal does not prove every import may
	// hold an acknowledged file: the directory stays.
	remove = remove && !kept
	if remove {
		if err := os.RemoveAll(dir); err != nil {
			return false, err
		}
	}
	return true, store.Retire(ctx, sessionID)
}

// importFile imports the records after the session's cursor from the
// journal of a host that no longer runs, through the same observations and
// cursor fence as a link import. It fails with host.ErrHostRunning when a
// host owns the directory and with host.ErrJournalNotDurable when the sync
// fails; then nothing is imported. It is the one path that reads cleanup
// records from a journal file. spoolKept says the host's spool was kept
// whole for lack of evidence (host.ErrSpoolKept).
func importFile(ctx context.Context, plugins *harness.Registry, store *task.Store, sessionID, dir string) (spoolKept bool, _ error) {
	records, state, err := host.ReadStoppedJournalState(dir)
	if err != nil {
		return false, err
	}
	for {
		s, err := store.Session(ctx, sessionID)
		if err != nil {
			return false, err
		}
		if s.JournalCursor >= int64(len(records)) {
			// No hello comes from a stopped host: its spool goes now,
			// under its lock (the imported records' files, files no record
			// names, write temporaries), or the cleanup tries again. A
			// journal that does not prove every import keeps the spool
			// whole; the evidence below says the journal is cut or short.
			err := host.ClearStoppedSpool(ctx, dir, s.JournalCursor)
			kept := errors.Is(err, host.ErrSpoolKept)
			if err != nil && !kept {
				return false, fmt.Errorf("spool: %w", err)
			}
			return kept, reconcile(ctx, plugins, store, s, evidenceOf(s, records, state))
		}
		page := records[s.JournalCursor:min(int64(len(records)), s.JournalCursor+500)]
		var obs []task.Observation
		for _, r := range page {
			o, ok, err := observe(plugins, r)
			if err != nil {
				return false, err
			}
			if ok {
				obs = append(obs, o)
			}
		}
		if err := importPage(ctx, store, dir, sessionID, s.JournalCursor, page[len(page)-1].Seq, obs); err != nil {
			return false, err
		}
	}
}

// Why a journal cannot account for the history the ledger imported, or a
// host directory cannot confirm a session as a purge candidate.
const (
	EvidenceDirGone     = "the host directory is gone"
	EvidenceUnreadable  = "the journal is unreadable"
	EvidenceShort       = "the journal holds fewer records than the ledger imported"
	EvidenceNoSpec      = "the host spec is missing or unreadable"
	EvidenceNotClosed   = "the journal has no closed record"
	EvidenceNoSessionID = "the journal names no harness session"
	EvidenceUnknown     = "the ledger does not know its cleanup yet"
)

// journalEvidence is the one validated read of a stopped host's journal for
// cleanup: its records and, when they cannot account for the history the
// ledger already imported, why (unknown).
type journalEvidence struct {
	records []host.Record
	state   host.JournalState
	unknown string
}

// readEvidence reads the session's journal for cleanup.
func readEvidence(s task.Session, dir string) journalEvidence {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return journalEvidence{unknown: EvidenceDirGone}
	}
	records, state, err := host.ScanJournal(dir)
	if err != nil {
		return journalEvidence{unknown: EvidenceUnreadable}
	}
	return evidenceOf(s, records, state)
}

// evidenceOf checks records a read found, in state, against the session's
// imported history. Only a journal read to its end that holds at least the
// records the ledger imported continues it. This guards against a file
// that is missing, short, cut or stale (crashes, cleanups, restores); a
// same-user process that writes a consistent false journal is outside it
// (reliability boundary 7).
func evidenceOf(s task.Session, records []host.Record, state host.JournalState) journalEvidence {
	e := journalEvidence{records: records, state: state}
	switch {
	case state == host.JournalMissing || state == host.JournalEmpty || state == host.JournalCut:
		e.unknown = "the journal is " + string(state)
	case int64(len(records)) < s.JournalCursor:
		e.unknown = EvidenceShort
	}
	return e
}

// reconcile fills an unknown try count or harness_seen from the imported
// records, when the evidence continues the imported history.
func reconcile(ctx context.Context, plugins *harness.Registry, store *task.Store, s task.Session, e journalEvidence) error {
	if s.CleanupTries != nil && s.HarnessSeen != nil || e.unknown != "" {
		return nil
	}
	// The same observations the import made of these records, which the
	// store replays (the harness fact comes only from them).
	var history []task.Observation
	for _, r := range e.records[:s.JournalCursor] {
		switch r.Type {
		case host.RecClosed:
			history = append(history, task.Observation{Kind: task.ObsClosed})
			continue
		case host.RecSessionCreated, host.RecSessionLoaded, host.RecSessionDeleted, host.RecSessionKept:
		default:
			continue
		}
		o, _, err := observe(plugins, r)
		if err != nil {
			return err
		}
		history = append(history, o)
	}
	return store.ReconcileCleanup(ctx, s.ID, s.JournalCursor, history)
}

// Purger deletes the harness sessions of closed sessions that kept them,
// for `cuejack session purge`: one at a time per call, through the
// delete-only host.
type Purger struct {
	store *task.Store
	opt   Options
}

func NewPurger(store *task.Store, opt Options) *Purger { return &Purger{store: store, opt: opt} }

// PurgeSession is a closed session a purge may delete: its context, its
// provider, the harness session id its journal names, the size of the
// harness files of that id (Bytes; -1 when they were not found) and what
// became of it so far.
type PurgeSession struct {
	SessionID      string `json:"sessionId"`
	ContextID      string `json:"contextId"`
	Provider       string `json:"provider"`
	HarnessSession string `json:"harnessSessionId"`
	Bytes          int64  `json:"bytes"`
	Cleanup        string `json:"cleanup,omitempty"`
	Detail         string `json:"detail,omitempty"`
	// Reconcile: its journal already records the delete, which the
	// ledger lacks (a daemon stop before the import); a purge imports it
	// and deletes nothing again.
	Reconcile bool `json:"reconcile,omitempty"`
	// Evidence, on an unconfirmed session (Purger.Unconfirmed), says why
	// its host directory cannot confirm it.
	Evidence string `json:"evidence,omitempty"`
}

// ErrNotCandidate refuses a purge of a session that is not a candidate;
// ErrKept one whose context keeps its session, also by recording no choice
// (from before the choice).
var (
	ErrNotCandidate = errors.New("the session is not a purge candidate")
	ErrKept         = errors.New("the session's context keeps its harness session")
	// ErrNotPending drops a queued automatic try whose session no longer
	// waits for one (autoPending).
	ErrNotPending = errors.New("the session no longer waits for an automatic delete")
)

// running holds the host directories a purge works on now, across the
// daemon's purgers and driver: the driver's retirement leaves them to
// their purge. A daemon restart starts empty: the durable mark is the
// session's retirement, which a purge clears first (Purge).
var running sync.Map

func purging(root, sessionID string) bool {
	dir, err := host.Dir(root, sessionID)
	if err != nil {
		return false
	}
	_, ok := running.Load(dir)
	return ok
}

// Candidates lists the purge candidates whose host journal confirms them.
func (p *Purger) Candidates(ctx context.Context) ([]PurgeSession, error) {
	list, err := p.store.PurgeCandidates(ctx)
	if err != nil {
		return nil, err
	}
	reconcileUnknown(ctx, p.opt.Plugins, p.store, p.opt.Root, list) // a failed read stays unknown (Unconfirmed)
	if list, err = p.store.PurgeCandidates(ctx); err != nil {
		return nil, err
	}
	out := []PurgeSession{}
	keys := []string{}
	groups := map[string]*sizeGroup{}
	for _, s := range list {
		c, spec, ok := p.candidate(s)
		if !ok {
			continue
		}
		b, err := json.Marshal(spec.Profile)
		if err != nil {
			continue
		}
		g := groups[string(b)]
		if g == nil {
			g = &sizeGroup{profile: spec.Profile, getenv: p.getenv(spec)}
			groups[string(b)] = g
			keys = append(keys, string(b))
		}
		g.ids = append(g.ids, c.HarnessSession)
		g.index = append(g.index, len(out))
		out = append(out, c)
	}
	for i := range out {
		out[i].Bytes = -1
	}
	// Sizes are read once per group, for the report only.
	for _, k := range keys {
		g := groups[k]
		sizes := host.SessionBytes(p.opt.Plugins, g.profile, g.getenv, g.ids)
		for j, i := range g.index {
			if n, ok := sizes[g.ids[j]]; ok {
				out[i].Bytes = n
			}
		}
	}
	return out, nil
}

// sizeGroup is the purge candidates whose recorded profiles are the same:
// their harness session ids and their places in the list.
type sizeGroup struct {
	profile host.Profile
	getenv  func(string) string
	ids     []string
	index   []int
}

// candidate checks one listed session against its host directory, through
// the one evidence read. A session that is no candidate has why (Evidence).
func (p *Purger) candidate(s task.Session) (PurgeSession, host.Spec, bool) {
	c := PurgeSession{SessionID: s.ID, ContextID: s.ContextID, Cleanup: s.Cleanup, Detail: s.CleanupDetail}
	dir, err := host.Dir(p.opt.Root, s.ID)
	if err != nil {
		c.Evidence = EvidenceDirGone
		return c, host.Spec{}, false
	}
	e := readEvidence(s, dir)
	if e.unknown == EvidenceDirGone {
		c.Evidence = e.unknown
		return c, host.Spec{}, false
	}
	spec, err := host.ReadSpec(p.opt.Plugins, dir)
	if err != nil {
		c.Evidence = EvidenceNoSpec
		return c, host.Spec{}, false
	}
	c.Provider = spec.Profile.Provider
	if e.unknown != "" {
		c.Evidence = e.unknown
		return c, spec, false
	}
	facts, err := host.FactsOf(e.records, e.state)
	switch {
	case err != nil:
		c.Evidence = EvidenceUnreadable
	case !facts.Closed:
		c.Evidence = EvidenceNotClosed
	case facts.SessionID == "":
		c.Evidence = EvidenceNoSessionID
	}
	if c.Evidence != "" {
		return c, spec, false
	}
	c.HarnessSession, c.Reconcile = facts.SessionID, facts.Deleted
	return c, spec, true
}

// unknownCleanup reports whether the ledger does not know a session's
// cleanup: its try count, or for a kept session of a context that asked
// for deletion, what its imports saw of the harness session.
func unknownCleanup(s task.Session) bool {
	return s.CleanupTries == nil || (s.HarnessSeen == nil && s.Cleanup == task.CleanupKept)
}

// reconcileUnknown reads, for each retired session whose cleanup the
// ledger does not know, what its journal can say (importFile), unless a
// purge works on it. It deletes nothing and starts no try.
func reconcileUnknown(ctx context.Context, plugins *harness.Registry, store *task.Store, root string, list []task.Session) []error {
	var errs []error
	for _, s := range list {
		if !s.Retired || !unknownCleanup(s) || purging(root, s.ID) {
			continue
		}
		dir, err := host.Dir(root, s.ID)
		if err != nil {
			continue
		}
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			continue // nothing to read: it stays unknown, and the listing says why
		}
		if _, err := importFile(ctx, plugins, store, s.ID, dir); err != nil {
			errs = append(errs, fmt.Errorf("reconcile %s: %w", s.ID, err))
		}
	}
	return errs
}

// Unconfirmed lists, each with why, the closed sessions of contexts that
// asked for deletion whose cleanup the ledger does not know, or which are
// retired and no purge candidate. It first reads what the journals can say
// (reconcileUnknown); nothing automatic runs on an unknown.
func (p *Purger) Unconfirmed(ctx context.Context) ([]PurgeSession, error) {
	list, err := p.store.CleanupReview(ctx)
	if err != nil {
		return nil, err
	}
	// A failed read leaves the session unknown, which the list shows.
	reconcileUnknown(ctx, p.opt.Plugins, p.store, p.opt.Root, list)
	if list, err = p.store.CleanupReview(ctx); err != nil {
		return nil, err
	}
	out := []PurgeSession{}
	for _, s := range list {
		// Left out: the ledger's imports saw that no harness session was
		// created (its directory goes by design), or the ledger never
		// recorded a host incarnation (no host ran: nothing to purge).
		if s.CleanupTries != nil && (s.Incarnation == "" || s.HarnessSeen != nil && *s.HarnessSeen == task.HarnessSeenNone) {
			continue
		}
		c, _, ok := p.candidate(s)
		switch {
		case !ok && (s.Retired || unknownCleanup(s)):
		case ok && unknownCleanup(s):
			c.Evidence = EvidenceUnknown
		default:
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// getenv is the environment the session's adapter starts from: the host's
// with the profile's adapter env over it (without what the plugin adds).
func (p *Purger) getenv(spec host.Spec) func(string) string {
	base := p.opt.HostEnv
	if base == nil {
		base = os.Environ()
	}
	return func(k string) string {
		if v, ok := spec.Profile.Adapter.Env[k]; ok {
			return v
		}
		for i := len(base) - 1; i >= 0; i-- {
			if name, v, ok := strings.Cut(base[i], "="); ok && name == k {
				return v
			}
		}
		return ""
	}
}

// Bounds of one delete-only host: adapter start and initialize (two
// minutes at most), the delete and the adapter's stop; after a SIGTERM
// (the purge's caller left), the wait for it to stop and reap what it
// started before it is killed.
const (
	purgeTimeout = 4 * time.Minute
	purgeStop    = 20 * time.Second
)

// Purge deletes one candidate's harness session and returns the outcome. A
// journal that already records the delete is reconciled: imported, the
// directory removed, nothing deleted again. Else the session's retirement
// is cleared (the durable mark of a purge in progress: after a daemon stop
// the driver's retirement imports what the delete-only host journaled) and
// `__host --dir DIR --delete` runs with the host environment; when ctx ends
// it gets SIGTERM, stops and reaps what it started, and is killed after
// purgeStop. Its records are imported and the session retired as the driver
// does (retireHost), whatever ctx says. With confirmStopped the owner
// asserts that the session's recorded processes that cannot be compared
// stopped.
func (p *Purger) Purge(ctx context.Context, sessionID string, confirmStopped bool) (PurgeSession, error) {
	return p.purge(ctx, sessionID, host.DeleteOptions{ConfirmStopped: confirmStopped})
}

// purge is Purge; opt.Auto marks the driver's automatic try, whose records
// say so and whose stop by the daemon is an interruption.
func (p *Purger) purge(ctx context.Context, sessionID string, opt host.DeleteOptions) (PurgeSession, error) {
	auto := opt.Auto
	s, err := p.store.Session(ctx, sessionID)
	if err != nil {
		return PurgeSession{}, err
	}
	switch {
	case s.KeepSession == nil || *s.KeepSession:
		return PurgeSession{}, ErrKept
	case s.State != "closed" || !s.Retired || s.Cleanup == task.CleanupDeleted:
		return PurgeSession{}, ErrNotCandidate
	}
	c, _, ok := p.candidate(s)
	if !ok {
		return PurgeSession{}, ErrNotCandidate
	}
	dir, _ := host.Dir(p.opt.Root, s.ID)
	if _, busy := running.LoadOrStore(dir, true); busy {
		return c, errors.New("a purge of the session runs already")
	}
	defer running.Delete(dir)
	// An automatic try was queued earlier: with the claim held, the fresh
	// ledger and journal decide again, so an owner's purge meanwhile (its
	// outcome now latest) or a used retry budget drops it.
	if auto {
		fresh, err := p.store.Session(ctx, s.ID)
		if err != nil {
			return c, err
		}
		if !autoPending(fresh) {
			return c, ErrNotPending
		}
	}
	finish := context.WithoutCancel(ctx)
	var runErr error
	if !c.Reconcile {
		if err := p.store.Unretire(ctx, s.ID); err != nil {
			return c, err
		}
		runErr = p.runDeleteHost(ctx, dir, opt)
	}
	done, err := retireHost(finish, p.opt.Plugins, p.store, p.opt.Root, s.ID)
	switch {
	case err != nil:
		return c, err
	case !done:
		return c, errors.New("the delete-only host still runs; the driver retires the session once it ends")
	case runErr != nil:
		return c, runErr
	}
	if s, err = p.store.Session(finish, s.ID); err != nil {
		return c, err
	}
	c.Cleanup, c.Detail = s.Cleanup, s.CleanupDetail
	return c, nil
}

// runDeleteHost runs the delete-only host on dir to its end.
func (p *Purger) runDeleteHost(ctx context.Context, dir string, opt host.DeleteOptions) error {
	cctx, cancel := context.WithTimeout(ctx, purgeTimeout)
	defer cancel()
	args := []string{"__host", "--dir", dir, "--delete"}
	if opt.Auto {
		args = append(args, "--auto")
	}
	if opt.ConfirmStopped {
		args = append(args, "--confirm-stopped")
	}
	cmd := exec.CommandContext(cctx, p.opt.Binary, args...)
	cmd.Env = p.opt.HostEnv
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = purgeStop
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("delete-only host: %v: %s", err, strings.TrimSpace(host.OneLine(stderr.String(), 400)))
	}
	return nil
}
