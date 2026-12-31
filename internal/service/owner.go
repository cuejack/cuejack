package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// Owner sync (owner-sync.md): each machine keeps the owner document, the
// owner's settings shared by every paired machine, and pulls each paired
// machine's document in its view worker to merge it by version.

func wireOwner(entries []task.OwnerEntry) []federation.OwnerEntry {
	out := make([]federation.OwnerEntry, len(entries))
	for i, e := range entries {
		out[i] = federation.OwnerEntry{Key: e.Key, Value: e.Value, Wall: e.Wall, Count: e.Count, Machine: e.Machine}
	}
	return out
}

func ledgerOwner(entries []federation.OwnerEntry) []task.OwnerEntry {
	out := make([]task.OwnerEntry, len(entries))
	for i, e := range entries {
		out[i] = task.OwnerEntry{Key: e.Key, Value: e.Value, OwnerVersion: task.OwnerVersion{Wall: e.Wall, Count: e.Count, Machine: e.Machine}}
	}
	return out
}

// LinkHealth is the health route's answer.
func (s *Service) LinkHealth(ctx context.Context, h federation.Health) (federation.Health, error) {
	if h.Restored {
		return h, nil
	}
	rev, err := s.store.OwnerRevision(ctx)
	if err != nil {
		return federation.Health{}, translate(err, messages{})
	}
	h.OwnerRevision = rev
	return h, nil
}

// LinkOwner is the owner route: the answer body as it is sent.
func (s *Service) LinkOwner(ctx context.Context, since int64) ([]byte, error) {
	doc, err := s.linkOwner(ctx, since)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	if err := EncodeJSON(&body, doc); err != nil {
		return nil, translate(err, messages{})
	}
	if body.Len() > federation.MaxOwner {
		return nil, ErrOwnerTooLarge
	}
	return body.Bytes(), nil
}

// ErrOwnerTooLarge is LinkOwner's refusal of a document over
// federation.MaxOwner; the route sends it with the stable reason
// federation.OwnerReasonTooLarge.
var ErrOwnerTooLarge = fail(Unavailable, federation.OwnerTooLarge)

func (s *Service) linkOwner(ctx context.Context, since int64) (federation.OwnerDocument, error) {
	id, err := s.store.Identity(ctx)
	if err != nil {
		return federation.OwnerDocument{}, translate(err, messages{})
	}
	if id.Restored() {
		return federation.OwnerDocument{}, quarantine
	}
	doc, err := s.store.OwnerDocument(ctx)
	if err != nil {
		return federation.OwnerDocument{}, translate(err, messages{})
	}
	if since == doc.Revision {
		return federation.OwnerDocument{Revision: doc.Revision, Unchanged: true}, nil
	}
	return federation.OwnerDocument{Revision: doc.Revision, Entries: wireOwner(doc.Entries)}, nil
}

// The reasons a paired machine's owner document is not synced
// (OwnerSync.Reason).
const (
	OwnerTooLarge     = "tooLarge"
	OwnerCannotApply  = "cannotApply"
	OwnerQuarantine   = "quarantine"
	OwnerPeerRestored = "peerQuarantine"
	OwnerUnreachable  = "unreachable"
	OwnerNotRead      = "notRead"
)

// OwnerValueNotAccepted is the reason of a skipped entry
// (OwnerSkipped.Reason): this machine cannot accept its value, which is
// from a newer Cuejack or corrupt.
const OwnerValueNotAccepted = "valueNotAccepted"

// OwnerSkipped is one entry of a paired machine's owner document that the last
// apply left out: its Key, its Setting label and why, as a stable word.
type OwnerSkipped struct {
	Key     string `json:"key"`
	Setting string `json:"setting"`
	Reason  string `json:"reason"`
}

// OwnerSync is the owner sync state of a paired machine. Text is the line the
// owner reads.
type OwnerSync struct {
	Synced   bool   `json:"synced"`
	Revision int64  `json:"revision,omitempty"`
	SyncedAt string `json:"syncedAt,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// Skipped are the entries the last apply left out.
	Skipped []OwnerSkipped `json:"skipped,omitempty"`
	Text    string         `json:"text"`
}

// ownerSeen is what a view worker last saw of a machine's owner
// document: why its last pull applied nothing, the revision last applied, when, and the
// keys that apply skipped.
type ownerSeen struct {
	read     bool
	reason   string
	revision int64
	at       time.Time
	skipped  []string
}

// ownerObserved changes a worker's owner record.
func (v *machineViews) ownerObserved(pairingID string, run int64, change func(*ownerSeen)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if e := v.entries[pairingID]; e != nil && e.run == run {
		e.owner.read = true
		change(&e.owner)
	}
}

// ownerOf is a pairing's owner record and whether it was reached.
func (v *machineViews) ownerOf(pairingID string) (ownerSeen, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if e := v.entries[pairingID]; e != nil {
		return e.owner, e.view.Reachable
	}
	return ownerSeen{}, false
}

// ownerSync composes an active pairing's owner sync state from this
// machine's quarantine and its worker's record, at now.
func ownerSync(name string, restored bool, seen ownerSeen, reachable bool, now time.Time) OwnerSync {
	out := OwnerSync{}
	last := ""
	if seen.revision > 0 {
		out.Revision, out.SyncedAt = seen.revision, seen.at.UTC().Format(time.RFC3339)
		last = "; last synced " + age(now, out.SyncedAt) + " ago"
	}
	why := ""
	switch {
	case restored:
		out.Reason, why = OwnerQuarantine, "this machine is in quarantine"
	case !seen.read:
		out.Reason, why = OwnerNotRead, name+" was not read yet"
	case !reachable:
		out.Reason, why = OwnerUnreachable, name+" is offline"
	case seen.reason == OwnerPeerRestored:
		out.Reason, why = OwnerPeerRestored, name+" is in quarantine"
	case seen.reason == OwnerTooLarge:
		out.Reason, why = OwnerTooLarge, "its owner settings are larger than 256 KiB"
	case seen.reason == OwnerCannotApply:
		out.Reason, why = OwnerCannotApply, name+" sent owner settings this machine cannot apply"
	case seen.revision == 0:
		out.Reason, why = OwnerNotRead, name+" was not read yet"
	}
	switch {
	case out.Reason != "":
		out.Text = "not synced: " + why + last
	default:
		out.Synced, out.Text = true, "synced "+age(now, out.SyncedAt)+" ago"
	}
	if len(seen.skipped) > 0 {
		labels := make([]string, len(seen.skipped))
		for i, key := range seen.skipped {
			labels[i] = task.OwnerSettingLabel(key)
			out.Skipped = append(out.Skipped, OwnerSkipped{Key: key, Setting: labels[i], Reason: OwnerValueNotAccepted})
		}
		out.Text += "; this machine cannot accept " + name + "'s value of " + strings.Join(labels, ", ") + ", so it keeps its own"
	}
	return out
}

// ownerAt is where a view worker's owner pulls are: the runtime id and owner
// document revision of the last apply, or of the last refusal that a retry of
// the same revision cannot change.
type ownerAt struct {
	runtime  string
	revision int64
}

// ownerOnce is a view worker's owner step after a health read. A failed call is
// a failure, and the worker backs off as for its view.
func (s *Service) ownerOnce(ctx context.Context, m task.Machine, run int64, client *federation.Client, h federation.Health, at *ownerAt) error {
	record := func(change func(*ownerSeen)) { s.views.ownerObserved(m.PairingID, run, change) }
	if h.Restored {
		record(func(o *ownerSeen) { o.reason = OwnerPeerRestored })
		return nil
	}
	if id, err := s.store.Identity(ctx); err != nil || id.Restored() {
		return err
	}
	if h.RuntimeID == at.runtime && h.OwnerRevision == at.revision {
		return nil
	}
	since := int64(0)
	if h.RuntimeID == at.runtime {
		since = at.revision
	}
	refused := func(reason string) error {
		at.runtime, at.revision = h.RuntimeID, h.OwnerRevision
		record(func(o *ownerSeen) { o.reason = reason })
		return nil
	}
	doc, err := client.Owner(ctx, h.RuntimeID, since)
	switch {
	case errors.Is(err, federation.ErrOwnerTooLarge):
		return refused(OwnerTooLarge)
	case errors.Is(err, federation.ErrOwnerInvalid):
		return refused(OwnerCannotApply)
	case err != nil:
		return err
	}
	var entries []task.OwnerEntry
	if !doc.Unchanged {
		entries = ledgerOwner(doc.Entries)
	}
	merged, err := s.store.MergeOwner(ctx, m.PairingID, m.MachineID, entries)
	switch {
	case errors.Is(err, task.ErrQuarantine), errors.Is(err, task.ErrNotPairing):
		// The ledger shows why; the next read pulls again.
		return nil
	case errors.Is(err, task.ErrInvalid):
		return refused(OwnerCannotApply)
	case err != nil:
		return err
	}
	if merged.RetentionChanged {
		s.wakeRetention()
	}
	at.runtime, at.revision = h.RuntimeID, doc.Revision
	record(func(o *ownerSeen) {
		o.reason, o.revision, o.at = "", doc.Revision, time.Now()
		if !doc.Unchanged {
			o.skipped = merged.Skipped
		}
	})
	return nil
}

// OwnerConflict is an owner setting this machine had set that sync replaced:
// Setting names it for people; Mine and Theirs are the values (none: not set);
// From is the display name of the machine whose edit won, At when it was
// applied here.
type OwnerConflict struct {
	Key       string          `json:"key"`
	Setting   string          `json:"setting"`
	Mine      json.RawMessage `json:"mine,omitempty"`
	Theirs    json.RawMessage `json:"theirs,omitempty"`
	MachineID string          `json:"machineId"`
	From      string          `json:"from"`
	At        string          `json:"at"`
}

// ownerConflicts reads the conflict record with names: names gives each
// known machine id its display name.
func (s *Service) ownerConflicts(ctx context.Context, names map[string]string) ([]OwnerConflict, error) {
	record, err := s.store.OwnerConflicts(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	name := func(id string) string {
		if n := names[id]; n != "" {
			return n
		}
		return id
	}
	out := []OwnerConflict{}
	for _, c := range record {
		setting := task.OwnerSettingLabel(c.Key)
		if id, ok := strings.CutPrefix(c.Key, task.OwnerMachineNames); ok {
			setting = "Name of " + name(id)
		}
		out = append(out, OwnerConflict{Key: c.Key, Setting: setting, Mine: c.Mine, Theirs: c.Theirs, MachineID: c.Machine, From: name(c.Machine), At: c.At})
	}
	return out, nil
}

// OwnerConflictRequest ends one entry of the conflict record: UseMine writes
// this machine's recorded value again; else the entry is only dismissed.
type OwnerConflictRequest struct {
	Key     string `json:"key"`
	UseMine bool   `json:"useMine,omitempty"`
}

// ResolveOwnerConflict ends one entry of the conflict record. Use mine is an
// ordinary local write of the recorded value, so it is the newest edit and wins
// on every paired machine. Owner only.
func (s *Service) ResolveOwnerConflict(ctx context.Context, role Role, in OwnerConflictRequest) (MachineList, error) {
	if err := require(role, Owner, "changing owner settings"); err != nil {
		return MachineList{}, err
	}
	if err := s.store.ResolveOwnerConflict(ctx, in.Key, in.UseMine); err != nil {
		return MachineList{}, translate(err, messages{
			notFound: "No setting with this key was changed by sync. List them with cuejack machine list.",
			invalid:  "This machine has too many display names. Clear one with cuejack machine display-name --clear --machine MACHINE.",
		})
	}
	if in.UseMine && in.Key == "activityRetentionDays" {
		s.wakeRetention()
	}
	return s.Machines(ctx, role)
}
