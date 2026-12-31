package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// The readings of the limit cards (limits-view.md): each machine gives its
// own provider readings and its active usage limits; the owner's read asks
// the paired machines for theirs, and internal/limitsview merges them into
// one document.

// Bounds of one machine's readings.
const (
	// ReadingWindows bounds the windows of one reading; the rest are cut
	// and counted.
	ReadingWindows = 8
	// ReadingAccounts bounds the readings of one machine and of the
	// merged document; the oldest are cut first and counted.
	ReadingAccounts = 16
	// ReachedRows bounds the active usage limits of one machine, the
	// newest kept.
	ReachedRows = 16
)

// Reading is one account's last reading on one machine, whole: the
// windows as the provider gave them, the source, plan and observation
// time. WindowsCut counts the windows past ReadingWindows.
type Reading struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Source   string `json:"source"`
	// Arrival is how the reading came: it decides what its
	// age means on a card.
	Arrival    harness.UsageArrival  `json:"arrival"`
	Plan       string                `json:"plan"`
	ObservedAt string                `json:"observedAt"`
	Windows    []harness.UsageWindow `json:"windows"`
	WindowsCut int                   `json:"windowsCut"`
	// WindowsUnread counts the windows the source gave that its read
	// could not read (shape 2).
	WindowsUnread int `json:"windowsUnread,omitempty"`
}

// Reached is an active usage limit: the provider refused a
// turn on this account and its reset time has not passed. No text of the
// harness's error is in it.
type Reached struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Model    string `json:"model"`
	Name     string `json:"name"`
	ResetsAt string `json:"resetsAt"`
	SeenAt   string `json:"seenAt"`
}

// Readings is one machine's own readings and active usage limits. Cut
// counts the readings past ReadingAccounts or the document's bound, the
// oldest first.
type Readings struct {
	Readings []Reading `json:"readings"`
	Reached  []Reached `json:"reached"`
	Cut      int       `json:"cut"`
}

// ReadingsPart is a machine's part of the owner's readings: its entry
// and, when it answered, its answer.
type ReadingsPart struct {
	Machine  UsageMachine
	Readings *Readings
}

// readingsWait bounds how long this machine's own readings wait for the
// reads of accounts with no reading yet; an account with a
// reading answers at once.
const readingsWait = observeTimeout

// ownReadings are this machine's readings and active usage limits at now.
// The reads are those of a status read with usage, with its gate and rate.
func (s *Service) ownReadings(ctx context.Context) (Readings, error) {
	views, err := s.readUsage(ctx, false)
	if err != nil {
		return Readings{}, err
	}
	limits, err := s.store.Limits(ctx, "")
	if err != nil {
		return Readings{}, err
	}
	wait, cancel := context.WithTimeout(ctx, readingsWait)
	defer cancel()
	now := time.Now()
	out := Readings{Readings: []Reading{}, Reached: []Reached{}}
	for _, v := range views(wait) {
		if v.ObservedAt == "" {
			continue
		}
		r := Reading{Provider: v.Provider, Account: v.Account, Source: v.Source, Arrival: v.Arrival, Plan: v.Plan, ObservedAt: v.ObservedAt, Windows: []harness.UsageWindow{},
			WindowsUnread: v.WindowsUnread}
		for _, w := range v.Windows {
			r.Windows = append(r.Windows, w.UsageWindow)
		}
		if len(r.Windows) > ReadingWindows {
			r.WindowsCut, r.Windows = len(r.Windows)-ReadingWindows, r.Windows[:ReadingWindows]
		}
		out.Readings = append(out.Readings, r)
	}
	for _, l := range limits {
		if l.Kind != task.LimitUsage || limitState(l, now) != LimitActive || len(out.Reached) == ReachedRows {
			continue
		}
		out.Reached = append(out.Reached, Reached{Provider: l.Provider, Account: l.Account, Model: l.Model, Name: oneLine(clean(l.Name, 80)),
			ResetsAt: l.ResetsAt, SeenAt: l.SeenAt})
	}
	NewestReadings(out.Readings)
	if n := len(out.Readings) - ReadingAccounts; n > 0 {
		out.Cut, out.Readings = n, out.Readings[:ReadingAccounts]
	}
	return out, nil
}

// NewestReadings orders readings newest first (by observedAt), then by
// provider and account.
func NewestReadings(list []Reading) {
	slices.SortStableFunc(list, func(a, b Reading) int {
		ta, _ := time.Parse(time.RFC3339Nano, a.ObservedAt)
		tb, _ := time.Parse(time.RFC3339Nano, b.ObservedAt)
		if c := tb.Compare(ta); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Account, b.Account))
	})
}

// Refusals of the readings route, each with its stable reason.
var (
	ErrReadingsShape    = fail(InvalidArgument, fmt.Sprintf("This machine answers readings in shape %d.", federation.ReadingsShape))
	ErrReadingsTooLarge = fail(Unavailable, "This machine's readings are larger than 64 KiB, so they are not sent.")
)

// LinkReadings is the readings route: this machine's own readings and
// active usage limits, never another machine's. It needs the view scope.
// The oldest readings are cut until the document, as it is sent, is at most
// federation.MaxReadings bytes.
func (s *Service) LinkReadings(ctx context.Context, g MachineGrant, shape string) ([]byte, error) {
	if !g.Scopes.View {
		return nil, fail(PermissionDenied, "This machine did not grant view.")
	}
	if shape != fmt.Sprint(federation.ReadingsShape) {
		return nil, ErrReadingsShape
	}
	r, err := s.ownReadings(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	return fitReadings(r)
}

// fitReadings is the readings document as it is sent, at most
// federation.MaxReadings bytes: the oldest readings are cut, and
// counted, until it fits.
func fitReadings(r Readings) ([]byte, error) {
	for {
		answer, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(federation.Readings{Shape: federation.ReadingsShape, Answer: answer})
		if err != nil {
			return nil, err
		}
		if len(body) <= federation.MaxReadings {
			return body, nil
		}
		if len(r.Readings) == 0 {
			return nil, ErrReadingsTooLarge
		}
		r.Readings, r.Cut = r.Readings[:len(r.Readings)-1], r.Cut+1
	}
}

// readPeerReadings decodes a machine's readings at the one boundary:
// exactly one document of the shape asked for, in this build's own form,
// within the readings' bounds, with times that parse. Anything else is
// an error, and no part of it is used.
func readPeerReadings(raw []byte) (Readings, error) {
	var doc federation.Readings
	if err := decodeExact(raw, &doc); err != nil {
		return Readings{}, fmt.Errorf("%w: %v", errUsageUnreadable, err)
	}
	if doc.Shape != federation.ReadingsShape {
		return Readings{}, fmt.Errorf("%w: it has shape %d, this machine asked for shape %d", errUsageUnreadable, doc.Shape, federation.ReadingsShape)
	}
	var r Readings
	if err := decodeExact(doc.Answer, &r); err != nil {
		return Readings{}, fmt.Errorf("%w: %v", errUsageUnreadable, err)
	}
	bad := len(r.Readings) > ReadingAccounts || len(r.Reached) > ReachedRows || r.Cut < 0
	for _, x := range r.Readings {
		if _, err := time.Parse(time.RFC3339Nano, x.ObservedAt); err != nil || len(x.Windows) > ReadingWindows || x.WindowsCut < 0 || x.WindowsUnread < 0 ||
			x.Arrival != harness.UsagePushed && x.Arrival != harness.UsagePulled {
			bad = true
		}
	}
	for _, x := range r.Reached {
		if _, err := time.Parse(time.RFC3339Nano, x.SeenAt); err != nil {
			bad = true
		}
	}
	if bad {
		return Readings{}, fmt.Errorf("%w: it is outside the bounds or its times do not parse", errUsageUnreadable)
	}
	return r, nil
}

// askReadings reads one paired machine's readings: its health for the
// runtime id, then the readings call.
func (s *Service) askReadings(ctx context.Context, m task.Machine) (Readings, error) {
	client, h, err := s.link(ctx, m)
	if err != nil {
		return Readings{}, err
	}
	raw, err := client.Readings(ctx, h.RuntimeID, federation.ReadingsShape)
	if err != nil {
		return Readings{}, err
	}
	return readPeerReadings(raw)
}

// LimitReadings is the owner's readings across machines: this machine's
// own and each viewable paired machine's, asked at once within the remote
// wait (remoteWait); a machine without an answer is an entry with its
// state. This machine's part is first. Nothing is merged here:
// internal/limitsview merges.
func (s *Service) LimitReadings(ctx context.Context, role Role) ([]ReadingsPart, error) {
	if role != Owner {
		return nil, fail(PermissionDenied, "Only the owner reads the limits.")
	}
	self, err := s.store.Identity(ctx)
	if err != nil {
		return nil, translate(err, machineMessages)
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return nil, translate(err, machineMessages)
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	calls := askEach(ctx, s.remoteWait, usagePeers(self.MachineID, machines), settings.MachineNames, s.askReadings)
	own, err := s.ownReadings(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	out := []ReadingsPart{{Machine: UsageMachine{ID: self.MachineID, Name: DisplayName(settings.MachineNames, self.MachineID, HostName()), State: UsageAnswered},
		Readings: &own}}
	for _, c := range <-calls {
		out = append(out, ReadingsPart{Machine: c.machine, Readings: c.answer})
	}
	return out, nil
}
