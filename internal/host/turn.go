package host

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/acp"
)

// One turn's send and wait: the prompt is written to the adapter
// (sendTurn), its answer awaited (waitTurn), and a message may be steered
// into it in between (steer). turnGate is the state that orders them.

// turnGate is the send and wait state of the turns, under Host.mu.
type turnGate struct {
	// written is the last turn whose prompt reached the adapter's pipe, and
	// answered the last turn whose prompt the adapter answered (before its
	// end is journaled): a steer goes only between the two.
	written, answered int
	// steering counts the steer requests the adapter has not answered;
	// while any is open no prompt is admitted.
	steering int
}

// writing reports that turn n's prompt is still being written: a steer
// must not reach the adapter before it.
func (g turnGate) writing(n int) bool { return g.written < n }

// steerOpen reports that a steer request is not answered yet.
func (g turnGate) steerOpen() bool { return g.steering > 0 }

// steerOverdue bounds how long a steer may stay open after its turn ended
// (Spec.SteerOverdueMillis). Past it the host stops its own adapter, whose
// answer can no longer come, so new turns are admitted again.
// While the turn runs, its own cancel and watchdog apply instead.
func (h *Host) steerOverdue() time.Duration {
	return h.millis(h.spec.SteerOverdueMillis, defaultSteerOverdueMillis)
}

// sendTurn writes the prompt and follows the turn. The write may block on a
// stuck adapter; cancel and recovery stop the adapter, which breaks the pipe.
// before are the background processes that ran before the turn's intent.
func (h *Host) sendTurn(ad *adapterProc, n int, sessionID string, prompt []acp.ContentBlock, before []Proc, beforeErr error) {
	// The response takes the background items in the reader's order: frames
	// before it are in, none after it.
	at := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		_ = h.turnWakesLocked(ad, n)
	}
	call, err := ad.client.StartPrompt(acp.PromptRequest{SessionID: sessionID, Prompt: prompt}, at)
	if err != nil {
		// Some bytes may have been written; recover without resending.
		h.recoverTurn(n, ad)
		return
	}
	h.mu.Lock()
	h.gate.written = n // a steer may follow the prompt now, never precede it
	raced := h.st.Turn(n).CancelRequested && !h.stopping
	h.mu.Unlock()
	if raced {
		_ = ad.client.Cancel(sessionID) // a cancel that arrived during the write
	}
	h.waitTurn(ad, n, call, before, beforeErr)
}

// waitTurn records the end of a turn in wire order after its updates.
// before are the background processes that ran when the turn started.
func (h *Host) waitTurn(p *adapterProc, n int, call acp.PromptCall, before []Proc, beforeErr error) {
	resp, err := call.Wait(context.Background())
	answered := time.Now() // a limit's observation time, before the process listing
	h.mu.Lock()
	h.gate.answered = n // no steer from now on: the turn is ending
	// Only idle lists the background processes. A cancelled turn or one
	// already reported records none, so its end is journaled at once and a
	// report that comes after the answer is late.
	t := h.st.Turn(n)
	idleWanted := t != nil && !t.CancelRequested && t.ReportSeq == 0
	h.mu.Unlock()
	var rpcErr *acp.RPCError
	if err != nil && !errors.As(err, &rpcErr) {
		// The adapter connection ended: recover the turn.
		h.recoverTurn(n, p)
		return
	}
	lost := ""
	if rpcErr != nil {
		h.mu.Lock()
		// The drain of a cancelled turn stops its adapter itself.
		gone := !t.CancelRequested && h.agentLostLocked(rpcErr)
		h.mu.Unlock()
		if gone {
			// Before the end is recorded, so no prompt is admitted meanwhile.
			if lost = h.stopLost(p, n); lost == "" {
				return
			}
		}
	}
	end := turnEnd{StopReason: resp.StopReason}
	if rpcErr != nil {
		end.Error = turnErrorText(rpcErr)
	}
	// rpcErr is still typed here: its data carries the limit's kind and
	// the full message, which the one-line harness error may clip.
	h.mu.Lock()
	diag := h.comp.diagnostic(n)
	streamers := errorStreamers(h.plugins, h.prof.Provider, h.st.AgentInfo)
	harnessErr, refused := turnOutcome(resp.StopReason, rpcErr, end.Error, streamers, diag)
	if lost != "" {
		harnessErr = lost
	}
	end.Refused = refused
	end.HarnessError, end.Classified = harnessErr, true
	end.ToolsFailed = h.comp.toolFailure(n)
	end.Limit = h.comp.limitOf(n, rpcErr, answered, p.zone)
	if end.Limit != nil {
		end.Limit.Detail = harnessErr
		end.Limit.ObservedAt = answered.UTC().Format(time.RFC3339Nano)
	} else if at := h.comp.respondedAt(n, streamers, harnessErr); !at.IsZero() {
		end.RespondedAt = at.UTC().Format(time.RFC3339Nano)
	}
	if limits, at := h.comp.rateLimitsOf(n); limits != nil {
		end.RateLimits, end.RateLimitsAt = limits, at.UTC().Format(time.RFC3339Nano)
	}
	if (end.Limit != nil || end.RespondedAt != "" || end.RateLimits != nil) && h.prof.Provider != "" {
		end.Provider, end.Account, end.Model = h.prof.Provider, h.prof.Account(h.plugins), current(h.st.ConfigOptions, h.st.Modes, nil)["model"]
		end.Home = p.home
	} else {
		end.Limit, end.RespondedAt, end.RateLimits, end.RateLimitsAt = nil, "", nil, ""
	}
	end.Usage = h.usageOfLocked(resp)
	h.mu.Unlock()
	var bg []Proc
	var bgErr error
	if idleWanted && lost == "" {
		// Looked at before the lock: ps may take seconds.
		bg, bgErr = h.background(p)
		if bgErr == nil && beforeErr != nil {
			bg, bgErr = nil, fmt.Errorf("the processes at the turn start: %w", beforeErr)
		}
		bg = startedSince(bg, before)
	}
	h.mu.Lock()
	t = h.st.Turn(n)
	if t.Verdict != "" || t.Ended {
		h.mu.Unlock()
		return
	}
	if h.flushActivityLocked() != nil || h.commitLocked(RecTurnEnd, n, end) != nil {
		h.mu.Unlock()
		return
	}
	cancelled := t.CancelRequested
	if !cancelled && t.ReportSeq == 0 {
		// The trusted idle observation: the turn ended without a report.
		_ = h.commitLocked(RecIdle, n, idleOf(t, bg, errText(bgErr)))
	}
	h.mu.Unlock()
	if cancelled {
		h.drain(n, p)
	}
}

// harnessUnknown is an idle's harness error when its turn_end has no
// classification (an older host): unknown is not clean.
const harnessUnknown = "Unknown. The host restarted before it recorded the turn's harness error"

// idleOf is the idle record of the ended turn t, as the host records it at
// the turn end and as it records a missed one after a restart: its harness
// error comes from the durable turn_end alone. bgUnknown says why background
// could not be listed.
func idleOf(t *Turn, bg []Proc, bgUnknown string) idleRecord {
	harnessErr := t.HarnessError
	if !t.Classified {
		harnessErr = harnessUnknown
	}
	return idleRecord{TaskID: t.TaskID, AttemptID: t.AttemptID, StopReason: t.StopReason, Error: t.Error,
		Background: bg, BackgroundUnknown: bgUnknown, HarnessError: harnessErr, Refused: t.Refused, ToolsFailed: t.ToolsFailed}
}

// steer puts a message into the running turn of the attempt it names, once
// per message id. Whether the turn still runs is decided under h.mu, from
// the state turn end writes: the turn's prompt is written, its answer has
// not arrived, and its adapter is the one that runs it. Otherwise the steer
// is journaled as queued, with the reason, and nothing reaches the adapter.
// The intent is durable before the request is written; the adapter's
// answer, or the fact that it is unknown, is journaled after (awaitSteer).
// The call answers pending after Spec.SteerReceiptMillis; the request stays open and
// no prompt is admitted until it is answered. A repeat returns the
// recorded state.
func (h *Host) steer(p SteerParams) (any, *acp.RPCError) {
	if !identPattern.MatchString(p.TaskID) || !identPattern.MatchString(p.AttemptID) || !identPattern.MatchString(p.MessageID) ||
		strings.TrimSpace(p.Text) == "" {
		return nil, rpcErr(acp.CodeInvalidParams, "steer needs taskId, attemptId, messageId and text")
	}
	h.mu.Lock()
	if p.Incarnation != h.spec.Incarnation {
		h.mu.Unlock()
		return nil, rpcErr(CodeStale, "stale incarnation %q", p.Incarnation)
	}
	if r := h.st.Steers[p.MessageID]; r != nil {
		defer h.mu.Unlock()
		if r.TaskID != p.TaskID || r.AttemptID != p.AttemptID {
			return nil, rpcErr(CodeConflict, "message %s was steered to another attempt", p.MessageID)
		}
		return steerView(r), nil
	}
	t := h.st.ByAttempt(p.AttemptID)
	if t != nil && t == h.st.Last() && t.Phase() == PhaseRunning && h.running != nil && h.gate.writing(t.N) {
		// The prompt is still being written: a steer must not reach the
		// adapter before it. Nothing is journaled; the caller asks again.
		h.mu.Unlock()
		return nil, rpcErr(CodeBusy, "turn %d is starting; steer again", t.N)
	}
	why := ""
	switch {
	case h.st.Closed || h.stopping:
		why = "the session is closed"
	case !acp.SteeringSupported(h.st.Capabilities):
		why = "the executor's adapter does not support steering"
	case t == nil || t.TaskID != p.TaskID:
		why = "the attempt did not run in this session"
	case t == h.st.Last() && t.Phase() == PhaseCancelling:
		why = "the turn is being stopped"
	case t != h.st.Last() || t.Phase() != PhaseRunning || h.gate.answered == t.N:
		why = "the turn ended first"
	case h.running == nil || h.running != h.ad || h.running.dead():
		why = "the turn's adapter is gone"
	}
	turn := 0
	if t != nil {
		turn = t.N
	}
	if why != "" {
		r := steerResult{TaskID: p.TaskID, AttemptID: p.AttemptID, MessageID: p.MessageID, Outcome: SteerQueued, Reason: why}
		err := h.commitLocked(RecSteerResult, turn, r)
		h.mu.Unlock()
		if err != nil {
			return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
		}
		return steerView(&r), nil
	}
	if err := h.flushActivityLocked(); err != nil {
		h.mu.Unlock()
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	if err := h.commitLocked(RecSteerIntent, turn, steerIntent{TaskID: p.TaskID, AttemptID: p.AttemptID, MessageID: p.MessageID, Text: p.Text}); err != nil {
		h.mu.Unlock()
		return nil, rpcErr(acp.CodeInternalError, "journal: %v", err)
	}
	ad, sessionID := h.running, h.st.ACPSessionID
	// Until the adapter answers, no prompt is admitted (admissibleLocked):
	// the request names only the session, so a late answer must not find a
	// later attempt's turn running.
	h.gate.steering++
	h.mu.Unlock()
	done := make(chan SteerView, 1)
	go func() { done <- h.awaitSteer(ad, sessionID, turn, p) }()
	select {
	case v := <-done:
		return v, nil
	case <-time.After(h.millis(h.spec.SteerReceiptMillis, defaultSteerReceiptMillis)):
		// Only the receipt is bounded: the request stays open, and its
		// answer is journaled when it comes.
		return SteerView{MessageID: p.MessageID, AttemptID: p.AttemptID, Outcome: SteerPending,
			Reason: "the adapter has not answered the steer yet"}, nil
	}
}

// steerCheck is how often an open steer looks at its turn.
const steerCheck = 200 * time.Millisecond

// waitSteer waits for the request to be written (written) and then for the
// adapter's answer; the deadline covers both. Once the steer's turn has ended
// it journals that new turns wait (steer_overdue, waiting); when
// Spec.SteerOverdueMillis has passed since, it journals the stop (stopping),
// stops the adapter it sent the steer to (its own process group) and returns
// stopped once that adapter has exited, never before: an adapter still alive
// could still answer.
func (h *Host) waitSteer(ad *adapterProc, written <-chan steerStart, turn int, p SteerParams) (_ acp.SteerResponse, _ error, stopped bool) {
	var endedAt time.Time
	var call *acp.SteerCall
	for {
		var resp acp.SteerResponse
		err := context.DeadlineExceeded
		if call == nil {
			// Still writing the request.
			select {
			case w := <-written:
				if w.err != nil {
					return resp, w.err, stopped && ad.dead()
				}
				call = &w.call
				continue
			case <-time.After(steerCheck):
			}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), steerCheck)
			resp, err = call.Wait(ctx)
			cancel()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return resp, err, stopped && ad.dead()
		}
		if stopped && ad.dead() {
			return acp.SteerResponse{}, errors.New("the adapter was stopped"), true
		}
		h.mu.Lock()
		t := h.st.Turn(turn)
		ended := t == nil || t.Ended || t.Verdict != ""
		h.mu.Unlock()
		switch {
		case !ended || h.isStopping():
			continue
		case endedAt.IsZero():
			endedAt = time.Now()
			h.mu.Lock()
			_ = h.commitLocked(RecSteerOverdue, turn, steerOverdueRecord{TaskID: p.TaskID, AttemptID: p.AttemptID, MessageID: p.MessageID,
				Stage: "waiting", Deadline: endedAt.Add(h.steerOverdue()).UTC().Format(time.RFC3339)})
			h.mu.Unlock()
		case !stopped && time.Since(endedAt) >= h.steerOverdue():
			stopped = true
			h.mu.Lock()
			_ = h.commitLocked(RecSteerOverdue, turn, steerOverdueRecord{TaskID: p.TaskID, AttemptID: p.AttemptID, MessageID: p.MessageID,
				Stage: "stopping"})
			h.mu.Unlock()
			h.admit.Lock()
			h.stopAdapter(ad)
			h.admit.Unlock()
			if !ad.dead() {
				// Not proven gone: keep the barrier and try again later.
				stopped, endedAt = false, time.Now()
			}
		}
	}
}

// steerStart is the outcome of writing a steer request.
type steerStart struct {
	call acp.SteerCall
	err  error
}

func (h *Host) isStopping() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopping
}

// awaitSteer writes the steer and waits for the adapter's answer, or for its
// connection to end, however long that takes; it journals the outcome and
// then admits prompts again. The write happens outside h.mu: an adapter
// that stops reading must not hold the journal. The turn may end before
// the adapter reads it; the answer says what happened.
func (h *Host) awaitSteer(ad *adapterProc, sessionID string, turn int, p SteerParams) SteerView {
	overdue := false
	// The write can block on an adapter that stops reading, so it runs
	// apart and the watch below covers it as well as the answer: past the
	// deadline, stopping the adapter closes its stdin and ends the write.
	written := make(chan steerStart, 1)
	go func() {
		call, err := ad.client.StartSteer(sessionID, p.Text)
		written <- steerStart{call, err}
	}()
	resp, err, overdue := h.waitSteer(ad, written, turn, p)
	r := steerResult{TaskID: p.TaskID, AttemptID: p.AttemptID, MessageID: p.MessageID}
	var refused *acp.RPCError
	switch {
	case overdue:
		r.Outcome, r.Reason = SteerUnknown, fmt.Sprintf("the adapter did not answer the steer within %s after its turn ended; "+
			"Cuejack stopped the adapter, and the next turn starts a new one", h.steerOverdue())
	case errors.As(err, &refused):
		r.Outcome, r.Reason = SteerQueued, "the adapter refused the steer: "+OneLine(refused.Message, 400)
	case err != nil:
		// The adapter's connection ended with the request open: nothing can
		// answer it later, and a new turn needs a new adapter.
		r.Outcome, r.Reason = SteerUnknown, "the adapter ended before it answered the steer: "+OneLine(err.Error(), 400)
	case resp.Outcome == acp.SteerInjected:
		r.Outcome = SteerSteered
	case resp.Outcome == acp.SteerPromptRequired:
		r.Outcome, r.Reason = SteerQueued, "the turn ended first"
	case resp.Outcome == acp.SteerFailed:
		r.Outcome, r.Reason = SteerQueued, "the adapter could not deliver the steer"
	case resp.Outcome == acp.SteerStartedNewTurn:
		r.Outcome, r.Reason = SteerNewTurn, "the turn ended before the steer landed; the adapter started a new turn that no prompt owns"
	default:
		r.Outcome, r.Reason = SteerUnknown, "the adapter answered the steer with "+OneLine(resp.Outcome, 64)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gate.steering--
	if cur := h.st.Steers[p.MessageID]; cur != nil && cur.Outcome != SteerPending {
		return steerView(cur) // recovery settled it meanwhile
	}
	if h.flushActivityLocked() != nil || h.commitLocked(RecSteerResult, turn, r) != nil {
		// The journal failed: the host stops, and the next host records
		// the steer unknown.
		return SteerView{MessageID: p.MessageID, AttemptID: p.AttemptID, Outcome: SteerPending, Reason: "the journal failed"}
	}
	return steerView(&r)
}

// turnErrorText is a failed turn's answer as the agent's harness error reads
// it: the code, the message and the data, where an adapter puts the harness's
// own message (codex-acp: data.message). The turn's end is the one reader of
// an adapter's error data; no log or other status gets it.
func turnErrorText(e *acp.RPCError) string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("rpc error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return e.Error()
}
