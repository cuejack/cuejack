package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
)

// SessionCleanup is the data of a session_deleted or session_kept record:
// the harness session id, and for a kept one why, with the harness's error
// when it failed. Note, on a deleted one, says why nothing was left to
// remove.
type SessionCleanup struct {
	SessionID string `json:"sessionId,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
	Note      string `json:"note,omitempty"`
	// Auto marks the outcome of an automatic try: the driver's background
	// delete, not the owner's purge.
	Auto bool `json:"auto,omitempty"`
}

// Waits reports whether the outcome leaves the delete due for an automatic
// try: the close's deferral, a daemon stop during an automatic try, or an
// automatic try that ended without a delete. A deleted outcome (no reason)
// never waits; whether a try is left is the ledger's count.
func (c SessionCleanup) Waits() bool {
	return c.Reason == KeptDeferred || c.Reason == KeptInterrupted || (c.Auto && c.Reason != "")
}

// AutoTry reports whether the record ends an automatic try; one the
// daemon's stop interrupted does not count.
func (c SessionCleanup) AutoTry() bool { return c.Auto && c.Reason != KeptInterrupted }

// Why a harness session was kept.
const (
	KeptNotAsked     = "not asked: the context keeps its session"
	KeptNoSession    = "no harness session was created"
	KeptNotSupported = "the adapter does not support session/delete"
	KeptError        = "session/delete failed"
	KeptTimeout      = "session/delete did not answer in time"
	KeptNoStart      = "the adapter did not start"
	KeptAdapterLives = "an adapter process of the session still runs"
	KeptHarnessError = "the harness did not delete the session"
	KeptStopped      = "the delete was stopped before it ended"
	// KeptInterrupted is an automatic delete the daemon's stop ended: it is
	// pending, and the next daemon tries again. KeptStopped is the owner's
	// purge that its caller left, which is not resumed.
	KeptInterrupted = "the daemon stopped during the delete"
	// KeptDeferred is pending: the delete-only host deletes the session once
	// its adapter is gone, and a later record says what became of it.
	KeptDeferred = "deleted after close by the harness"
)

// Bounds of a delete: the adapter's session/delete answer (ending the wait
// sends nothing), and a plugin's whole delete, its harness's start included.
const (
	defaultDeleteMillis        = 10000
	defaultHarnessDeleteMillis = 30000
)

// stopped is why a delete whose context ended is kept: the daemon's stop
// for an automatic try, else the owner's leaving its purge.
func (h *Host) stopped() string {
	if h.autoDelete {
		return KeptInterrupted
	}
	return KeptStopped
}

// sessionDeleter is the provider's own delete, or nil for ACP's.
func sessionDeleter(plugins *harness.Registry, provider string) harness.SessionDeleter {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil
	}
	d, _ := h.(harness.SessionDeleter)
	return d
}

// recordCleanup journals the outcome: deleted when out has no reason.
func (h *Host) recordCleanup(out SessionCleanup) SessionCleanup {
	out.Auto = h.autoDelete
	typ := RecSessionDeleted
	if out.Reason != "" {
		typ = RecSessionKept
	}
	h.mu.Lock()
	_ = h.commitLocked(typ, 0, out)
	h.mu.Unlock()
	return out
}

// adapterDelete deletes the session through ad's ACP session/delete when
// the adapter advertised it at initialize, else keeps it, and journals the
// outcome.
func (h *Host) adapterDelete(ctx context.Context, ad *adapterProc) SessionCleanup {
	h.mu.Lock()
	out := SessionCleanup{SessionID: h.st.ACPSessionID}
	caps := h.st.Capabilities
	h.mu.Unlock()
	if !acp.DeleteSupported(caps) {
		out.Reason = KeptNotSupported
		return h.recordCleanup(out)
	}
	dctx, cancel := context.WithTimeout(ctx, h.millis(h.spec.DeleteMillis, defaultDeleteMillis))
	err := ad.client.DeleteSession(dctx, out.SessionID)
	cancel()
	switch {
	case err == nil:
	case ctx.Err() != nil:
		out.Reason = h.stopped()
	case errors.Is(err, context.DeadlineExceeded):
		out.Reason = KeptTimeout
	default:
		// The adapter's answer by its code only.
		out.Reason, out.Error = KeptError, redact.Cause(err)
	}
	return h.recordCleanup(out)
}

// harnessDelete deletes the session through the provider's own API, only once
// no adapter process of the session remains (priorAdapterGone), with the
// session's launch and adapter environment, and journals the outcome.
func (h *Host) harnessDelete(ctx context.Context, d harness.SessionDeleter) SessionCleanup {
	h.mu.Lock()
	out := SessionCleanup{SessionID: h.st.ACPSessionID}
	h.mu.Unlock()
	if err := h.priorAdapterGone(); err != nil {
		out.Reason, out.Error = KeptAdapterLives, clip(err.Error(), 512)
		return h.recordCleanup(out)
	}
	env, err := h.prof.AdapterEnv(h.plugins, filepath.Dir(filepath.Dir(h.dir)), os.Environ(), nil)
	if err != nil {
		out.Reason, out.Error = KeptHarnessError, clip(err.Error(), 512)
		return h.recordCleanup(out)
	}
	dctx, cancel := context.WithTimeout(ctx, h.millis(h.spec.DeleteMillis, defaultHarnessDeleteMillis))
	note, err := d.DeleteSession(dctx, h.prof.launch(h.plugins), env, out.SessionID)
	cancel()
	switch {
	case err == nil:
		out.Note = note
	case ctx.Err() != nil:
		out.Reason = h.stopped()
	case errors.Is(err, context.DeadlineExceeded):
		out.Reason = KeptTimeout
	default:
		out.Reason, out.Error = KeptHarnessError, clip(err.Error(), 512)
	}
	return h.recordCleanup(out)
}

// priorAdapterGone checks that the last adapter the journal recorded and its
// recorded descendants are gone, as a new adapter's start does, and records
// its exit once proven, so the evidence of that adapter is never replaced
// unproven. An adapter of this host may have exited by itself, with no stop:
// its recorded descendants are signalled first, by identity. An earlier
// host's, and any group, are only checked. It fails while one remains.
func (h *Host) priorAdapterGone() error {
	h.mu.Lock()
	oldPID, lastGroup, lastLeader, lastProcs := h.st.AdapterPID, h.st.LastPGID, h.st.LastLeader, h.st.AdapterProcs
	own, next := h.started, "send a follow-up in the context"
	if h.st.Closed {
		next = "try again" // a purge
	}
	h.mu.Unlock()
	if lastGroup == 0 {
		return nil
	}
	if own {
		_, _ = SignalIdentified(lastProcs, syscall.SIGKILL, true)
	}
	if !h.earlierAdapterGone(lastGroup, lastLeader, lastProcs, false) {
		if n := len(uncomparable(lastProcs)); n > 0 {
			return fmt.Errorf("previous adapter process group %d or its descendants are still running, or cannot be checked: %d recorded processes have a start in an older form and their pids are in use; verify that they stopped, then resolve the uncertain turn or purge the closed session with confirmStopped", lastGroup, n)
		}
		if names := programs(lastProcs); names != "" {
			return fmt.Errorf("programs that the previous agent process started are still running: %s. End these programs, then %s", names, next)
		}
		return fmt.Errorf("the previous agent process (process group %d) or a program that it started may still run, but what was found could not be attributed to it. No new agent process starts while that is so. Later, %s", lastGroup, next)
	}
	if oldPID == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.st.AdapterPID != oldPID {
		return nil // its reaper recorded the exit meanwhile
	}
	return h.commitLocked(RecAdapterExited, 0, adapterExited{PID: oldPID, Observed: "group-gone"})
}

// uncomparable lists the processes of procs that a process now holds the pid
// of but whose recorded start no reading can compare: only the owner's
// assertion settles them.
func uncomparable(procs []Proc) []Proc {
	var out []Proc
	_, unreadable, _ := classify(procs)
	for _, p := range unreadable {
		if !p.known() {
			out = append(out, p)
		}
	}
	return out
}

// DeleteOptions are the delete-only host's: Auto marks the daemon's automatic
// try; ConfirmStopped is the owner's assertion that the session's recorded
// processes that cannot be compared stopped.
type DeleteOptions struct {
	Auto, ConfirmStopped bool
}

// RunDelete is the delete-only host for a closed session whose harness
// session was not deleted. When ctx ends (the purge was stopped: SIGTERM) it
// stops at once, still stopping what it started. The adapter runs in the host
// directory, never the session's cwd: the workspace cleanup can remove a
// worktree at any time after the close, and both official adapters delete by
// id from any directory. An error means no outcome was journaled.
func RunDelete(ctx context.Context, plugins *harness.Registry, dir string, opt DeleteOptions) (SessionCleanup, error) {
	if err := lockUntilExit(dir); err != nil {
		return SessionCleanup{}, err
	}
	h, err := openHost(plugins, dir)
	if err != nil {
		return SessionCleanup{}, err
	}
	defer h.j.Close()
	switch {
	case !h.st.Closed:
		return SessionCleanup{}, errors.New("the session is not closed")
	case h.st.SessionDeleted:
		return SessionCleanup{SessionID: h.st.ACPSessionID}, nil
	}
	h.spec.Cwd, h.autoDelete = dir, opt.Auto
	defer h.finish()
	if opt.ConfirmStopped {
		if err := h.settleUncomparable(); err != nil {
			return SessionCleanup{}, err
		}
	}
	// A crash right after close can leave the adapter or its descendants
	// alive: nothing more starts for the session while they run.
	if err := h.priorAdapterGone(); err != nil {
		return SessionCleanup{}, err
	}
	h.mu.Lock()
	err = h.commitLocked(RecHostStarted, 0, hostStarted{Generation: h.st.Generation + 1, PID: os.Getpid()})
	h.mu.Unlock()
	if err != nil {
		return SessionCleanup{}, err
	}
	var out SessionCleanup
	switch d := sessionDeleter(h.plugins, h.prof.Provider); {
	case h.st.ACPSessionID == "":
		out = h.recordCleanup(SessionCleanup{Reason: KeptNoSession})
	case d != nil:
		out = h.harnessDelete(ctx, d)
	default:
		out = h.deleteThroughAdapter(ctx)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	reason := "delete-only host done"
	if ctx.Err() != nil {
		reason = "delete-only host stopped"
	}
	if err := h.commitLocked(RecHostStopped, 0, map[string]string{"reason": reason}); err != nil {
		return out, err
	}
	return out, nil
}

// deleteThroughAdapter starts the session's adapter, initializes it, sends
// ACP session/delete and stops the adapter, waiting for its exit record.
func (h *Host) deleteThroughAdapter(ctx context.Context) SessionCleanup {
	p, err := h.startAdapter()
	if err != nil {
		return h.recordCleanup(SessionCleanup{SessionID: h.st.ACPSessionID, Reason: KeptNoStart, Error: clip(err.Error(), 512)})
	}
	defer func() {
		h.mu.Lock()
		h.stopping = true
		h.mu.Unlock()
		h.stopAdapter(p)
		// The adapter's exit is journaled by its reaper: wait for it, so
		// the journal is complete before it closes.
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			h.mu.Lock()
			gone := h.ad == nil
			h.mu.Unlock()
			if gone {
				break
			}
		}
	}()
	ictx, cancel := context.WithTimeout(ctx, setupTimeout)
	init, err := p.client.Initialize(ictx, clientInfo)
	cancel()
	err = redact.Op("initialize", err) // the adapter's answer by its code only
	if err == nil {
		h.mu.Lock()
		err = h.commitLocked(RecAdapterReady, 0, adapterReady{ProtocolVersion: init.ProtocolVersion, AgentInfo: init.AgentInfo, Capabilities: init.Raw})
		h.mu.Unlock()
	}
	if err != nil {
		out := SessionCleanup{SessionID: h.st.ACPSessionID, Reason: KeptNoStart, Error: clip(err.Error(), 512)}
		if ctx.Err() != nil {
			out = SessionCleanup{SessionID: h.st.ACPSessionID, Reason: h.stopped()}
		}
		return h.recordCleanup(out)
	}
	return h.adapterDelete(ctx, p)
}

// JournalFacts are what a closed session's journal says of its harness
// session: its id (from session_created or session_loaded), whether the
// session closed and whether the adapter deleted it, and what the read found
// of the file (Journal). They are facts of the file as it reads now; whether
// it continues what the ledger imported is the caller's check.
type JournalFacts struct {
	SessionID string
	Closed    bool
	Deleted   bool
	Journal   JournalState
	// Cleanups counts the cleanup records.
	Cleanups int
}

// Inspect reads the journal of a host that may not run, without changing
// it, up to a torn final line (ScanJournal, then FactsOf).
func Inspect(dir string) (JournalFacts, error) {
	records, state, err := ScanJournal(dir)
	if err != nil {
		return JournalFacts{}, err
	}
	return FactsOf(records, state)
}

// FactsOf are the facts of records a read found, in state.
func FactsOf(records []Record, state JournalState) (JournalFacts, error) {
	st := NewState()
	out := JournalFacts{Journal: state}
	for _, r := range records {
		if err := st.Apply(r); err != nil {
			return JournalFacts{}, err
		}
		if r.Type == RecSessionDeleted || r.Type == RecSessionKept {
			out.Cleanups++
		}
	}
	out.SessionID, out.Closed, out.Deleted = st.ACPSessionID, st.Closed, st.SessionDeleted
	return out, nil
}

// SessionBytes measures the harness files of each session id that sessions of
// profile p keep, read-only, with p's launch (harness.SessionSizer); nil when
// its provider's plugin cannot.
func SessionBytes(plugins *harness.Registry, p Profile, getenv func(string) string, ids []string) map[string]int64 {
	h, ok := plugins.Hosted(p.Provider)
	if !ok {
		return nil
	}
	s, ok := h.(harness.SessionSizer)
	if !ok {
		return nil
	}
	return s.SessionBytes(p.launch(plugins), getenv, ids)
}

// settleUncomparable journals the owner's settlement of the last adapter's
// recorded processes that cannot be compared now (uncomparable).
func (h *Host) settleUncomparable() error {
	h.mu.Lock()
	group, procs := h.st.LastPGID, h.st.AdapterProcs
	h.mu.Unlock()
	settled := uncomparable(procs)
	if group == 0 || len(settled) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.commitLocked(RecProcessesSettled, 0, processesSettled{Group: group, Procs: settled,
		Reason: "the owner confirmed at a purge that they stopped"})
}
