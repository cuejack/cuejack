package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

// The outbox of sends and messages to another machine
// (federation-outbox.md): the call commits the forward queued and makes
// one try; a drain per pairing sends the pairing's line in order when
// the machine is back. The states and their transitions are the table
// of federation-outbox.md.

// heldShown is the hold after which the recipient sees the message's age.
const heldShown = time.Minute

// sweepEvery is how often the hold's end is checked.
const sweepEvery = time.Minute

// outbox runs one drain per pairing while RunOutbox runs. A wake during
// a pass makes one more pass. calls holds the forwards whose call makes
// its one try now: the drain leaves such a head to its call, which wakes
// it when done, so the call answers its own try.
type outbox struct {
	mu    sync.Mutex
	ctx   context.Context
	wg    sync.WaitGroup
	busy  map[string]bool
	again map[string]bool
	calls map[string]bool
}

// callTry is the one try of a call: the drain leaves forward f to it; then the
// drain of its pairing wakes for what waits.
func (s *Service) callTry(ctx context.Context, f task.Forward) (task.Forward, *federation.StatusError, error) {
	o := &s.outbox
	o.mu.Lock()
	if o.calls == nil {
		o.calls = map[string]bool{}
	}
	o.calls[f.ID] = true
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		delete(o.calls, f.ID)
		o.mu.Unlock()
		s.wakeOutbox(f.PairingID)
	}()
	return s.push(ctx, f, false)
}

// called says whether a call makes its try of forward id now.
func (s *Service) called(id string) bool {
	o := &s.outbox
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.calls[id]
}

// RunOutbox runs the drains until ctx ends: at once for every pairing whose
// line is not empty, then on each wake; and refuses each forward whose hold
// ended, every minute.
func (s *Service) RunOutbox(ctx context.Context, logf func(error)) {
	o := &s.outbox
	o.mu.Lock()
	o.ctx, o.busy, o.again = ctx, map[string]bool{}, map[string]bool{}
	o.mu.Unlock()
	// Stopped under the mutex before the wait: a later wake starts
	// nothing, so every wg.Add happened before the Wait.
	defer func() {
		o.mu.Lock()
		o.ctx = nil
		o.mu.Unlock()
		o.wg.Wait()
	}()
	sweep := func() {
		if _, err := s.store.ExpireForwards(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logf(err)
		}
	}
	sweep()
	pairings, err := s.store.LinePairings(ctx)
	if err != nil && ctx.Err() == nil {
		logf(err)
	}
	for _, p := range pairings {
		s.wakeOutbox(p)
	}
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

// wakeOutbox starts the drain of the pairing, or makes the running one
// pass once more. Without RunOutbox nothing drains; its start wakes
// every line.
func (s *Service) wakeOutbox(pairingID string) {
	o := &s.outbox
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ctx == nil || o.ctx.Err() != nil {
		return
	}
	if o.busy[pairingID] {
		o.again[pairingID] = true
		return
	}
	o.busy[pairingID] = true
	o.wg.Add(1)
	go s.drain(o.ctx, pairingID)
}

func (s *Service) drain(ctx context.Context, pairingID string) {
	o := &s.outbox
	defer o.wg.Done()
	for {
		s.drainPass(ctx, pairingID)
		o.mu.Lock()
		if !o.again[pairingID] || ctx.Err() != nil {
			delete(o.busy, pairingID)
			delete(o.again, pairingID)
			o.mu.Unlock()
			return
		}
		o.again[pairingID] = false
		o.mu.Unlock()
	}
}

// drainPass sends the pairing's line, oldest first, until it is empty or
// blocked.
func (s *Service) drainPass(ctx context.Context, pairingID string) {
	for ctx.Err() == nil {
		f, err := s.store.NextInLine(ctx, pairingID)
		if err != nil || s.called(f.ID) {
			return
		}
		if at, err := time.Parse(time.RFC3339Nano, f.CreatedAt); f.State == task.ForwardQueued && err == nil && time.Since(at) > task.Hold {
			// The hold ended before the sweep saw it.
			if n, err := s.store.ExpireForwards(ctx, time.Now()); err != nil || n == 0 {
				return
			}
			continue
		}
		switch f.State {
		case task.ForwardUnknown:
			f = s.settle(ctx, f)
		case task.ForwardQueued:
			if f, _, err = s.push(ctx, f, true); err != nil {
				return
			}
		}
		if f.State != task.ForwardCommitted && f.State != task.ForwardRefused {
			return
		}
	}
}

// push makes one try of a queued forward: a health read, the claim, the send.
// tell is set when the drain sends it: a refusal is then told to the sender,
// since no call answers it. refusal is a 4xx the send got. The forward is
// returned as the ledger has it after.
func (s *Service) push(ctx context.Context, f task.Forward, tell bool) (_ task.Forward, refusal *federation.StatusError, _ error) {
	m, err := s.store.MachineByRef(ctx, f.PairingID)
	if err != nil {
		return f, nil, translate(err, machineMessages)
	}
	if m.State != "active" {
		return f, nil, nil
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait)
	defer cancel()
	client, h, err := s.link(ctx, m)
	if err != nil || h.Restored || h.Epoch != f.Epoch {
		return f, nil, nil
	}
	// The scope of the call that submitted it, as it is when it goes: a
	// revoked grant's chain takes no new turns, and one without Use all
	// my Macs reaches no other machine. Read here so no file goes for a
	// sender that may not send, and again in the claim, after the
	// transfer, whose level the request carries.
	_, why, err := s.store.SenderNow(ctx, f.Scope)
	if err != nil {
		return f, nil, translate(err, messages{})
	}
	if why != "" {
		f, err = s.store.RefuseQueued(ctx, f.ID, why)
		return f, nil, translate(err, messages{})
	}
	// Its files go before the claim (federation-files.md): the request goes
	// only once that machine holds them all. A cut keeps what arrived there;
	// the forward stays queued and the next try goes on from there.
	refs, err := s.forwardFiles(ctx, f)
	if err != nil {
		return f, nil, translate(err, messages{})
	}
	if len(refs) > 0 {
		fctx, fcancel := withinReserve(ctx)
		if tell {
			// Nobody waits for the drain: its own bound, then the request's.
			fctx, fcancel = context.WithTimeout(parent, drainFilesWait)
		}
		err := s.pushFiles(fctx, client, h.RuntimeID, f.Epoch, refs)
		fcancel()
		switch {
		case errors.Is(err, errFileLostHere):
			f, err = s.store.RefuseQueued(ctx, f.ID, "A file of it is no longer on this machine. Nothing was sent.")
			return f, nil, translate(err, messages{})
		case errors.Is(err, errFileChangedHere):
			f, err = s.store.RefuseQueued(ctx, f.ID, "A file of it was changed after Cuejack stored it. Give the file again. Nothing was sent.")
			return f, nil, translate(err, messages{})
		case err != nil:
			s.logf("federation: forward %s to machine %s: files not sent yet: %v", f.ID, m.Name, err)
			return f, nil, nil
		}
		if tell {
			cancel()
			ctx, cancel = context.WithTimeout(parent, s.remoteWait)
			defer cancel()
		}
	}
	f, o, ok, err := s.store.ClaimForward(ctx, f.ID)
	if err != nil || !ok {
		return f, nil, translate(err, messages{})
	}
	var rc federation.Receipt
	switch f.Kind {
	case task.ReceiptSend:
		var req federation.Send
		if req, err = s.queuedSend(ctx, f); err == nil {
			rc, err = client.Send(ctx, h.RuntimeID, f.Epoch, req)
		}
	default:
		var req federation.Control
		if err = json.Unmarshal([]byte(f.Request), &req); err == nil {
			if req.Origin != nil && o.Risky != "" {
				// The scope now: that machine applies it.
				req.Origin = &federation.Origin{Risky: o.Risky, AllMacs: o.AllMacs, Revision: o.Revision}
			}
			req.Key = f.ID
			req.AttemptID, req.Generation = s.fence(ctx, f)
			rc, err = client.Control(ctx, h.RuntimeID, f.Epoch, req)
		}
	}
	// The outcome is recorded whatever ended the send.
	ctx, done := outcomeContext(ctx)
	defer done()
	// Only a dial refused before any byte proves that nothing was written. Once
	// a request was written, any answer of another version, a 426 too, is an
	// unknown outcome (recordOutcome). A refusal files_missing wrote nothing
	// either: that machine no longer held a file, so the files go again.
	if notWritten(err) || filesMissing(err) {
		f, err = s.store.Requeue(ctx, f.ID)
		return f, nil, translate(err, messages{})
	}
	refusal, err = s.recordOutcome(ctx, m, f, rc, err, tell)
	if err != nil {
		return f, refusal, err
	}
	g, err := s.store.ForwardByID(ctx, f.ID)
	if err != nil {
		return f, refusal, translate(err, messages{})
	}
	return g, refusal, nil
}

// notWritten says whether err is the relay's refusal of the dial because
// the machine's host is away (federation.HostAway with an HTTP status):
// no channel was open, so nothing of the request was written. A channel
// closed with that reason may have carried it.
func notWritten(err error) bool {
	var re *connector.RoomError
	return federation.HostAway(err) && errors.As(err, &re) && re.Status != 0
}

// queuedSend is the request of a send forward, from its copy: the recipient's
// handle there, the text, the mode asked and the sender; with queuedAt when the
// hold is over heldShown.
func (s *Service) queuedSend(ctx context.Context, f task.Forward) (federation.Send, error) {
	msg, err := s.store.PeerMessageByID(ctx, f.MessageID)
	if err != nil {
		return federation.Send{}, err
	}
	uses, err := s.store.Uses(ctx, task.OwnerPeer, msg.ID)
	if err != nil {
		return federation.Send{}, err
	}
	req := federation.Send{Key: f.ID, MessageID: msg.ID, Thread: msg.Thread, To: strings.TrimSuffix(msg.To, "@"+msg.Machine), ReplyTo: msg.ReplyTo,
		Text: msg.Body, Delivery: msg.Delivery, From: msg.From, FromName: clipBytes(msg.FromName.Name, 512), Files: useRefs(uses[msg.ID])}
	if at, err := time.Parse(time.RFC3339Nano, f.CreatedAt); err == nil && time.Since(at) > heldShown {
		req.QueuedAt = f.CreatedAt
	}
	return req, nil
}

// fence is the attempt and generation of a message forward's reference
// now: what this machine last confirmed when the message goes.
func (s *Service) fence(ctx context.Context, f task.Forward) (string, int64) {
	refs, err := s.store.RemoteTasks(ctx, f.Originator, f.TaskID)
	if err != nil {
		return "", 0
	}
	for _, r := range refs {
		if r.MachineID == f.MachineID {
			var d TaskDetail
			_ = json.Unmarshal(r.Detail, &d)
			return d.AttemptID, d.Generation
		}
	}
	return "", 0
}

// heldNote and sendingNote are what the caller of a held send or message is
// told.
func heldNote(machine string, f task.Forward) string {
	until := f.CreatedAt
	if at, err := time.Parse(time.RFC3339Nano, f.CreatedAt); err == nil {
		until = at.Add(task.Hold).UTC().Format("2006-01-02T15:04Z")
	}
	return fmt.Sprintf("Machine %s is away. Cuejack sends it when %s is back, until %s. Do not send it again.", machine, machine, until)
}

// filesNote is what the caller of a held send or message with files is told:
// machine b may be away, or its files on their way.
func filesNote(machine string, f task.Forward) string {
	until := f.CreatedAt
	if at, err := time.Parse(time.RFC3339Nano, f.CreatedAt); err == nil {
		until = at.Add(task.Hold).UTC().Format("2006-01-02T15:04Z")
	}
	return fmt.Sprintf("Cuejack sends its files, then it, to machine %s, until %s. Do not send it again.", machine, until)
}

func sendingNote(machine string) string {
	return "Cuejack confirms it with machine " + machine + ". Do not send it again."
}

// outboxKind says whether forwards of kind are the outbox's.
func outboxKind(kind string) bool { return kind == task.ReceiptSend || kind == task.ReceiptMessage }

// forwardFiles is what a queued forward carries of its files: a send's,
// its copy's uses; a message's, its request's.
func (s *Service) forwardFiles(ctx context.Context, f task.Forward) ([]federation.FileRef, error) {
	switch f.Kind {
	case task.ReceiptSend:
		uses, err := s.store.Uses(ctx, task.OwnerPeer, f.MessageID)
		return useRefs(uses[f.MessageID]), err
	case task.ReceiptMessage:
		if f.Request == "" {
			return nil, nil
		}
		var req federation.Control
		err := json.Unmarshal([]byte(f.Request), &req)
		return req.Files, err
	}
	return nil, nil
}

// useRefs is what a request carries of the files of uses.
func useRefs(uses []task.FileUse) []federation.FileRef {
	if len(uses) == 0 {
		return nil
	}
	out := make([]federation.FileRef, len(uses))
	for i, u := range uses {
		out[i] = federation.FileRef{Name: u.Name, SHA256: u.SHA256, Size: u.Size}
	}
	return out
}
