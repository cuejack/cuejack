package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// The owner's view of the paired machines. On the machine that runs the work
// (B), the status route answers B's status to a grant with the view scope. On
// the delegating machine (A), one worker per active pairing reads B's health
// and, with the view scope, B's status by revision; A's owner status shows
// each machine with its runtime id, reachability, revision, freshness and
// backoff. Views live in memory only and change no task fact, ack or
// acceptance.

// viewBytes bounds the status B sends, under federation.MaxBody. The status
// is measured as it is sent: EncodeJSON, the encoder of every other reader of
// the status.
const viewBytes = 768 << 10

// LinkView is the status route: this machine's status as its owner reads
// it, at once without since, else when its revision differs from since
// or after wait seconds. It needs the view scope. Paired devices and this
// machine's own views of other machines stay here, out of the snapshot
// and its revision: a view never carries another view, so two machines
// paired both ways neither nest nor wake each other. Usage is never
// asked.
func (s *Service) LinkView(ctx context.Context, g MachineGrant, since string, wait int) (federation.View, error) {
	if !g.Scopes.View {
		return federation.View{}, fail(PermissionDenied, "This machine did not grant view.")
	}
	if wait < 0 || wait > federation.MaxPullWait {
		return federation.View{}, fail(InvalidArgument, fmt.Sprintf("wait must be between 0 and %d seconds.", federation.MaxPullWait))
	}
	st, err := s.Status(ctx, Owner, StatusRequest{Since: since, Wait: time.Duration(wait) * time.Second, forMachine: true})
	if err != nil {
		return federation.View{}, err
	}
	return s.machineView(st)
}

// machineView is st as the status route sends it: long titles cut, and the
// open prompts and tasks that fit its bound, the others counted. A view over
// its bound with no task and no prompt is refused, by its encoded size.
func (s *Service) machineView(st Status) (federation.View, error) {
	st = ShortTitles(st)
	FitStatus(&st, func(x Status) int { return encodedSize(x) }, viewBytes)
	var b bytes.Buffer
	if err := EncodeJSON(&b, st); err != nil {
		return federation.View{}, translate(err, messages{})
	}
	raw := json.RawMessage(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	if len(raw) > viewBytes {
		return federation.View{}, fail(Unavailable, fmt.Sprintf("This machine's status is larger than %d KiB, so it is not sent.", viewBytes>>10))
	}
	return federation.View{RuntimeID: s.fed.RuntimeID, Revision: st.Revision, Status: raw}, nil
}

// MachineView is a paired machine as the owner's status shows it, one for
// each active pairing (PairingID), each with its own reads:
// RuntimeID is the daemon run of the machine's last answer, Revision the
// revision of its status (with the view scope; View is that status).
// Reachable says the last read answered; Reconnecting that reads fail
// and the next one is in RetryMillis (a capped backoff). ObservedAt is
// the last answer, UpdatedSecondsAgo its age when this status was read.
type MachineView struct {
	Name         string `json:"name"`
	MachineID    string `json:"machineId"`
	PairingID    string `json:"pairingId"`
	RuntimeID    string `json:"runtimeId,omitempty"`
	Reachable    bool   `json:"reachable"`
	Reconnecting bool   `json:"reconnecting,omitempty"`
	Revision     string `json:"revision,omitempty"`
	// Reads counts the machine's answers: a view with the same count is the
	// same answer, shown again.
	Reads             int64   `json:"reads,omitempty"`
	ObservedAt        string  `json:"observedAt,omitempty"`
	UpdatedSecondsAgo *int64  `json:"updatedSecondsAgo,omitempty"`
	UnreachableSince  string  `json:"unreachableSince,omitempty"`
	RetryMillis       int64   `json:"retryMillis,omitempty"`
	Error             string  `json:"error,omitempty"`
	View              *Status `json:"view,omitempty"`
}

// Read and backoff bounds of the view workers.
const (
	viewBackoff    = 250 * time.Millisecond
	viewBackoffMax = 8 * time.Second
	// viewPoll is how often a pairing without the view scope reads health.
	viewPoll = 10 * time.Second
	// viewWait is how long one status read waits for a new revision, so
	// an idle machine's view is confirmed well within remoteStale.
	viewWait = 20
)

// machineViews holds each active pairing's view. A worker owns its entry
// by its run number: an answer of an earlier worker of the same pairing
// changes nothing.
type machineViews struct {
	mu      sync.Mutex
	runs    int64
	entries map[string]*viewEntry
	// rev counts the changes a status revision sees.
	rev *memoryRevision
}

type viewEntry struct {
	run         int64
	view        MachineView
	observed    time.Time
	unreachable time.Time
	owner       ownerSeen
}

func (v *machineViews) open(pairingID, name, machineID string) int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.entries == nil {
		v.entries = map[string]*viewEntry{}
	}
	v.runs++
	v.entries[pairingID] = &viewEntry{run: v.runs, view: MachineView{Name: name, MachineID: machineID, PairingID: pairingID}}
	v.rev.add()
	return v.runs
}

func (v *machineViews) close(pairingID string, run int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if e := v.entries[pairingID]; e != nil && e.run == run {
		delete(v.entries, pairingID)
		v.rev.add()
	}
}

// observed records an answer: the machine's runtime id and, with the
// view scope, its status, its agents' names decoded once (wireName). A
// new runtime id or revision replaces the view whole; there are no deltas.
func (v *machineViews) observed(pairingID string, run int64, runtime string, st *Status) {
	if st != nil {
		for ri := range st.Repositories {
			for wi := range st.Repositories[ri].Workspaces {
				for ai := range st.Repositories[ri].Workspaces[wi].Agents {
					a := &st.Repositories[ri].Workspaces[wi].Agents[ai]
					a.RecordedName = wireName(a.RecordedName, a.Handle)
				}
			}
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	e := v.entries[pairingID]
	if e == nil || e.run != run {
		return
	}
	before := e.view
	e.view.RuntimeID, e.view.Reachable, e.view.Reconnecting, e.view.RetryMillis, e.view.Error = runtime, true, false, 0, ""
	if st != nil {
		e.view.Revision, e.view.View = st.Revision, st
	}
	e.observed, e.unreachable = time.Now(), time.Time{}
	e.view.Reads++
	if before.RuntimeID != e.view.RuntimeID || before.Revision != e.view.Revision || !before.Reachable || before.Reconnecting {
		v.rev.add()
	}
}

// failed records a failed read and the backoff before the next one.
func (v *machineViews) failed(pairingID string, run int64, err error, retry time.Duration) {
	v.mu.Lock()
	defer v.mu.Unlock()
	e := v.entries[pairingID]
	if e == nil || e.run != run {
		return
	}
	if e.view.Reachable || !e.view.Reconnecting {
		v.rev.add()
	}
	if e.unreachable.IsZero() {
		e.unreachable = time.Now()
	}
	e.view.Reachable, e.view.Reconnecting, e.view.RetryMillis, e.view.Error = false, true, retry.Milliseconds(), clipBytes(err.Error(), 512)
}

// list is the views, by name, with their freshness now.
func (v *machineViews) list() []MachineView {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]MachineView, 0, len(v.entries))
	now := time.Now()
	for _, e := range v.entries {
		m := e.view
		if !e.observed.IsZero() {
			m.ObservedAt = e.observed.UTC().Format(time.RFC3339)
			age := int64(now.Sub(e.observed).Seconds())
			m.UpdatedSecondsAgo = &age
		}
		if !e.unreachable.IsZero() {
			// Whole: the grace of a gap counts from it.
			m.UnreachableSince = e.unreachable.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// viewSnap is a pairing's last answer as the agents listing reads it.
// Status is never changed after it is stored, so it is shared.
type viewSnap struct {
	name                  string
	reachable             bool
	observed, unreachable time.Time
	status                *Status
}

// snaps is every view by pairing id.
func (v *machineViews) snaps() map[string]viewSnap {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make(map[string]viewSnap, len(v.entries))
	for id, e := range v.entries {
		out[id] = viewSnap{name: e.view.Name, reachable: e.view.Reachable, observed: e.observed, unreachable: e.unreachable, status: e.view.View}
	}
	return out
}

// RunViews keeps a view of every active pairing until ctx ends, one
// worker per pairing; a worker ends when its pairing is no longer
// active. logf receives each worker's failures, once per change.
func (s *Service) RunViews(ctx context.Context, logf func(pairingID string, err error)) {
	s.eachPairing(ctx, logf, s.viewWorker)
}

func (s *Service) viewWorker(ctx context.Context, m task.Machine, logf func(string, error)) {
	pairingID := m.PairingID
	run := s.views.open(pairingID, m.Name, m.MachineID)
	defer s.views.close(pairingID, run)
	retry, failures := linkRetry{base: viewBackoff, max: viewBackoffMax, graceMax: viewGraceMax}, failureLog{}
	var at viewAt
	for ctx.Err() == nil {
		// One wake cuts at most one wait: the channel is taken anew at
		// each read.
		wake := s.wakeC()
		err := s.viewOnce(ctx, pairingID, run, &at)
		switch {
		case errors.Is(err, errPairingEnded):
			return
		case err == nil:
			retry.ok()
			failures.ok()
			continue
		case ctx.Err() != nil:
			return
		}
		// A gap: the next read is a whole snapshot, and the next owner
		// pull a whole document.
		at.since, at.owner = "", ownerAt{}
		backoff := retry.failed(err, time.Now())
		s.views.failed(pairingID, run, err, backoff)
		if failures.changed(err) {
			logf(pairingID, err)
		}
		pause(ctx, backoff, wake)
	}
}

// viewAt is where a view worker is: the runtime id and status revision
// of the machine's last answer, and where its owner pulls are.
type viewAt struct {
	runtime, since string
	owner          ownerAt
}

// viewOnce reads a pairing's machine once: its health, then with the
// view scope its status, waiting for a revision other than the last one
// while the runtime id stays; a new runtime id reads a whole snapshot at
// once. The pairing is checked again before the answer is applied.
func (s *Service) viewOnce(ctx context.Context, pairingID string, run int64, at *viewAt) error {
	m, err := s.store.MachineByRef(ctx, pairingID)
	if err != nil || m.State != "active" {
		return errPairingEnded
	}
	ctx, cancel := context.WithTimeout(ctx, s.remoteWait+federation.MaxPullWait*time.Second)
	defer cancel()
	client, h, err := s.link(ctx, m)
	if err != nil {
		return err
	}
	// A good health read wakes the pairing's outbox: the machine is back, or
	// still there for what waits.
	s.wakeOutbox(pairingID)
	if h.RuntimeID != at.runtime {
		at.runtime, at.since = h.RuntimeID, ""
	}
	// The owner document before the status wait, so a long wait does not hold
	// a pull back.
	if err := s.ownerOnce(ctx, m, run, client, h, &at.owner); err != nil {
		return err
	}
	var st *Status
	if m.Scopes.View {
		wait := s.viewWait
		if at.since == "" {
			wait = 0
		}
		v, err := client.View(ctx, h.RuntimeID, at.since, wait)
		if err != nil {
			return err
		}
		st = &Status{}
		if err := json.Unmarshal(v.Status, st); err != nil || v.RuntimeID != h.RuntimeID {
			return fmt.Errorf("machine %s answered a status this machine cannot apply", m.Name)
		}
	}
	if now, err := s.store.MachineByRef(ctx, pairingID); err != nil || now.State != "active" || now.MachineID != m.MachineID {
		return errPairingEnded
	}
	s.views.observed(pairingID, run, h.RuntimeID, st)
	if st != nil {
		at.since = st.Revision
		return nil
	}
	select {
	case <-ctx.Done():
	case <-time.After(s.viewPoll):
	}
	return nil
}
