package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/redact"
)

// crashHook is a test hook called after each record is durable;
// permissionHook one called as a permission request reaches the sink;
// listenHook wraps the link's listener, as a test's failing Accept.
var (
	crashHook      func(recordType string)
	permissionHook func()
	listenHook     func(net.Listener) net.Listener
)

// setupTimeout bounds waits for adapter setup calls. Ending a wait sends
// nothing; the host then stops the adapter group.
var setupTimeout = 2 * time.Minute

// titleTimeout bounds the wait for session/set_title's answer, which setup
// does not wait for.
const titleTimeout = 15 * time.Second

type Host struct {
	plugins *harness.Registry

	dir  string
	spec Spec
	prof Profile

	mu sync.Mutex // journal, state and the fields below
	j  *Journal
	// spools are the spool files this run wrote that no record names yet.
	spools map[string]files.Spooled
	// quota is the Mac's files quota (0: files.Quota; tests lower it).
	quota int64
	// syncArmed: a sync tick waits, on syncTimer (armSyncLocked).
	syncArmed bool
	syncTimer *time.Timer
	st        *State
	comp      compactor
	ad        *adapterProc
	// started is set once this host started an adapter: the last one the
	// journal records is then its own.
	started bool
	// tier is the latest account notice's tier of this host's adapters, and
	// tierSeq counts the notices: hello's, never journaled.
	tier    string
	tierSeq int64
	// replay is the session/load in progress, whose history is never
	// journaled as new activity; nil when none.
	replay  *loadReplay
	running *adapterProc // adapter the current turn was sent through
	// wakesOwner is the adapter whose reader wrote the last wakes
	// record; only its exit clears them (host-wakes.md).
	wakesOwner *adapterProc
	gate       turnGate // the turns' send and wait state (turn.go)
	// before are the background processes that ran when the last turn
	// started, through adapter ad; err when they could not be listed.
	before struct {
		n     int
		ad    *adapterProc
		procs []Proc
		err   error
	}
	fatal error
	// cycleCancel is the session cycle a cancel stopped last
	// (cancelCycle); memory only: a new host starts a new adapter.
	cycleCancel *cycleCancel
	// stopping is set once by shutdown, close or a journal failure. After it,
	// no adapter starts and nothing more is sent to one.
	stopping bool
	// refusedTyped holds the attempts whose invalid typed fields were refused
	// once; memory only, so a restart allows one more.
	refusedTyped map[string]bool
	// refusedHead holds the attempts whose head was refused as not a commit.
	refusedHead map[string]bool

	// quietSince is when the journal last gained a record.
	quietSince time.Time

	// leaveOut is the newest leave-out list the daemon sent, for the next
	// adapter start (leaveout.go); nil until one came. Guarded by mu.
	leaveOut *harness.LeaveOut

	// autoDelete marks a delete-only host of an automatic try (RunDelete):
	// its records say so, and a stop ends it as interrupted.
	autoDelete bool

	// admit serializes prompt admission, adapter (re)starts and recovery.
	admit sync.Mutex

	done     chan struct{}
	doneOnce sync.Once
}

type adapterProc struct {
	cmd      *exec.Cmd
	pid      int
	client   *acp.Client
	stdin    io.WriteCloser
	exited   chan struct{}
	waitErr  error
	stopping atomic.Bool
	ready    bool // session set up; guarded by Host.mu
	// frames counts the requests and notifications its reader passed to the
	// sink, as each arrives.
	frames atomic.Int64
	// sleeping marks an adapter a sleep stops, and lateWork that work began
	// during that stop. Guarded by Host.mu.
	sleeping bool
	lateWork bool
	// finished is closed once its exit is handled (adapterExited), after
	// its reader passed every frame it read; nil for an adapter a unit
	// test builds without a process.
	finished chan struct{}
	// observed is the latest configuration the adapter showed, in its
	// reader's order; applying is set while Cuejack applies settings, and
	// settled once they were committed (speed.go). Guarded by Host.mu.
	observed []acp.ConfigOption
	applying bool
	settled  bool
	// zone is the time zone the adapter's harness formats local times in,
	// from the TZ of the environment it was started with (zoneOf); nil when
	// it cannot be resolved.
	zone *time.Location
	// home is the home directory the adapter uses, from the environment it
	// was started with (homeOf); "" when its plugin cannot say.
	home string
	// wakes reads the session's own background work from this process's
	// frames (host-wakes.md); nil when the provider gives none. Guarded
	// by Host.mu.
	wakes harness.WakeReader
	// tierOf reads the adapter's account notice, nil when the provider's
	// plugin reads none. Guarded by Host.mu.
	tierOf harness.TierReader
	// wish is the owner's leave-out list this adapter started with, and
	// leftOut what its plugin applied of it (nil for a provider that takes
	// none); toldLeaveOut whether a prompt told the agent (leaveout.go).
	// Guarded by Host.mu.
	wish         harness.LeaveOut
	leftOut      *harness.LeftOut
	toldLeaveOut bool

	seenMu   sync.Mutex
	seen     map[int]Proc // descendants observed while it ran
	overflow bool         // too many to track: no stop evidence
}

const maxTrackedProcs = 4096

func (p *adapterProc) tracked() ([]Proc, bool) {
	p.seenMu.Lock()
	defer p.seenMu.Unlock()
	out := make([]Proc, 0, len(p.seen))
	for _, v := range p.seen {
		out = append(out, v)
	}
	return out, p.overflow
}

// killGroup SIGKILLs the adapter's process group only while that group id
// can be nobody else's: the leader is unreaped, so its pid cannot be reused,
// or no process holds the pid, so a group with that id is what is left of
// the adapter's. The check precedes the signal by the time a reap takes; a
// reaped and reused pid inside that window is not otherwise excluded.
func (p *adapterProc) killGroup() {
	if !p.dead() || pidFree(p.pid) {
		_ = signalGroup(p.pid, syscall.SIGKILL)
	}
}

func (p *adapterProc) dead() bool {
	select {
	case <-p.exited:
		return true
	default:
		return false
	}
}

// openHost reads the spec and profile of the host directory dir, opens its
// journal and replays it. The caller holds the ownership lock and closes
// h.j; on error nothing stays open.
func openHost(plugins *harness.Registry, dir string) (*Host, error) {
	spec, err := ReadSpec(plugins, dir)
	if err != nil {
		return nil, err
	}
	prof, err := spec.Profile.Effective(plugins)
	if err != nil {
		return nil, err
	}
	j, records, err := OpenJournal(filepath.Join(dir, JournalFile))
	if err != nil {
		return nil, err
	}
	st := NewState()
	quiet := time.Now()
	for _, r := range records {
		if err := st.Apply(r); err != nil {
			j.Close()
			return nil, err
		}
		if at, err := time.Parse(time.RFC3339Nano, r.At); err == nil {
			quiet = at
		}
	}
	return &Host{plugins: plugins, dir: dir, spec: spec, prof: prof, j: j, st: st, quietSince: quiet, done: make(chan struct{}),
		comp: compactor{reader: limitReader(plugins, prof.Provider), editor: editReader(plugins, prof.Provider),
			words: wordsReader(plugins, prof.Provider)}}, nil
}

// Run is the host process, with the daemon binary's plugins. It fails with ErrHostRunning without acting when
// another process holds the ownership lock, and with an error for a closed
// session: a relaunch that does not take over exits non-zero and says why.
func Run(ctx context.Context, plugins *harness.Registry, dir string) error {
	if err := lockUntilExit(dir); err != nil {
		return err
	}
	// Every earlier host has exited, so no one else writes host.log.
	cutOwnLog(filepath.Join(dir, "host.log"))
	h, err := openHost(plugins, dir)
	if err != nil {
		return err
	}
	defer h.j.Close()
	if h.st.Closed {
		return errors.New("the session is closed; its host does not start again")
	}
	if err := files.RealFolder(filepath.Join(dir, files.SpoolDir)); err != nil {
		return err
	}
	// No call is open before the socket listens: a spool file no record
	// names was a call that never recorded.
	h.sweepSpoolLocked(0)
	started := hostStarted{Generation: h.st.Generation + 1, PID: os.Getpid()}
	if self, err := Identify(started.PID); err == nil && len(self) == 1 {
		started.PGID, started.Start = self[0].PGID, self[0].Start
	}
	h.mu.Lock()
	err = h.commitLocked(RecHostStarted, 0, started)
	if err == nil {
		// The previous host's adapter is gone or no longer this host's.
		err = h.clearWakesLocked("the host restarted")
	}
	h.mu.Unlock()
	if err != nil {
		return err
	}
	ln, err := h.listen()
	if err != nil {
		return err
	}
	defer os.Remove(filepath.Join(dir, SocketFile))
	defer ln.Close()
	if listenHook != nil {
		ln = listenHook(ln)
	}
	go h.serve(ln)
	go h.recoverAtStart()
	go h.reapSpool(spoolReapEvery)
	select {
	case <-ctx.Done():
		h.shutdown("signal")
	case <-h.done:
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fatal
}

func (h *Host) listen() (net.Listener, error) {
	path := filepath.Join(h.dir, SocketFile)
	// The lock is held, so any socket file left here belongs to a dead host.
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (h *Host) finish() { h.doneOnce.Do(func() { close(h.done) }) }

// failLocked stops the host after a journal failure: nothing more can be
// recorded, so nothing more may be acknowledged or sent.
func (h *Host) failLocked(err error) error {
	if h.fatal == nil {
		h.fatal = err
		h.stopping = true
		if p := h.ad; p != nil {
			p.stopping.Store(true)
			p.killGroup()
		}
		h.finish()
	}
	return h.fatal
}

// appendLocked writes a record. A timeline record (TimelineKinds) waits for
// the sync tick, a state record's sync or a link call's; every other record
// is durable when this returns.
func (h *Host) appendLocked(typ string, turn int, data any) error {
	if h.fatal != nil {
		return h.fatal
	}
	r, err := h.j.Append(typ, turn, data)
	if err == nil {
		err = h.st.Apply(r)
		h.quietSince = time.Now()
	}
	if err == nil && !TimelineKinds[typ] {
		if err = h.j.Sync(); err == nil {
			h.disarmSyncLocked()
		}
	} else if err == nil {
		h.armSyncLocked()
	}
	if err != nil {
		return h.failLocked(err)
	}
	return nil
}

// commitLocked appends a state record, which makes the journal durable up
// to it, and is a crash point of the tests.
func (h *Host) commitLocked(typ string, turn int, data any) error {
	if err := h.appendLocked(typ, turn, data); err != nil {
		return err
	}
	// A timeline record given here is synced too.
	if err := h.syncLocked(); err != nil {
		return err
	}
	if crashHook != nil {
		crashHook(typ)
	}
	return nil
}

func (h *Host) syncLocked() error {
	if h.fatal != nil {
		return h.fatal
	}
	if err := h.j.Sync(); err != nil {
		return h.failLocked(err)
	}
	h.disarmSyncLocked()
	return nil
}

// armSyncLocked starts the sync tick when none waits: TimelineSync from now
// the host syncs what waits then. It is called when a timeline record or
// buffered message text starts to wait, so a host with nothing unsynced has
// no timer and does not wake.
func (h *Host) armSyncLocked() {
	if h.syncArmed {
		return
	}
	h.syncArmed = true
	h.syncTimer = time.AfterFunc(timelineSync, h.syncTick)
}

// disarmSyncLocked stops the tick after a sync left nothing waiting: no
// unsynced record and no buffered text. A tick that already fired runs
// and finds nothing.
func (h *Host) disarmSyncLocked() {
	if h.syncArmed && h.comp.text.Len() == 0 && h.syncTimer.Stop() {
		h.syncArmed = false
	}
}

// syncTick moves buffered message text into the journal and makes every
// record durable and readable. What starts to wait after it arms the next.
func (h *Host) syncTick() {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.done:
		return
	default:
	}
	for _, a := range h.comp.flushText() {
		_ = h.appendLocked(RecActivity, h.comp.turn, a)
	}
	_ = h.syncLocked()
	h.syncArmed = false
}

func (h *Host) millis(v, def int) time.Duration {
	if v <= 0 {
		v = def
	}
	return time.Duration(v) * time.Millisecond
}

// shutdown stops the adapter group on a signal. The turn in flight, if any,
// is recovered by the next host from the journal.
func (h *Host) shutdown(reason string) {
	h.mu.Lock()
	h.stopping = true
	p := h.ad // registered from its start, so an adapter still initializing is stopped too
	h.mu.Unlock()
	if p != nil {
		h.stopAdapter(p)
	}
	h.mu.Lock()
	_ = h.commitLocked(RecHostStopped, 0, map[string]string{"reason": reason})
	h.mu.Unlock()
	h.finish()
}

// sink journals every adapter frame before the client acts on it. It puts the
// host's words in ACP's auth error, the answer to any request, before the
// request's caller has it: the adapter's text can name the account.
func (h *Host) sink(p *adapterProc) acp.Sink {
	return func(in acp.Inbound) error {
		if e := in.Frame.Error; e != nil && e.Code == acp.CodeAuthRequired {
			e.Message, e.Data = h.signInText(), nil
		}
		var after func()
		if !in.Frame.IsResponse() {
			p.frames.Add(1)
		}
		if in.Permission != nil && permissionHook != nil {
			permissionHook()
		}
		h.mu.Lock()
		err := func() error {
			if h.fatal != nil {
				return h.fatal
			}
			switch {
			case in.Update != nil:
				if r := h.replay; r != nil && r.adapter == p {
					if text, ok := in.Update.Text(); ok && in.Update.Kind == "user_message_chunk" && r.scan != nil {
						r.scan.write(text)
					}
					return nil
				}
				if err := h.activityLocked(p, *in.Update); err != nil {
					return err
				}
				if err := h.harnessSettingsLocked(p, *in.Update); err != nil {
					return err
				}
				return h.wakesLocked(p, in.Frame.Method, in.Frame.Params)
			case in.Permission != nil:
				var err error
				after, err = h.permissionLocked(p, *in.Permission)
				return err
			case in.Question != nil:
				var err error
				after, err = h.questionLocked(p, *in.Question)
				return err
			case in.Completed != "":
				return h.completedLocked(in.Completed)
			case in.Withdrawn != nil:
				var err error
				after, err = h.withdrawnLocked(p, in.Withdrawn)
				return err
			case in.Frame.Invalid != nil:
				return h.appendLocked(RecAdapterOutput, 0, map[string]string{"text": clip(string(in.Frame.Raw), 2048)})
			case in.Frame.IsNotification():
				h.tierLocked(p, in.Frame.Method, in.Frame.Params)
				return h.wakesLocked(p, in.Frame.Method, in.Frame.Params)
			}
			return nil
		}()
		h.mu.Unlock()
		if err == nil && after != nil {
			after()
		}
		return err
	}
}

// turnForActivityLocked attributes updates from the adapter that carries the
// last turn to that turn; anything else (setup, recovery loads) is session-level.
func (h *Host) turnForActivityLocked(p *adapterProc) int {
	if t := h.st.Last(); t != nil && p == h.running {
		return t.N
	}
	return 0
}

func (h *Host) activityLocked(p *adapterProc, u acp.Update) error {
	turn := h.turnForActivityLocked(p)
	for _, a := range h.comp.add(turn, u) {
		if err := h.appendLocked(RecActivity, turn, a); err != nil {
			return err
		}
	}
	if h.comp.text.Len() > 0 {
		h.armSyncLocked() // message text waits in the buffer
	}
	return nil
}

func (h *Host) flushActivityLocked() error {
	for _, a := range h.comp.flush() {
		if err := h.appendLocked(RecActivity, h.comp.turn, a); err != nil {
			return err
		}
	}
	return nil
}

// permissionLocked records a held approval with its request verbatim, so an
// approver sees the exact operation. It is answered later by the link, a
// cancel, or profile policy. autoAllow matches only the tool name the adapter
// itself sends in the request (toolCall.name), never display text.
func (h *Host) permissionLocked(p *adapterProc, req acp.PermissionRequest) (func(), error) {
	if err := h.flushActivityLocked(); err != nil {
		return nil, err
	}
	t := h.st.Last()
	turn := 0
	if t != nil {
		turn = t.N
	}
	id := fmt.Sprintf("apr_%d", len(h.st.ApprovalOrder)+1)
	req.ToolCall.Title = clipTitle(req.ToolCall.Title)
	// A request too large to journal and relay whole is never shown in
	// part: it is recorded without its params and refused by policy.
	request, oversized := req.Raw, len(req.Raw) > maxRequestBytes
	tool := ApprovalTool{ToolCallRef: req.ToolCall}
	if oversized {
		// Its options came in the same oversized params: only the one
		// that refuses is kept.
		request = json.RawMessage(fmt.Sprintf(`{"omittedBytes":%d}`, len(req.Raw)))
		req.Options = rejectOnly(req.Options)
	} else {
		tool.Detail = toolDetail(req.Raw)
	}
	if err := h.commitLocked(RecApprovalRequested, turn, approvalRequested{ApprovalID: id, RPCID: req.ID, Request: request, ToolCall: tool, Options: req.Options}); err != nil {
		return nil, err
	}
	a := h.st.Approvals[id]
	switch {
	case oversized:
		return h.decideLocked(p, a, rejectOutcome(req.Options), "policy")
	case t != nil && t.CancelRequested:
		return h.decideLocked(p, a, acp.Cancelled(), "cancel")
	case req.ToolCall.Name != "" && contains(h.prof.AutoAllow, req.ToolCall.Name):
		for _, o := range req.Options {
			if o.Kind == "allow_once" {
				return h.decideLocked(p, a, acp.Selected(o.OptionID), "policy")
			}
		}
	case h.prof.Permissions == PermissionsReject:
		return h.decideLocked(p, a, rejectOutcome(req.Options), "policy")
	}
	return nil, nil
}

// maxRequestBytes bounds the permission request params a host journals and
// relays (each pending one also travels in hello).
const maxRequestBytes = 1 << 20

// rejectOnly keeps the first reject option, if any.
func rejectOnly(options []acp.PermissionOption) []acp.PermissionOption {
	for _, o := range options {
		if strings.HasPrefix(o.Kind, "reject") {
			return []acp.PermissionOption{o}
		}
	}
	return nil
}

// rejectOutcome is the first reject option, else cancelled.
func rejectOutcome(options []acp.PermissionOption) acp.PermissionOutcome {
	for _, o := range options {
		if strings.HasPrefix(o.Kind, "reject") {
			return acp.Selected(o.OptionID)
		}
	}
	return acp.Cancelled()
}

// decideLocked makes the decision durable and returns the write that sends
// it; the caller runs it after unlocking.
func (h *Host) decideLocked(p *adapterProc, a *Approval, outcome acp.PermissionOutcome, by string) (func(), error) {
	if err := h.commitLocked(RecApprovalDecided, a.Turn, approvalDecided{ApprovalID: a.ID, Outcome: outcome.Outcome, OptionID: outcome.OptionID, By: by}); err != nil {
		return nil, err
	}
	rpcID := a.RPCID
	return func() {
		if p != nil {
			// A failed write means the adapter is gone; its exit is handled there.
			_ = p.client.AnswerPermission(rpcID, outcome)
		}
	}, nil
}

func (h *Host) withdrawnLocked(p *adapterProc, rpcID []byte) (func(), error) {
	for _, a := range h.st.Pending(0) {
		if bytes.Equal(bytes.TrimSpace(a.RPCID), bytes.TrimSpace(rpcID)) {
			if err := h.commitLocked(RecApprovalWithdrawn, a.Turn, approvalRef{ApprovalID: a.ID, Reason: "agent cancelled the request"}); err != nil {
				return nil, err
			}
			id := a.RPCID
			return func() { _ = p.client.AnswerPermission(id, acp.Cancelled()) }, nil
		}
	}
	after, _, err := h.questionWithdrawnLocked(p, rpcID)
	return after, err
}

func (h *Host) bridgeServer() acp.StdioServer {
	vars := h.bridgeEnv().ServerEnv()
	env := make([]acp.EnvVariable, 0, len(vars))
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		env = append(env, acp.EnvVariable{Name: k, Value: vars[k]})
	}
	return acp.StdioServer{Name: harness.BridgeServer, Command: h.spec.Bridge.Command, Args: h.spec.Bridge.Args, Env: env}
}

func groupAlive(pgid int) bool {
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// waitGroupGone polls until no process remains in the group, within d.
func waitGroupGone(pgid int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for groupAlive(pgid) {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// reuseMargin covers whole-second start times and small clock steps.
const reuseMargin = 2 * time.Second

// adapterGroupGone reports, without signalling, whether no process remains
// in the recorded adapter group pgid, led by leader. An id that exists may
// be reused: a group id is not reused while a member of the group lives,
// and no new process gets a pid that is still a group's id. So a process
// with pid pgid that is shown to be another than the leader
// (adapterLeader.replacedBy) means the old group ended before it. A group
// without a process of its pid still has old members; a start that cannot
// be read or compared proves nothing. Both are not gone.
func adapterGroupGone(pgid int, leader adapterLeader) bool {
	if !groupAlive(pgid) {
		return true
	}
	now, err := readLeaderStart(pgid)
	return err == nil && leader.replacedBy(now)
}

// waitAdapterGroupGone waits, within d, until adapterGroupGone holds; it
// reads the leader's start time only before and after the wait.
func waitAdapterGroupGone(pgid int, leader adapterLeader, d time.Duration) bool {
	return adapterGroupGone(pgid, leader) || waitGroupGone(pgid, d) || adapterGroupGone(pgid, leader)
}

// stopAdapter stops an adapter this host started and reports termination
// evidence:
//  1. snapshot the adapter's descendants by parent pid (bounded);
//  2. make the snapshot, or the fact that it failed, durable before any signal;
//  3. kill the adapter's group, unless its pid can no longer be proven ours;
//  4. kill the snapshot and the groups it leads, re-checking each identity
//     immediately before signalling;
//  5. confirm the group, the snapshot and every descendant seen earlier are gone.
//
// A failed enumeration or a skipped identity is unverifiable: no evidence.
// Work a tool detached and reparented before it was ever observed is not seen.
func (h *Host) stopAdapter(p *adapterProc) bool {
	p.stopping.Store(true)
	snap, snapErr := descendants(p.pid)
	unverifiable := snapErr != nil
	h.mu.Lock()
	err := h.commitLocked(RecStopSnapshot, 0, stopSnapshot{AdapterPID: p.pid, Procs: snap, Unverifiable: unverifiable, Reason: errText(snapErr)})
	h.mu.Unlock()
	_ = p.stdin.Close()
	p.killGroup()
	if crashHook != nil {
		crashHook("stop:group-killed")
	}
	// A descendant seen earlier that its parent's exit left behind (a CLI's
	// background job, when the CLI ended first) is in no snapshot: it is
	// stopped while it keeps its identity; one that changed is gone. Each
	// was journaled when it was seen.
	seen, _ := p.tracked()
	_, _ = SignalIdentified(startedSince(seen, snap), syscall.SIGKILL, true)
	if !unverifiable {
		if skipped, kerr := SignalIdentified(snap, syscall.SIGKILL, true); skipped > 0 || kerr != nil {
			unverifiable = true
			h.mu.Lock()
			_ = h.commitLocked(RecStopSnapshot, 0, stopSnapshot{AdapterPID: p.pid, Unverifiable: true,
				Reason: fmt.Sprintf("%d processes changed identity or could not be checked before signalling %v", skipped, errText(kerr))})
			h.mu.Unlock()
		}
	}
	select {
	case <-p.exited:
	case <-time.After(exitWait):
		return false
	}
	if p.finished != nil {
		// Its reader is drained and its exit handled before the stop ends:
		// nothing it sent can arrive after the caller goes on. A stop that
		// times out here is incomplete; ensureAdapter still waits for it.
		select {
		case <-p.finished:
		case <-time.After(readerWait):
			return false
		}
	}
	seen, overflow := p.tracked()
	// A left-behind descendant whose identity could not be read before the
	// kill above (ps can stall past its bound under load) is still ours to
	// stop: it is signalled again while it keeps its identity. One that is
	// already gone costs no listing.
	_, _ = SignalIdentified(startedSince(seen, snap), syscall.SIGKILL, true)
	left, werr := waitGone(append(snap, seen...), 5*time.Second)
	return err == nil && !unverifiable && werr == nil && !overflow && len(left) == 0 && waitGroupGone(p.pid, 5*time.Second)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// watchProcesses journals the adapter's descendants as they appear, so a
// later host can check that they are gone even though it cannot walk them.
func (h *Host) watchProcesses(p *adapterProc) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-p.exited:
			return
		case <-h.done:
			return
		case <-tick.C:
		}
		h.observeProcesses(p)
	}
}

func (h *Host) observeProcesses(p *adapterProc) {
	rows, err := watchedTable()
	if err != nil {
		return
	}
	h.recordProcesses(p, under(p.pid, rows))
}

// recordProcesses keeps list, the adapter's descendants in one listing, for
// the stop and journals the new ones. It reports whether each of them is
// kept: past maxTrackedProcs no new one is, and none after the adapter's
// exit, when its pid can be another process's in the listing.
func (h *Host) recordProcesses(p *adapterProc, list []Proc) bool {
	if p.dead() {
		return false
	}
	all := true
	var fresh []Proc
	p.seenMu.Lock()
	for _, d := range list {
		if old, ok := p.seen[d.PID]; ok && old.Start == d.Start {
			continue
		}
		if len(p.seen) >= maxTrackedProcs {
			p.overflow, all = true, false
			break
		}
		p.seen[d.PID] = d
		fresh = append(fresh, d)
	}
	p.seenMu.Unlock()
	if len(fresh) > 0 {
		h.mu.Lock()
		_ = h.appendLocked(RecAdapterProcesses, 0, adapterProcesses{AdapterPID: p.pid, Procs: fresh})
		h.mu.Unlock()
	}
	return all
}

// background lists the adapter's processes outside its process group that
// run now: the CLIs run tool commands, background jobs included, in groups of
// their own, while the adapter's own helpers (the CLI, its MCP servers) stay
// in its group. It leaves out the helpers that the CLI runs outside that group
// (harness.HelperStarter). It walks the tree and also checks the descendants
// observed before, which a setsid'd job may have left. It is an observation at
// one moment, not a promise that the executor will go on.
func (h *Host) background(p *adapterProc) ([]Proc, error) {
	rows, err := psTable()
	if err != nil {
		return nil, err
	}
	return h.backgroundIn(p, rows)
}

// backgroundIn is background over a listing that the caller read.
func (h *Host) backgroundIn(p *adapterProc, rows map[int]psRow) ([]Proc, error) {
	seen, _ := p.tracked()
	left, err := remaining(seen)
	if err != nil {
		return nil, err
	}
	out := []Proc{}
	have := map[int]bool{}
	for _, d := range append(under(p.pid, rows), left...) {
		if d.PGID != p.pid && !have[d.PID] {
			have[d.PID] = true
			out = append(out, d)
		}
	}
	return h.withoutHelpers(p, out, rows), nil
}

// withoutHelpers drops from list the processes that the session's plugin says
// its CLI runs for itself. The arguments are read once per process now; one
// whose arguments cannot be read has none, so it stays.
func (h *Host) withoutHelpers(p *adapterProc, list []Proc, rows map[int]psRow) []Proc {
	plugin, _ := h.plugins.Hosted(h.prof.Provider)
	starter, ok := plugin.(harness.HelperStarter)
	if !ok || len(list) == 0 {
		return list
	}
	procs := make([]harness.Process, 0, len(list))
	for _, d := range list {
		args, _ := processArgs(d.PID)
		parent := rows[d.PID].ppid
		procs = append(procs, harness.Process{PID: d.PID, PPID: parent, PGID: d.PGID, Args: args,
			Direct: parent != 0 && rows[parent].PGID == p.pid})
	}
	helpers := starter.Helpers(procs)
	return slices.DeleteFunc(list, func(d Proc) bool { return slices.Contains(helpers, d.PID) })
}

// startedSince keeps the processes of now that were not in before, by pid
// and start time, so a reused pid counts as new.
func startedSince(now, before []Proc) []Proc {
	was := map[Proc]bool{}
	for _, p := range before {
		was[Proc{PID: p.PID, Start: p.Start}] = true
	}
	out := []Proc{}
	for _, p := range now {
		if !was[Proc{PID: p.PID, Start: p.Start}] {
			out = append(out, p)
		}
	}
	return out
}

// earlierAdapterGone checks, without signalling, that the last adapter an
// earlier host recorded is gone: its group (adapterGroupGone) and every
// descendant it journaled.
func (h *Host) earlierAdapterGone(group int, leader adapterLeader, procs []Proc, unverifiable bool) bool {
	if unverifiable {
		return false // an earlier stop could not see or check everything
	}
	wait := h.millis(h.spec.RecoveryMillis, defaultRecoveryMillis)
	if group != 0 && !waitAdapterGroupGone(group, leader, wait) {
		return false
	}
	left, err := waitGone(procs, wait)
	return err == nil && len(left) == 0
}

// ensureAdapter returns a ready adapter with the session created or loaded
// and the profile applied. With scan (a turn's recovery) the session is
// always loaded, and scan searches the user text the load replayed. next is
// the settings of the prompt that needs the adapter, or nil
// (setupSession). The caller holds h.admit.
func (h *Host) ensureAdapter(scan *nonceScan, next *Settings) (*adapterProc, error) {
	h.mu.Lock()
	p := h.ad
	ready := p != nil && p.ready
	h.mu.Unlock()
	// An adapter being stopped is never reused, also when its stop failed and
	// it lives on: it is stopped again, and no adapter starts while its group
	// remains.
	if p != nil && !p.dead() && !p.stopping.Load() && ready && scan == nil {
		return p, nil
	}
	if p != nil && !p.dead() {
		h.stopAdapter(p)
	}
	if p != nil && p.finished != nil {
		select {
		case <-p.finished:
		default:
			// Its reader still holds frames it read: they belong to it, so no
			// adapter replaces it yet.
			return nil, errReaderBusy
		}
	}
	// The previous adapter's group and recorded descendants must be gone
	// before another process opens the same session, even if its leader
	// was reaped. An earlier host's adapter normally exits on stdin EOF; its
	// recorded processes are never signalled. The unverifiable
	// flag decides a turn's evidence (recoverTurn), not whether the
	// previous adapter still holds the session.
	if err := h.priorAdapterGone(); err != nil {
		return nil, err
	}
	p, err := h.startSession(scan, "", next)
	var failed *resumeFailed
	if errors.As(err, &failed) {
		// A resume that failed or did not answer leaves its adapter in an
		// unknown state: it is stopped, and a fresh adapter loads the session
		// with a setup budget of its own.
		if err = h.priorAdapterGone(); err == nil {
			p, err = h.startSession(scan, failed.Error(), next)
		}
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// readerWait bounds a stop's wait for the adapter's reader.
var readerWait = 10 * time.Second

// exitWait bounds a stop's wait for the killed adapter's exit; a stop
// that times out is incomplete.
var exitWait = 10 * time.Second

// errReaderBusy refuses a new adapter while the previous adapter's reader
// still holds frames it read.
var errReaderBusy = errors.New("the previous adapter's last frames are not handled yet")

// resumeFailed is a session/resume that failed; its adapter was stopped.
type resumeFailed struct{ err error }

func (e *resumeFailed) Error() string { return e.err.Error() }
func (e *resumeFailed) Unwrap() error { return e.err }

// setupError is a failed setup stage. Its text is the stage and the error's
// text: a prompt's refusal gives the agent the adapter's message. Its
// description, for a log line or a stored status, is the stage and
// redact.Cause: the adapter's message never reaches either.
type setupError struct {
	stage string
	err   error
}

func (e *setupError) Error() string    { return e.stage + ": " + e.err.Error() }
func (e *setupError) Describe() string { return e.stage + ": " + redact.Cause(e.err) }
func (e *setupError) Unwrap() error    { return e.err }

// startSession starts an adapter and sets up its session; on a failure it
// stops that adapter. resumeErr, when set, is why a resume failed before:
// the session is loaded and the record says why.
func (h *Host) startSession(scan *nonceScan, resumeErr string, next *Settings) (*adapterProc, error) {
	p, err := h.startAdapter()
	if err != nil {
		return nil, err
	}
	err = h.setupSession(p, scan, resumeErr, next)
	h.mu.Lock()
	if err == nil && h.stopping {
		err = errors.New("host is stopping")
	}
	if err == nil {
		p.ready = true
	}
	h.mu.Unlock()
	if err != nil {
		h.stopAdapter(p)
		h.mu.Lock()
		if h.ad == p {
			h.ad = nil
		}
		h.mu.Unlock()
		return nil, err
	}
	return p, nil
}

// bridgeEnv is what the adapter environment needs to carry the bridge.
func (h *Host) bridgeEnv() harness.BridgeEnv {
	return harness.BridgeEnv{Bridge: h.spec.Bridge, Socket: filepath.Join(h.dir, SocketFile), Incarnation: h.spec.Incarnation}
}

func (h *Host) startAdapter() (*adapterProc, error) {
	argv := h.prof.Adapter.Command
	// The host directory is <state>/hosts/<session>.
	be := h.bridgeEnv()
	h.mu.Lock()
	wish := h.nextLeaveOutLocked()
	h.mu.Unlock()
	env, leftOut, err := h.prof.adapterEnv(h.plugins, filepath.Dir(filepath.Dir(h.dir)), os.Environ(), &be, &wish)
	if err != nil {
		return nil, err
	}
	if hl, ok := adapterLogger(h.plugins, h.prof.Provider); ok {
		// The harness's own log is the session's file, cut here as
		// adapter.stderr is.
		logFile := filepath.Join(h.dir, HarnessLogFile)
		cutOwnLog(logFile)
		argv = append(argv[:len(argv):len(argv)], hl.LogArgs(logFile)...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = h.spec.Cwd, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// The adapter writes its stderr file itself, so the file stays open to
	// every process that inherits it, whatever host is alive. The host cuts
	// it here, before the adapter gets it.
	logPath := filepath.Join(h.dir, stderrFile)
	cutOwnLog(logPath)
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd.Stderr = logf
	// Start and register under the lock: shutdown either prevents the start
	// or finds the process, even while it is still initializing. The pipes
	// are made after the check, since only Start closes their child ends.
	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		return nil, errors.New("host is stopping")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		h.mu.Unlock()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		h.mu.Unlock()
		return nil, err
	}
	p := &adapterProc{cmd: cmd, pid: cmd.Process.Pid, stdin: stdin, exited: make(chan struct{}), finished: make(chan struct{}), seen: map[int]Proc{}, zone: zoneOf(env), home: homeOf(h.plugins, h.prof.Provider, env), wish: wish, leftOut: leftOut}
	p.wakes = wakeReader(h.plugins, h.prof.Provider)
	p.tierOf = tierReader(h.plugins, h.prof.Provider)
	h.ad, h.started = p, true
	// The unreaped child's start time lets a later host tell its group from
	// another that reuses the id (adapterGroupGone).
	rec := adapterStarted{PID: p.pid, PGID: p.pid, Argv: argv}
	if s, serr := readLeaderStart(p.pid); serr == nil {
		rec.setStart(s)
	}
	err = h.commitLocked(RecAdapterStarted, 0, rec)
	p.client = acp.NewClient(stdout, stdin, h.sink(p))
	h.mu.Unlock()
	go func() {
		p.waitErr = cmd.Wait()
		close(p.exited)
		// Wait closed stdout: the reader ends once it passed what it read, so
		// a request read before the exit is journaled before the exit settles
		// what was pending.
		<-p.client.Done()
		h.adapterExited(p)
		close(p.finished)
	}()
	if err != nil {
		h.stopAdapter(p)
		return nil, err
	}
	go h.watchProcesses(p)
	return p, nil
}

func (h *Host) setupSession(p *adapterProc, scan *nonceScan, resumeErr string, next *Settings) error {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	init, err := p.client.Initialize(ctx, clientInfo)
	if err != nil {
		return &setupError{"initialize", err}
	}
	h.mu.Lock()
	err = h.commitLocked(RecAdapterReady, 0, adapterReady{ProtocolVersion: init.ProtocolVersion, AgentInfo: init.AgentInfo, Capabilities: init.Raw})
	sessionID, options, modes := h.st.ACPSessionID, h.st.ConfigOptions, h.st.Modes
	h.mu.Unlock()
	if err != nil {
		return err
	}
	if init.ProtocolVersion != acp.ProtocolVersion {
		return redact.Fixed(fmt.Sprintf("adapter speaks ACP protocol %d, not %d", init.ProtocolVersion, acp.ProtocolVersion))
	}
	if !init.AgentCapabilities.LoadSession {
		return redact.Fixed("adapter does not support session/load, which recovery requires")
	}
	// A plugin may attach the bridge itself instead: through the adapter's
	// environment, where its harness can pre-approve the report tool, or in
	// its session `_meta` (harness.Hosted.BridgeInSession).
	servers := []acp.StdioServer{h.bridgeServer()}
	if !bridgeInSession(h.plugins, h.prof.Provider) {
		servers = nil
	}
	// The same launch as the adapter's environment: the leave-out list goes
	// with new, resume and load alike.
	launch := h.prof.launch(h.plugins)
	wish, leftOut := leaveOutRecord(p)
	if leftOut != nil {
		launch.LeaveOut = leftOut.Applied
	}
	be := h.bridgeEnv()
	meta := sessionMeta(h.plugins, h.prof.Provider, launch, &be)
	if sessionID == "" {
		s, err := p.client.NewSession(ctx, acp.NewSessionRequest{Cwd: h.spec.Cwd, McpServers: servers, Meta: meta})
		if err != nil {
			return &setupError{"session/new", err}
		}
		sessionID, options, modes = s.SessionID, s.ConfigOptions, s.Modes
		h.mu.Lock()
		err = h.commitLocked(RecSessionCreated, 0, sessionRecord{SessionID: s.SessionID, ConfigOptions: s.ConfigOptions, Modes: s.Modes, LeaveOut: wish, LeftOut: leftOut})
		h.mu.Unlock()
		if err != nil {
			return err
		}
		startTitle(p, init.Raw, h.spec.Title, s.SessionID)
	} else {
		// A start that is not a turn's recovery resumes the session without a
		// replay when the adapter offers it; recovery searches the replay for
		// the prompt nonce, so it always loads.
		rec := sessionRecord{SessionID: sessionID, Purpose: "resume", ResumeError: clip(resumeErr, 512), LeaveOut: wish, LeftOut: leftOut}
		var s acp.SessionSetup
		resumed := false
		if scan == nil && resumeErr == "" && acp.ResumeSupported(init.Raw) {
			s, err = p.client.ResumeSession(ctx, acp.ResumeSessionRequest{SessionID: sessionID, Cwd: h.spec.Cwd, McpServers: servers, Meta: meta})
			if err != nil {
				return &resumeFailed{&setupError{"session/resume", err}}
			}
			resumed, rec.Method = true, acp.MethodSessionResume
		}
		if !resumed {
			h.mu.Lock()
			if scan != nil {
				scan.reset() // only the load that answers counts
			}
			h.replay = &loadReplay{adapter: p, scan: scan}
			h.mu.Unlock()
			s, err = p.client.LoadSession(ctx, acp.LoadSessionRequest{SessionID: sessionID, Cwd: h.spec.Cwd, McpServers: servers, Meta: meta})
			h.endReplay(p, err == nil)
		}
		if scan != nil {
			rec.Purpose = "recovery"
		}
		h.mu.Lock()
		if err == nil {
			if s.ConfigOptions != nil {
				options = s.ConfigOptions
			}
			if s.Modes != nil {
				modes = s.Modes
			}
			rec.ConfigOptions, rec.Modes = s.ConfigOptions, s.Modes
			err = h.commitLocked(RecSessionLoaded, 0, rec)
		}
		h.mu.Unlock()
		if err != nil {
			return &setupError{"session/load", err}
		}
	}
	// Every adapter applies the session's targets: the profile's settings
	// plus the adjustments applied so far, never a side effect. A loaded
	// session may come back with other settings (Codex returns to its
	// configured model and mode), so a later adapter restores them; a model
	// the new session lists under another spelling is resolved as at any
	// setup.
	h.mu.Lock()
	prev := h.st.Targets
	targets := maps.Clone(prev.Values)
	if len(targets) == 0 {
		targets = h.prof.settings()
	}
	started := maps.Clone(targets)
	// A new adapter starts with no mode observation of an earlier one: an
	// unverified set_mode belongs to the adapter it was sent to, so the
	// loaded session's own mode is what is in effect, and a target mode is
	// set again. The call's explicit options hold exactly, and the mode stays
	// under the owner's ceiling, at the first setup and at every restore.
	// A prompt with a pending revision leaves every target to it: the one
	// adjustment path applies the revision, restores each target it does not
	// name, and checks the owner's ceiling, before the turn. So a target the
	// session does not offer (a first setup that failed on it) never fails
	// the setup the revision corrects. Only a success moves the targets.
	set, ceiling := targets, h.prof.ceiling()
	pending := next != nil && next.Revision > h.st.AdjustRevision
	if pending {
		set, ceiling = map[string]string{}, nil
	}
	speed := speedOption(h.plugins, h.prof.Provider)
	lm := h.prof.launchMode(h.plugins)
	call := settingsCall{set: set, required: set, strict: h.prof.strict(), ceiling: ceiling, allowed: h.prof.allows, resolves: ResolvesModels(h.plugins, h.prof.Provider), speed: speed,
		observe: h.answerObserver(p), launch: lm}
	p.applying = true
	h.mu.Unlock()
	reported := lm.fromACP(current(options, modes, speed))
	applied, unverified, required, latest, err := setSettings(ctx, p.client, sessionID, options, modes, call)
	committed := holding(required, applied)
	var deferred []string
	if pending {
		committed, deferred = targets, slices.Sorted(maps.Keys(targets))
	}
	rec := settingsRecord{Before: reported, Applied: applied, Unverified: unverified, TargetSet: prev.next(0, nil, started, committed),
		Deferred: deferred, ConfigOptions: latest}
	if err != nil {
		// ACP settings are not transactional: whatever was set stays, and
		// nothing is rolled back. The record says which targets hold, which
		// are unknown and which are unmet; no work prompt follows.
		met, unknown, unmet := settle(set, applied, unverified)
		if c := ceiling; len(c) > 0 && !contains(c, applied["mode"]) && !contains(unmet, "mode") {
			unmet = append(unmet, "mode") // outside the owner's ceiling
		}
		rec.Error, rec.Unmet = err.Error(), unmet
		h.mu.Lock()
		// A failed application is still a commit: the latest state the
		// adapter showed is compared with what the record left in effect.
		jerr := h.commitLocked(RecSettingsApplied, 0, rec)
		if jerr == nil {
			jerr = h.settledLocked(p, true)
		} else {
			_ = h.settledLocked(p, false)
		}
		h.mu.Unlock()
		return errors.Join(&setupError{"profile " + h.prof.Name, fmt.Errorf("%w (%s)", err, describeSettle(met, unknown, unmet, set))}, jerr)
	}
	rec.Cleared = cleared(set, required)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.commitLocked(RecSettingsApplied, 0, rec); err != nil {
		_ = h.settledLocked(p, false)
		return err
	}
	return h.settledLocked(p, true)
}

// startTitle names a new session. A session the client named gets no
// generated title: codex-acp otherwise generates one after the first turn
// with an extra turn in a second, ephemeral Codex thread (from 2.15.0
// read-only, its configured MCP servers disabled). The request is
// written in setup's order, before the settings and the first prompt, but
// setup never waits for its answer: awaitTitle waits on its own bound, and
// the adapter's end ends the wait. The name is a convenience, so a failure is
// written to host.log and the session goes on.
func startTitle(p *adapterProc, caps json.RawMessage, title, sessionID string) {
	title = OneLine(title, 120)
	if title == "" || !acp.TitleSupported(caps) {
		return
	}
	pending, err := p.client.StartSetTitle(sessionID, title)
	if err != nil {
		logTitle(err)
		return
	}
	go awaitTitle(pending, titleTimeout)
}

func awaitTitle(pending *acp.Pending, bound time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	f, err := pending.Wait(ctx)
	if err == nil {
		err = acp.Decode(f, nil)
	}
	if err != nil {
		logTitle(err)
	}
}

// logTitle logs a failed set_title by its class and code only: the adapter's
// message and data are its own text.
func logTitle(err error) {
	fmt.Fprintf(os.Stderr, "cuejack host: session/set_title failed; the session has no title: %s\n", redact.Cause(err))
}

// adjustBeforeTurn applies a prompt's next-turn settings before its intent,
// once per revision. A failed revision fails again without a new attempt, so
// a repeat after a lost reply never starts the turn without its settings.
// The caller holds h.admit.
func (h *Host) adjustBeforeTurn(ad *adapterProc, p PromptParams) *acp.RPCError {
	s := p.Settings
	if s == nil {
		return nil
	}
	h.mu.Lock()
	revision, failed := h.st.AdjustRevision, h.st.AdjustError
	options, modes, sessionID := h.st.ConfigOptions, h.st.Modes, h.st.ACPSessionID
	// The adjustment must hold exactly; the profile's settings and earlier
	// adjustments must hold too, except a side effect the profile allows.
	prev := h.st.Targets
	targets := maps.Clone(prev.Values)
	if len(targets) == 0 {
		targets = h.prof.settings()
	}
	// A revision restores each target it does not name that is not in effect
	// now: a setup left every target to it, or an earlier revision failed.
	// The effort follows the model: a restored model carries the effort
	// target in the same call, compared after the model setter ran (which
	// may move the effort), as a setup does; one the model in effect after
	// this call does not offer is left to the side-effect rule unless strict
	// (setSettingsACP).
	set := maps.Clone(s.Values)
	for _, c := range []string{"mode", "model", "thought_level"} {
		if v := targets[c]; v != "" && s.Values[c] == "" && h.st.Settings[c] != v {
			set[c] = v
		}
	}
	if _, restored := set["model"]; restored && s.Values["model"] == "" && s.Values["thought_level"] == "" && targets["thought_level"] != "" {
		set["thought_level"] = targets["thought_level"]
	}
	call := settingsCall{set: set, required: maps.Clone(targets), strict: h.prof.strict(), ceiling: h.prof.ceiling(), allowed: h.prof.allows,
		prev: maps.Clone(h.st.Settings), prevUnverified: maps.Clone(h.st.Unverified), resolves: ResolvesModels(h.plugins, h.prof.Provider), speed: speedOption(h.plugins, h.prof.Provider), observe: h.answerObserver(ad),
		launch: h.prof.launchMode(h.plugins)}
	if s.Revision > revision {
		ad.applying = true
	}
	h.mu.Unlock()
	// A model change clears a speed the new model lacks, also one the
	// delegation named; only a speed this adjustment names is held.
	delete(call.strict, "speed")
	for k, v := range s.Values {
		call.required[k], call.strict[k] = v, true
	}
	switch {
	case s.Revision < revision || (s.Revision == revision && failed == ""):
		return nil // answered already; the session has it
	case s.Revision == revision:
		return rpcErr(CodeSettings, "next-turn settings could not be applied: %s", failed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	effective, unverified, required, latest, err := setSettings(ctx, ad.client, sessionID, options, modes, call)
	rec := settingsAdjusted{Revision: s.Revision, AttemptID: p.AttemptID, Requested: s.Values, Effective: effective, Unverified: unverified, ConfigOptions: latest,
		Before: call.prev}
	if err != nil {
		rec.Error = err.Error()
	} else {
		// A failed adjustment never becomes a target.
		rec.TargetSet = prev.next(s.Revision, s.Values, call.required, holding(required, effective))
		rec.Cleared = cleared(call.required, required)
	}
	h.mu.Lock()
	jerr := h.commitLocked(RecSettingsAdjusted, 0, rec)
	if jerr == nil {
		// A failed adjustment leaves what the adapter reported in effect
		// too, so a newer update is observed against it as well.
		jerr = h.settledLocked(ad, true)
	} else {
		_ = h.settledLocked(ad, false)
	}
	h.mu.Unlock()
	if jerr != nil {
		return rpcErr(acp.CodeInternalError, "journal: %v", jerr)
	}
	if err != nil {
		return rpcErr(CodeSettings, "next-turn settings could not be applied: %v", err)
	}
	return nil
}

// adapterExited records the exit of an adapter this host started. Its held
// approvals died with its connection. An unexpected exit during a turn is
// recovered like a host restart.
func (h *Host) adapterExited(p *adapterProc) {
	h.mu.Lock()
	msg := ""
	if p.waitErr != nil {
		msg = p.waitErr.Error()
	}
	// The adapter is reaped: release it before anything that can fail, so a
	// journal failure never signals its pid or group.
	if h.ad == p {
		h.ad = nil
	}
	_ = h.commitLocked(RecAdapterExited, 0, adapterExited{PID: p.pid, Observed: "reaped", Error: msg})
	if p.sleeping {
		// Its reader is drained: what is unfinished now ends with it.
		_ = h.lateWorkLocked(p)
	}
	if h.wakesOwner == p {
		h.wakesOwner = nil
		reason := "the adapter exited"
		if p.lateWork {
			reason = SleptReason
		}
		_ = h.clearWakesLocked(reason)
	}
	for _, a := range h.st.Pending(0) {
		_ = h.commitLocked(RecApprovalLost, a.Turn, approvalRef{ApprovalID: a.ID, Reason: "adapter exited while the approval was pending"})
	}
	_ = h.loseQuestionsLocked(0, "adapter exited while the question was pending")
	t := h.st.Last()
	lost := t != nil && !p.stopping.Load() && (t.Phase() == PhaseRunning || t.Phase() == PhaseCancelling)
	h.mu.Unlock()
	if lost {
		go h.recoverTurn(t.N, p)
	}
}

// recoverAtStart settles what the previous host left: held approvals are
// lost, an unfinished turn is recovered, and a missed idle is recorded.
func (h *Host) recoverAtStart() {
	h.mu.Lock()
	for _, a := range h.st.Pending(0) {
		if h.commitLocked(RecApprovalLost, a.Turn, approvalRef{ApprovalID: a.ID, Reason: "host restarted; the request died with its adapter connection"}) != nil {
			h.mu.Unlock()
			return
		}
	}
	if h.loseQuestionsLocked(0, "host restarted; the question died with its adapter connection") != nil {
		h.mu.Unlock()
		return
	}
	// A steer whose answer the previous host never journaled may have
	// reached the adapter: it is unknown, and never sent again.
	for _, s := range h.st.Steers {
		if s.Outcome == SteerPending {
			r := *s
			r.Outcome, r.Reason = SteerUnknown, "the host restarted before the adapter answered the steer"
			if h.commitLocked(RecSteerResult, 0, r) != nil {
				h.mu.Unlock()
				return
			}
		}
	}
	t := h.st.Last()
	if t != nil && t.Verdict == "" && t.Ended && !t.CancelRequested && !t.Idle && t.ReportSeq == 0 {
		_ = h.commitLocked(RecIdle, t.N, idleOf(t, nil, "the host restarted before it listed them"))
	}
	unfinished := t != nil && t.Verdict == "" && (t.Phase() == PhaseRunning || t.Phase() == PhaseCancelling || t.Phase() == PhaseDraining)
	h.mu.Unlock()
	if unfinished {
		h.recoverTurn(t.N, nil)
	}
}

// recoverTurn settles a turn whose adapter was lost. It never resends the
// prompt or an approval decision. Termination evidence is the adapter's
// process group being gone: killed by this host (live), or observed gone
// after a host restart. Without it the turn is uncertain and blocks the
// session. With it, session/load proves receipt only if the prompt nonce is
// replayed: then the turn is interrupted, otherwise uncertain.
func (h *Host) recoverTurn(n int, p *adapterProc) {
	h.admit.Lock()
	defer h.admit.Unlock()
	h.mu.Lock()
	t := h.st.Turn(n)
	if h.stopping || t == nil || t.Verdict != "" || t.Terminated || (t.Ended && !t.CancelRequested) {
		// A stopping host leaves the turn to the next host's recovery.
		h.mu.Unlock()
		return
	}
	oldPID, oldGroup, oldLeader, oldProcs, oldUnverifiable := h.st.AdapterPID, h.st.LastPGID, h.st.LastLeader, h.st.AdapterProcs, h.st.AdapterUnverifiable
	h.mu.Unlock()
	terminated := true
	switch {
	case p != nil:
		terminated = h.stopAdapter(p)
	case oldGroup != 0:
		// After a restart the recorded group and descendants are checked,
		// never signalled. The leader may be reaped while others live on.
		terminated = h.earlierAdapterGone(oldGroup, oldLeader, oldProcs, oldUnverifiable)
		if terminated && oldPID != 0 {
			h.mu.Lock()
			err := h.commitLocked(RecAdapterExited, 0, adapterExited{PID: oldPID, Observed: "group-gone"})
			h.mu.Unlock()
			if err != nil {
				return
			}
		}
	}
	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		return
	}
	if h.adapterLostLocked(t, terminated) != nil || !terminated {
		h.mu.Unlock()
		return
	}
	if t.Ended {
		// A cancelled turn that ended before the host lost its adapter.
		_ = h.commitLocked(RecStopEvidence, n, stopEvidence{Kind: "adapter-processes-gone"})
		h.mu.Unlock()
		return
	}
	h.mu.Unlock()
	scan := &nonceScan{needle: nonceLine(t.Nonce)}
	_, err := h.ensureAdapter(scan, nil)
	h.mu.Lock()
	stopping := h.stopping
	h.mu.Unlock()
	if stopping {
		return
	}
	rec := recoveryRecord{Terminated: true}
	switch {
	case err != nil:
		// A stored reason: the stage and code only.
		rec.Verdict, rec.Reason = PhaseUncertain, "history load failed: "+redact.Cause(err)
	case scan.found:
		rec.Verdict, rec.NonceFound, rec.Reason = PhaseInterrupted, true, "prompt received; the adapter stopped before the turn ended"
	default:
		rec.Verdict, rec.Reason = PhaseUncertain, "prompt nonce not found in the replayed history"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.flushActivityLocked() != nil {
		return
	}
	rec.Activity = t.Activity
	_ = h.commitLocked(RecRecovery, n, rec)
}

// adapterLostLocked records that turn t's approvals and questions died with
// its adapter and, without evidence that the adapter's processes ended, that
// the turn is uncertain.
func (h *Host) adapterLostLocked(t *Turn, terminated bool) error {
	for _, a := range h.st.Pending(t.N) {
		if err := h.commitLocked(RecApprovalLost, t.N, approvalRef{ApprovalID: a.ID, Reason: "adapter lost while the approval was pending"}); err != nil {
			return err
		}
	}
	if err := h.loseQuestionsLocked(t.N, "adapter lost while the question was pending"); err != nil || terminated {
		return err
	}
	_ = h.flushActivityLocked()
	return h.commitLocked(RecRecovery, t.N, recoveryRecord{Verdict: PhaseUncertain, Reason: "adapter processes are still running or could not be verified", Activity: t.Activity})
}

func nonceLine(nonce string) string { return "Receipt nonce: " + nonce }

// loadReplay is a session/load replaying history through adapter p: its
// updates are history, never new activity, for every load. scan is set only
// for a turn's recovery, which searches the replayed user text for the prompt
// nonce; it does not decide what is replay.
type loadReplay struct {
	adapter *adapterProc
	scan    *nonceScan
}

// endReplay ends the replay of adapter p's load. The history belongs to p's
// reader, not to the wait for the answer: an answer comes after every frame
// of the load, so the replay ends with it; after an error or a timeout the
// reader may still hold frames of the load, so the replay ends only when p's
// reader has ended.
func (h *Host) endReplay(p *adapterProc, answered bool) {
	clear := func() {
		h.mu.Lock()
		if r := h.replay; r != nil && r.adapter == p {
			h.replay = nil
		}
		h.mu.Unlock()
	}
	if answered {
		clear()
		return
	}
	go func() {
		<-p.client.Done()
		clear()
	}()
}

// nonceScan searches the user text a recovery's session/load replays for the
// prompt nonce line, chunk by chunk, as a search of the whole text would.
// Between chunks it keeps only the last len(needle)-1 bytes, so a needle
// split across chunks is found and the replay's length does not grow it.
type nonceScan struct {
	needle string
	tail   string
	found  bool
}

// write searches the next chunk of replayed user text.
func (s *nonceScan) write(text string) {
	if s.found {
		return
	}
	keep := len(s.needle) - 1
	if strings.Contains(s.tail+text[:min(len(text), keep)], s.needle) || strings.Contains(text, s.needle) {
		s.found, s.tail = true, ""
		return
	}
	if len(text) >= keep {
		s.tail = text[len(text)-keep:]
	} else {
		t := s.tail + text
		s.tail = t[max(0, len(t)-keep):]
	}
	s.tail = strings.Clone(s.tail) // not the frame's memory
}

// reset starts the search again, for another load's replay.
func (s *nonceScan) reset() { s.tail, s.found = "", false }

// composePrompt states the attempt identity and embeds the receipt nonce.
// note, when set, is one line before the attempt (the leave-out line).
// handInTo, a swarm member's finalizer, replaces the report line with the
// way the member hands in (HandIn).
func composePrompt(attemptID, nonce, text, note, handInTo string) string {
	if note != "" {
		note += "\n"
	}
	out := text + "\n\n---\n" + note + "Cuejack attempt: " + attemptID + "\n" + nonceLine(nonce)
	if handInTo != "" {
		return out + "\n" + HandIn(handInTo) + "\n"
	}
	return out + "\nWhen the task is done, call the task_done tool of the " + harness.BridgeServer + " MCP server with attemptId \"" +
		attemptID + "\" and your structured report.\n"
}

// HandIn is how a swarm member that is not the finalizer hands in: its
// prompt's last line and the refusal of its task_done.
func HandIn(finalizer string) string {
	return "You are a member of a swarm, not its finalizer: Cuejack records no task_done from you. Send your results to the finalizer, " +
		finalizer + ", by name with the send tool of the " + harness.BridgeServer + " MCP server (put large output in files and send the path), " +
		"then end your turn. A message wakes you in this task."
}

// drain gives a cancelled turn's late report a bounded window, then stops the
// adapter group. A cancelled stop reason alone is not termination evidence:
// the Claude adapter can force it while work continues.
func (h *Host) drain(n int, p *adapterProc) {
	select {
	case <-time.After(h.millis(h.spec.DrainMillis, defaultDrainMillis)):
	case <-h.done:
		return
	}
	h.admit.Lock()
	defer h.admit.Unlock()
	gone := h.stopAdapter(p)
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.st.Turn(n); h.stopping || t == nil || t.Terminated || t.Verdict != "" {
		return
	}
	if gone {
		_ = h.commitLocked(RecStopEvidence, n, stopEvidence{Kind: "adapter-processes-exited"})
		return
	}
	_ = h.commitLocked(RecRecovery, n, recoveryRecord{Verdict: PhaseUncertain, Reason: "adapter processes did not all exit after cancel"})
}

// cancelWatchdog stops a turn that does not end after cancel and recovers it.
func (h *Host) cancelWatchdog(n int, p *adapterProc) {
	select {
	case <-time.After(h.millis(h.spec.CancelMillis, defaultCancelMillis)):
	case <-p.exited:
		return
	case <-h.done:
		return
	}
	h.mu.Lock()
	t := h.st.Turn(n)
	ended := t == nil || t.Ended
	h.mu.Unlock()
	if !ended {
		h.recoverTurn(n, p)
	}
}
