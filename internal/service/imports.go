package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The delegating machine's import of each paired machine's notice stream
// (A).

// importScan is the least time between two looks of eachPairing for
// pairings that start.
const importScan = 500 * time.Millisecond

// Import backoff after a failed pull, an unreachable machine or a gap.
const (
	importBackoff    = 250 * time.Millisecond
	importBackoffMax = 8 * time.Second
)

// errPairingEnded ends a pairing's import worker.
var errPairingEnded = errors.New("the pairing is not active")

// RunImports imports every active pairing's notice stream until ctx
// ends, one worker per pairing; a worker ends when its pairing is no
// longer active. logf receives each worker's failures, once per change.
func (s *Service) RunImports(ctx context.Context, logf func(pairingID string, err error)) {
	s.eachPairing(ctx, logf, func(ctx context.Context, m task.Machine, logf func(string, error)) {
		s.importWorker(ctx, m.PairingID, logf)
	})
}

// eachPairing runs worker for every active pairing until ctx ends, one
// at a time per pairing; a worker returns when its pairing is no longer
// active, and a later scan starts a new one if it is active again.
func (s *Service) eachPairing(ctx context.Context, logf func(string, error), worker func(context.Context, task.Machine, func(string, error))) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	running := map[string]bool{}
	defer wg.Wait()
	_, _ = task.Await(ctx, s.store, task.Wait{Key: task.WakeCommit, Gap: importScan}, func(l *task.Look) (_ struct{}, done bool, _ error) {
		machines, err := s.store.Machines(ctx)
		if err != nil && ctx.Err() == nil {
			logf("", err)
			l.Again = time.Now().Add(importScan)
		}
		for _, m := range machines {
			mu.Lock()
			start := m.State == "active" && !running[m.PairingID]
			if start {
				running[m.PairingID] = true
			}
			mu.Unlock()
			if !start {
				continue
			}
			wg.Add(1)
			go func(m task.Machine) {
				defer wg.Done()
				worker(ctx, m, logf)
				mu.Lock()
				delete(running, m.PairingID)
				mu.Unlock()
				// The pairing may be active again since the worker read it.
				s.store.Signal(task.WakeCommit)
			}(m)
		}
		return
	})
}

func (s *Service) importWorker(ctx context.Context, pairingID string, logf func(string, error)) {
	retry, failures := linkRetry{base: importBackoff, max: importBackoffMax}, failureLog{}
	// A wait for room is the active pairing's: it ends with its worker.
	defer s.waits.set(pairingID, nil)
	// The first pull, and the first after a failure, waits for nothing:
	// its answer shows at once whether the other machine recorded the
	// last ack, so a prefix committed before a stop or a lost ack is
	// acknowledged without waiting for a new notice.
	wait := 0
	for ctx.Err() == nil {
		wake := s.wakeC()
		err := s.ImportOnce(ctx, pairingID, wait)
		switch {
		case errors.Is(err, errPairingEnded):
			return
		case err == nil:
			retry.ok()
			failures.ok()
			wait = federation.MaxPullWait
			continue
		case ctx.Err() != nil:
			return
		}
		wait = 0
		if failures.changed(err) {
			logf(pairingID, err)
		}
		pause(ctx, retry.failed(err, time.Now()), wake)
	}
}

// ImportOnce pulls one page of the pairing's stream from its stored
// cursor (waiting on the other machine up to wait seconds),
// imports the contiguous notices, and acknowledges the cursor when the
// other machine has not recorded it yet. A page whose first notice does
// not continue the cursor imports nothing and is an error.
func (s *Service) ImportOnce(ctx context.Context, pairingID string, wait int) error {
	m, err := s.store.MachineByRef(ctx, pairingID)
	if err != nil || m.State != "active" {
		return errPairingEnded
	}
	if id, err := s.store.Identity(ctx); err != nil || id.Restored() {
		if err == nil {
			err = errors.New("this machine's ledger was restored: it imports nothing until the owner releases it; give your user this command: cuejack machine release")
		}
		return err
	}
	outer := ctx
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait+federation.MaxPullWait*time.Second)
	defer cancel()
	client, h, err := s.link(ctx, m)
	if err != nil {
		return err
	}
	if h.Restored {
		return fmt.Errorf("machine %s's ledger was restored; it takes no pull until its owner releases it", m.Name)
	}
	cursor, err := s.store.ImportCursor(ctx, m.PairingID, h.Epoch)
	if err != nil {
		return err
	}
	page, err := client.Notices(ctx, h.RuntimeID, h.Epoch, cursor, min(max(wait, 0), federation.MaxPullWait))
	if err != nil {
		return err
	}
	if page.Epoch != h.Epoch {
		return fmt.Errorf("machine %s answered a page of another history", m.Name)
	}
	items, err := imported(page)
	if err != nil {
		return fmt.Errorf("machine %s: %w", m.Name, err)
	}
	// The report files this machine lacks come first, each held until the
	// import ends (federation-files.md); a cut keeps what arrived, and the
	// import waits for the next pass.
	pulled, err := s.pullFiles(outer, client, h.RuntimeID, m.Name, m.MachineID, cursor, items, page)
	if err != nil {
		return fmt.Errorf("machine %s: %w", m.Name, err)
	}
	defer pulled.release()
	// A notice whose files have no room here waits, with the cursor before
	// it; the notices before it go in now.
	items = items[:pulled.ready]
	s.waits.set(m.PairingID, pulled.wait)
	if pulled.any {
		// The pulls had their own bound: the import and its ack get theirs.
		ctx, cancel = context.WithTimeout(outer, s.remoteWait)
		defer cancel()
	}
	got, err := s.store.ImportNotices(ctx, m.PairingID, m.MachineID, h.Epoch, items)
	if err != nil {
		return fmt.Errorf("import from machine %s: %w", m.Name, err)
	}
	if got > page.Acked {
		if _, err := client.Ack(ctx, h.RuntimeID, h.Epoch, got); err != nil {
			return fmt.Errorf("ack to machine %s: %w", m.Name, err)
		}
	}
	if pulled.wait != nil {
		return pulled.wait
	}
	if len(page.Notices) > 0 && got == cursor && page.Notices[len(page.Notices)-1].Sequence > cursor {
		return fmt.Errorf("machine %s's notices after %d have a gap; pulling again from %d", m.Name, cursor, cursor)
	}
	return nil
}

// imported is a page as the ledger imports it: each notice with its task.
func imported(page federation.NoticePage) ([]task.Imported, error) {
	tasks := map[string]federation.Task{}
	for _, t := range page.Tasks {
		tasks[t.TaskID] = t
	}
	out := make([]task.Imported, 0, len(page.Notices))
	for _, n := range page.Notices {
		if n.MessageID != "" {
			// A message's state change carries no task.
			out = append(out, task.Imported{Sequence: n.Sequence, NoticeID: n.ID, Kind: n.Kind, TaskID: n.TaskID, MessageID: n.MessageID,
				Detail: n.Detail, CreatedAt: n.CreatedAt, Key: n.Key, Report: n.Report})
			continue
		}
		t, ok := tasks[n.TaskID]
		if !ok {
			return nil, fmt.Errorf("notice %s names task %s that the page does not carry", n.ID, n.TaskID)
		}
		out = append(out, task.Imported{Sequence: n.Sequence, NoticeID: n.ID, Kind: n.Kind, TaskID: n.TaskID, AttemptID: n.AttemptID,
			ApprovalID: n.ApprovalID, QuestionID: n.QuestionID, Detail: n.Detail, CreatedAt: n.CreatedAt, Key: n.Key, Report: n.Report,
			Task: confirmed(t, page.Epoch)})
	}
	return out, nil
}

// confirmed is a task another machine answered, as the ledger applies it:
// with the report of each attempt its detail carries, kept per attempt.
func confirmed(t federation.Task, epoch string) task.Confirmed {
	c := task.Confirmed{TaskID: t.TaskID, ContextID: t.ContextID, Epoch: epoch, Version: t.Version, Detail: t.Detail,
		Reports: map[string]json.RawMessage{}}
	var d TaskDetail
	if json.Unmarshal(t.Detail, &d) != nil {
		return c
	}
	add := func(r *Report) {
		if r != nil && r.AttemptID != "" {
			if raw, err := json.Marshal(r); err == nil {
				c.Reports[r.AttemptID] = raw
			}
		}
	}
	add(d.Report)
	for _, a := range d.Attempts {
		add(a.Report)
	}
	return c
}
