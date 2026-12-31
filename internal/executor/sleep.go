package executor

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// sleepTimeout bounds a sleep call: the host lists processes, waits for
// session/close and the adapter's exit, then stops what is left.
const sleepTimeout = 2 * time.Minute

// Sleepers is what the driver last saw of each context's adapter: whether
// the host put it to sleep, why an idle one past its window stays awake and
// its pre-wake counts. It is presentation only, kept in memory: a daemon
// restart forgets it until each session's first step. It also carries the
// pre-wakes asked for to the session's driver.
type Sleepers struct {
	mu     sync.Mutex
	asleep map[string]bool                         // by context id
	awake  map[string]host.AwakeReason             // why an idle adapter stays awake, by context id
	asked  map[string]string                       // the signal of a pre-wake asked for, by context id
	kicks  map[string]chan struct{}                // steps the context's session for a pre-wake
	counts map[string]map[string]host.PrewakeCount // by context id, then signal
}

func NewSleepers() *Sleepers {
	return &Sleepers{asleep: map[string]bool{}, awake: map[string]host.AwakeReason{}, asked: map[string]string{}, kicks: map[string]chan struct{}{},
		counts: map[string]map[string]host.PrewakeCount{}}
}

// Prewake asks the driver to start the adapter of the context's sleeping
// executor before work comes. The first signal asked stands until the
// driver takes it.
func (s *Sleepers) Prewake(contextID, signal string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.asleep[contextID] {
		return
	}
	if s.asked[contextID] == "" {
		s.asked[contextID] = signal
	}
	select {
	case s.kickLocked(contextID) <- struct{}{}:
	default:
	}
}

// Prewakes sums the pre-wake counts the hosts last reported, by signal.
func (s *Sleepers) Prewakes() map[string]host.PrewakeCount {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out map[string]host.PrewakeCount
	for _, m := range s.counts {
		for signal, c := range m {
			if out == nil {
				out = map[string]host.PrewakeCount{}
			}
			sum := out[signal]
			sum.Count += c.Count
			sum.Used += c.Used
			out[signal] = sum
		}
	}
	return out
}

// kick is the channel that steps the context's session for a pre-wake; nil
// without Sleepers.
func (s *Sleepers) kick(contextID string) <-chan struct{} {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kickLocked(contextID)
}

// unkick drops the context's channel when its session's loop ends.
func (s *Sleepers) unkick(contextID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.kicks, contextID)
	delete(s.awake, contextID)
}

func (s *Sleepers) kickLocked(contextID string) chan struct{} {
	ch := s.kicks[contextID]
	if ch == nil {
		ch = make(chan struct{}, 1)
		s.kicks[contextID] = ch
	}
	return ch
}

// take returns and clears the pre-wake asked for the context.
func (s *Sleepers) take(contextID string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	signal := s.asked[contextID]
	delete(s.asked, contextID)
	return signal
}

func (s *Sleepers) setCounts(contextID string, counts map[string]host.PrewakeCount) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(counts) == 0 {
		delete(s.counts, contextID)
	} else {
		s.counts[contextID] = counts
	}
}

// Asleep reports whether the context's adapter sleeps.
func (s *Sleepers) Asleep(contextID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asleep[contextID]
}

// Awake returns why the context's idle adapter stays awake past its
// window, or nil.
func (s *Sleepers) Awake(contextID string) *host.AwakeReason {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.awake[contextID]; ok {
		return &r
	}
	return nil
}

// setAwake records why the context's idle adapter stays awake; nil
// clears it.
func (s *Sleepers) setAwake(contextID string, r *host.AwakeReason) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r == nil {
		delete(s.awake, contextID)
	} else {
		s.awake[contextID] = *r
	}
}

// unobserved forgets what the driver last saw of the context's adapter, for
// a step that could not observe its host: not asleep, no awake reason.
func (s *Sleepers) unobserved(contextID string) {
	s.set(contextID, false)
	s.setAwake(contextID, nil)
}

func (s *Sleepers) set(contextID string, asleep bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if asleep {
		s.asleep[contextID] = true
		delete(s.awake, contextID)
	} else {
		delete(s.asleep, contextID)
		delete(s.asked, contextID) // an awake executor is not pre-woken
	}
}

// hibernate asks the host to stop the session's adapter when it is idle,
// nothing is owed and the journal was still for the owner's window. It
// returns when to check again; zero waits for a change, which steps the
// session anyway.
func (d *driver) hibernate(ctx context.Context, s task.Session, call caller, hello host.Hello) (time.Time, error) {
	sl := d.opt.Sleepers
	if hello.Adapter != host.AdapterRunning || hello.QuietSince.IsZero() || !turnSettled(hello) {
		sl.setAwake(s.ContextID, nil)
		return time.Time{}, nil
	}
	unit := d.opt.sleepUnit
	if unit == 0 {
		unit = time.Minute
	}
	next := time.Now().Add(unit)
	settings, err := d.store.Settings(ctx)
	if err != nil {
		return next, err
	}
	after := time.Duration(settings.SleepAfter()) * unit
	if after == 0 {
		sl.setAwake(s.ContextID, nil) // off is the owner's choice, no reason to show
		return next, nil              // the owner may turn it on
	}
	if !hello.PrewokeAt.IsZero() {
		after = min(after, time.Duration(host.PrewakeWindow/time.Minute)*unit)
	}
	held := heldBy(hello)
	if held == nil {
		owed, err := d.store.SessionOwed(ctx, s.ID)
		if err != nil {
			return time.Time{}, err
		}
		if owed {
			held = &host.AwakeReason{Kind: host.AwakeOwed}
		}
	}
	if due := hello.QuietSince.Add(after); time.Now().Before(due) {
		// Inside the window an adapter is awake as a rule: no reason.
		sl.setAwake(s.ContextID, nil)
		if held != nil || due.Before(next) {
			return due, nil // a held one is checked once more, at the window's end
		}
		return next, nil
	}
	if held != nil {
		sl.setAwake(s.ContextID, held)
		return time.Time{}, nil // its end is a change, which steps the session
	}
	var r host.SleepResult
	err = call(sleepTimeout, host.MethodSleep, host.SleepParams{Incarnation: s.Incarnation, QuietMillis: after.Milliseconds()}, &r)
	switch {
	case err != nil:
		return next, fmt.Errorf("sleep: %w", err)
	case r.Asleep:
		sl.set(s.ContextID, true)
		return time.Time{}, nil
	}
	// Refused: the host saw what the hello did not; a passing state has
	// no reason.
	sl.setAwake(s.ContextID, r.Awake)
	return next, nil
}

// prewake starts the sleeping adapter of a session that no work waits on,
// with the signal that asked for it. A refusal (the adapter is no longer
// asleep) is no error; the next step reads the host's state again.
func (d *driver) prewake(s task.Session, call caller, signal string, leaveOut *harness.LeaveOut) error {
	d.opt.Sleepers.set(s.ContextID, false)
	var r host.WakeResult
	err := call(promptTimeout, host.MethodWake, host.WakeParams{Incarnation: s.Incarnation, Signal: signal, LeaveOut: leaveOut}, &r)
	if err != nil {
		return fmt.Errorf("pre-wake: %w", err)
	}
	return nil
}

// turnSettled reports whether hello's last turn settled: ended,
// cancelled, interrupted or resolved, or there is none.
func turnSettled(h host.Hello) bool {
	if t := h.Turn; t != nil {
		switch t.Phase {
		case host.PhaseEnded, host.PhaseCancelled, host.PhaseInterrupted, host.PhaseResolved:
		default:
			return false
		}
	}
	return true
}

// heldBy is what hello shows holding a settled session awake: an approval
// or question that waits, a wake its harness scheduled or a cycle it
// started; nil when nothing does.
func heldBy(h host.Hello) *host.AwakeReason {
	switch w := h.Wakes; {
	case len(h.Approvals) > 0 || h.ApprovalsOmitted > 0:
		return &host.AwakeReason{Kind: host.AwakeApproval, Count: len(h.Approvals) + h.ApprovalsOmitted}
	case len(h.Questions) > 0 || h.QuestionsOmitted > 0:
		return &host.AwakeReason{Kind: host.AwakeQuestion, Count: len(h.Questions) + h.QuestionsOmitted}
	case w != nil && (len(w.Wakes.Wakes) > 0 || w.Omitted > 0):
		return &host.AwakeReason{Kind: host.AwakeWake, Count: len(w.Wakes.Wakes) + w.Omitted}
	case w != nil && w.Cycle == harness.CycleRunning:
		return &host.AwakeReason{Kind: host.AwakeCycle}
	}
	return nil
}
