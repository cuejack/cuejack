package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/task"
)

// The token usage read: one operation for the owner's `cuejack usage`, the
// originator's `usage` tool and the originator's task view. It folds the
// ledger's records, an executor turn or an item that a session reported, into
// a total and groups of one shape; a value that was not reported stays null,
// never 0.

// Usage group keys (UsageQuery.By).
const (
	UsageByDay        = "day"
	UsageByRepository = "repository"
	UsageByHarness    = "harness"
	// UsageByProvider is the earlier name of UsageByHarness: the same
	// groups.
	UsageByProvider = "provider"
	UsageByModel    = "model"
	UsageByUse      = "use"
	UsageByTask     = "task"
	UsageBySession  = "session"
	// UsageByMachine is in the owner's read only: one group for each machine
	// that answered, its key the machine id.
	UsageByMachine = "machine"
)

// Bounds of a usage answer.
const (
	UsageGroupsDefault = 50
	UsageGroupsMax     = 200
	UsageAnswerMax     = 256 << 10 // bytes, with the wire's encoder
	// usageRefusedMax bounds the refusal reasons a machine's loss lists;
	// the others are one entry.
	usageRefusedMax = 16
)

// UnknownScope is the unknown-record state of a turn whose adapter reported
// counts that its contract gives no scope.
const UnknownScope = harness.ReasonScopeUnknown

// NotCountedRemoteDelegations is the source whose tokens no read of this
// machine counts (UsageAnswer.NotCounted), beside the stored declarations'
// names (harness.NotCounted*).
const NotCountedRemoteDelegations = "remote_delegations"

// NotCountedRunningTurns is the source of the turns that a session runs
// now (task.UsageRead.Running): their usage comes with their turn end.
// Records is their number; Harness the context's provider.
const NotCountedRunningTurns = "running_turns"

// UsageQuery selects a usage read. Since and Until are RFC 3339 times, a
// duration back from now (90m, 24h, 7d) or a date (YYYY-MM-DD: the start
// of that day in the zone); Until is exclusive.
type UsageQuery struct {
	Prices     bool   `json:"prices,omitempty"`
	Originator string `json:"originator,omitempty"`
	Since      string `json:"since,omitempty"`
	Until      string `json:"until,omitempty"`
	By         string `json:"by,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	// Zone is the time zone that cuts days and reads a date bound: an IANA
	// name or an offset such as +08:00; "" is the local zone of the daemon
	// that is asked.
	Zone string `json:"zone,omitempty"`
	// Days asks for the day series beside the selection.
	Days *UsageSpan `json:"days,omitempty"`
	// Machines asks for the owner's read across machines: this machine and
	// its paired machines, merged. Without it every read is of this machine,
	// in the shape it had before that read existed.
	Machines bool `json:"machines,omitempty"`
	// Machine keeps one machine of the read across machines: a paired
	// machine's name, a machine id, or "this" for this machine.
	Machine string `json:"machine,omitempty"`
	// Delegation asks for the delegated work beside the tokens: the read
	// across machines with the day series and a closed range.
	Delegation bool `json:"delegation,omitempty"`
}

// UsageSpan is a time range in a query's forms (UsageQuery.Since): Since
// inclusive, Until exclusive, "" open.
type UsageSpan struct {
	Since string `json:"since"`
	Until string `json:"until"`
}

// UsageDays is the day series of a read: the records of its range, which
// holds the selection's, as day groups of the answer's zone, from the same
// snapshot as the total. Groups are in date order; when they were cut the
// newest stayed, Rest sums the older ones and GroupsCut says so. Groups and
// Rest are every record of the range.
type UsageDays struct {
	Since     string       `json:"since"`
	Until     string       `json:"until"`
	Groups    []UsageGroup `json:"groups"`
	Rest      *UsageSum    `json:"rest,omitempty"`
	GroupsCut *UsageCut    `json:"groupsCut,omitempty"`
}

// UsageAnswer is the read's answer.
type UsageAnswer struct {
	Since string `json:"since,omitempty"`
	Until string `json:"until,omitempty"`
	By    string `json:"by,omitempty"`
	// Zone is the zone the read used, when it used one: for day groups or a
	// date bound. Day keys are local dates of it.
	Zone string `json:"zone,omitempty"`
	// Machine is the id of the one machine the read across machines was
	// kept to (UsageQuery.Machine); "" for every machine.
	Machine string `json:"machine,omitempty"`
	// Coverage sums the machines of the read across machines: complete only
	// when every machine answered with complete coverage. A read of this
	// machine has none; its one machine says it.
	Coverage string   `json:"coverage,omitempty"`
	Total    UsageSum `json:"total"`
	// Groups are the shown groups; Rest sums the others.
	Groups    []UsageGroup `json:"groups,omitempty"`
	Rest      *UsageSum    `json:"rest,omitempty"`
	GroupsCut *UsageCut    `json:"groupsCut,omitempty"`
	// Days is the day series, when the query asked for it.
	Days *UsageDays `json:"days,omitempty"`
	// Delegation is the delegated work, when the query asked for it.
	Delegation *UsageDelegation `json:"delegation,omitempty"`
	// NotCounted and Declared come from the declarations stored with the
	// selected records, never from a plugin at read time.
	NotCounted []NotCounted   `json:"notCounted"`
	Declared   UsageDeclared  `json:"declared"`
	Machines   []UsageMachine `json:"machines"`
}

// UsageSum is the usage of a set of records: a record is an executor turn or
// an item that a session reported. Token sums add up across groups; record
// counts do not across models or uses (a record can have two).
type UsageSum struct {
	Amount     *price.Amount `json:"amount,omitempty"`
	Input      KindSum       `json:"input"`
	Output     KindSum       `json:"output"`
	CacheRead  KindSum       `json:"cacheRead"`
	CacheWrite KindSum       `json:"cacheWrite"`
	// Reasoning is part of Output.
	Reasoning KindSum `json:"reasoning"`
	// Records counts every selected record, with numbers or not.
	Records int `json:"records"`
	// UnknownRecords counts the records without numbers in the sum, by
	// state (recovered, not_captured, absent, unreadable, cut, refused,
	// unattributed, scope_unknown).
	UnknownRecords map[string]int `json:"unknownRecords,omitempty"`
	// PartialRecords counts the records whose numbers hold only part of
	// their tokens, by the name of what they lack (harness.Partial*).
	PartialRecords map[string]int `json:"partialRecords,omitempty"`
	// Caveats counts the records by caveat name.
	Caveats map[string]int `json:"caveats,omitempty"`
	// FallbackModelRecords have a row whose model is the one the host
	// stated, not one the harness named.
	FallbackModelRecords int `json:"fallbackModelRecords"`
}

// KindSum is one token kind. Tokens sums the counts that the records reported
// and is null when none did. Partial says that the records hold an amount of
// this kind that Tokens does not: a record without numbers, a count that was
// unreadable (Incomplete rows) or that the source never gives (NotGiven
// rows), a record marked partial, a 0 that may be a missing count, or a sum
// over the largest number (Overflow: Tokens is null then).
type KindSum struct {
	Tokens     *int64 `json:"tokens"`
	Partial    bool   `json:"partial"`
	Incomplete int    `json:"incomplete"`
	NotGiven   int    `json:"notGiven"`
	Overflow   bool   `json:"overflow,omitempty"`
}

// UsageGroup is one group: its key ("" when the key is not known: a
// record without a task, a model or harness that was not captured) and
// its usage.
//
// Machine is the id of the machine whose ledger holds the group's records, in
// the owner's read by repository, session or task: those keys are a machine's
// own paths and ids, so a group is of one machine and two machines' groups
// never merge.
//
// AllOfMachine says that the group holds every selected record of its
// machine: that machine does not give this grouping to another machine (by
// session), so its key is "".
//
// Lacking says that the group is not the whole of its key: a machine that cut
// its own groups (UsageMachine.GroupsCut) holds a part of this key in its
// rest. Every kind of such a group is partial.
type UsageGroup struct {
	Key          string `json:"key"`
	Machine      string `json:"machine,omitempty"`
	AllOfMachine bool   `json:"allOfMachine,omitempty"`
	Lacking      bool   `json:"lacking,omitempty"`
	UsageSum
}

// UsageCut says that groups were left out of Groups: Shown of Of are
// listed; Reason is "limit" (the query's limit), "size" (the answer's
// bound) or "machine" (only a machine's own answer was cut); Kept says
// which stayed: "newest" (days) or "largest" (by tokens).
//
// When a machine's own answer came with cut groups (UsageMachine.GroupsCut),
// its rest is in Rest and cannot be split again, and Of counts a key that it
// holds there once more: it is an upper bound.
//
// From is in a cut of days in a named zone: the first day that is known
// whole. The days from it on are every day of the range with a record, so a
// day without a group there has none; a day before it is not known, with a
// group or without one. It is the oldest day kept, or the latest such day of
// the machines that cut their own days.
type UsageCut struct {
	Shown  int    `json:"shown"`
	Of     int    `json:"of"`
	Reason string `json:"reason"`
	Kept   string `json:"kept"`
	From   string `json:"from,omitempty"`
}

// NotCounted is spend that the selected records do not hold: unknown, never
// 0. For a name of a stored declaration, Harness is the harness of the
// records that name it and Records their number. For remote_delegations,
// Count is the number of delegations; in the read across machines there is
// one entry for each machine and history of it that took them (Machine,
// History), and only when no answer of that history is in the read.
type NotCounted struct {
	Source  string `json:"source"`
	Harness string `json:"harness,omitempty"`
	Machine string `json:"machine,omitempty"`
	History string `json:"history,omitempty"`
	// Newest and Untimed are in a machine's own answer only: the newest
	// creation time that the other machine gave a task of these delegations,
	// by that machine's clock, and the number of them with no such time.
	Newest  string `json:"newest,omitempty"`
	Untimed int    `json:"untimed,omitempty"`
	Records *int   `json:"records,omitempty"`
	Count   *int   `json:"count,omitempty"`
}

// UsageDeclared sums the other stored declarations of the selected records,
// in records.
type UsageDeclared struct {
	// Records name a stored declaration; NotRecorded name none (a row
	// from before the ledger stored declarations, or a turn without a
	// row): what they do not count is not known.
	Records     int `json:"records"`
	NotRecorded int `json:"notRecorded"`
	// AsObserved records are observations, each counted once: their total
	// is not proved complete and is not a lower bound.
	AsObserved int `json:"asObserved"`
	// Includes counts the records by what their numbers hold beyond the
	// main loop's own calls; ModelUnknown by the uses whose rows can have
	// no model.
	Includes     map[string]int `json:"includes,omitempty"`
	ModelUnknown map[string]int `json:"modelUnknown,omitempty"`
}

// UsageMachine is a machine the answer covers: this one in this slice.
// CapturedSince is the time from which every ended prompted turn of the
// machine is counted, with data or as unknown. ItemsSince is the first
// observation that a session reported ("" when the ledger holds none, and
// absent from a read that selects no item): before it, the usage of sessions
// is not known. Loss lists the evidence about reported observations that are
// in no record; it has no range, and only its entries of the counted scope
// are gaps. Coverage says whether all of that leaves the range whole; Ranges
// give each source's effective range ("" is open).
//
// In the read across machines Name is the machine's display name, and a
// machine that gave no answer is an entry with another State and its Reason,
// and nothing else: no number, no coverage. History is the history of the
// ledger that answered (its history epoch: a ledger put back from a backup
// has another). HistoryChanged says that a machine of the read gave
// delegations to another history of this machine: the answer does not hold
// them, and they stay not counted.
type UsageMachine struct {
	Prices         *price.Info `json:"prices,omitempty"`
	ID             string      `json:"id"`
	Name           string      `json:"name,omitempty"`
	State          string      `json:"state"`
	Reason         string      `json:"reason,omitempty"`
	History        string      `json:"history,omitempty"`
	HistoryChanged bool        `json:"historyChanged,omitempty"`
	// GroupsCut says, in the merged answer, that this machine cut its own
	// groups: what it cut is in the answer's rest.
	GroupsCut bool `json:"groupsCut,omitempty"`
	// DaysCut says the same of its day series, and DaysFrom the first day
	// that the machine kept: its days before it are not in the answer's days.
	DaysCut       bool   `json:"daysCut,omitempty"`
	DaysFrom      string `json:"daysFrom,omitempty"`
	AsOf          string `json:"asOf,omitempty"`
	CapturedSince string `json:"capturedSince,omitempty"`
	// TasksSince is the creation time of the machine's first task, with the
	// delegated work; absent when its ledger has none.
	TasksSince string       `json:"tasksSince,omitempty"`
	ItemsSince string       `json:"itemsSince,omitempty"`
	Coverage   string       `json:"coverage,omitempty"`
	Ranges     []UsageRange `json:"ranges,omitempty"`
	Loss       []UsageLoss  `json:"loss,omitempty"`
}

// States of a machine in a usage answer (UsageMachine.State). Only an
// answered machine has numbers in the answer.
const (
	UsageAnswered = "answered"
	// UsageUnreachable: no call reached the machine, or it failed there.
	UsageUnreachable = "unreachable"
	// UsageSlow: no answer came within the read's bound.
	UsageSlow = "slow"
	// UsageRefused: the machine's grant does not allow the read.
	UsageRefused = "refused"
	// UsageNotSupported: the machine runs an older Cuejack: another wire
	// version, or it does not know the call or this shape of the answer.
	UsageNotSupported = "not_supported"
	// UsageNewer: the machine runs a newer Cuejack: this machine needs the
	// update.
	UsageNewer = "newer"
	// UsageUnreadable: an answer came that this machine cannot read
	// whole; no part of it is used.
	UsageUnreadable = "unreadable"
	// UsageTooLarge: the answer is over its bound.
	UsageTooLarge = "too_large"
	// UsageNotAsked: more machines are paired than one read asks.
	UsageNotAsked = "not_asked"
)

// Coverage of a machine's answer (UsageMachine.Coverage).
const (
	// UsageCoverageComplete: the range starts at or after CapturedSince
	// and ItemsSince, and the machine has no loss evidence of the counted
	// scope.
	UsageCoverageComplete = "complete"
	// UsageCoveragePartial: a part of the range is before a source's
	// start, or loss evidence of the counted scope exists; what is
	// missing is not counted.
	UsageCoveragePartial = "partial"
)

// Sources of a machine's answer (UsageRange.Source).
const (
	UsageSourceTurnRows     = "turn_rows"     // executor turns with a usage row
	UsageSourceRecovered    = "recovered"     // ended prompted turns without one
	UsageSourceSessionItems = "session_items" // items that sessions reported
)

// UsageRange is the range one source of the answer covers: since
// inclusive, until exclusive, "" open.
type UsageRange struct {
	Source string `json:"source"`
	Since  string `json:"since"`
	Until  string `json:"until"`
}

// Loss evidence (UsageLoss.Evidence).
const (
	UsageLossCut     = "cut"      // observations over a bound or dropped before the ledger
	UsageLossUnkeyed = "unkeyed"  // items without an identity
	UsageLossLost    = "lost"     // series whose observations were lost while the daemon was away
	UsageLossLostAny = "lost_any" // observations lost that name no session
	UsageLossRefused = "refused"  // reports that the ledger refused, by reason
)

// Scopes of loss evidence (UsageLoss.Scope).
const (
	// UsageScopeCounted: a gap in what the machine counts. It has no
	// time, so it makes the coverage of every range partial.
	UsageScopeCounted = "counted"
	// UsageScopeOutside: a report that the ledger refused because it
	// names a session whose usage this source does not count. It is not a
	// gap of the counted scope and does not change the coverage.
	UsageScopeOutside = "outside"
)

// The reasons of the refusals outside the counted scope, as the answer gives
// them.
const (
	UsageRefusedNotRegistered = task.RefusedNotRegistered // no Cuejack session is registered for it
	UsageRefusedNotReporter   = spoolNotReporter          // no plugin reports the usage of its sessions
)

// UsageLoss is one piece of evidence about reported observations that are in
// no record. Count is observations or reports, Series the series it concerns,
// Since the first time it was set, Harness the plugin that reports refused
// outside the counted scope named; each only where the evidence has one. It
// holds no token number and has no range.
type UsageLoss struct {
	Evidence string `json:"evidence"`
	Scope    string `json:"scope"`
	Reason   string `json:"reason,omitempty"`
	Harness  string `json:"harness,omitempty"`
	Count    int    `json:"count,omitempty"`
	Series   int    `json:"series,omitempty"`
	Since    string `json:"since,omitempty"`
}

// refusedOutside reports whether a refusal reason says that the report named
// a session outside the counted scope: one that is not registered as a joined
// session, or a session of no reporting plugin. The list is closed: every
// other reason, also one this daemon does not know, is a gap in the counted
// scope.
func refusedOutside(reason string) bool {
	switch reason {
	case UsageRefusedNotRegistered, UsageRefusedNotReporter:
		return true
	}
	return false
}

var usageBy = []string{UsageByDay, UsageByRepository, UsageByHarness, UsageByProvider, UsageByModel, UsageByUse, UsageByTask, UsageBySession}

// Usage reads the token usage of this machine: its executor turns and, for
// the owner, the items its sessions reported. An agent reads the turns of the
// tasks its originator holds now.
func (s *Service) Usage(ctx context.Context, role Role, q UsageQuery) (UsageAnswer, error) {
	if err := require(role, Agent, "reading usage"); err != nil {
		return UsageAnswer{}, err
	}
	sel := task.UsageSelection{}
	if role == Agent {
		who, err := originator(role, q.Originator)
		if err != nil {
			return UsageAnswer{}, err
		}
		sel.Holder = who
	}
	now := time.Now()
	zone, err := s.zone(q.Zone, now)
	if err != nil {
		return UsageAnswer{}, err
	}
	// The answer names the zone only when the read used it.
	zoned := q.By == UsageByDay
	for _, b := range []struct {
		name, v string
		to      *string
	}{{"since", q.Since, &sel.Since}, {"until", q.Until, &sel.Until}} {
		at, dated, err := usageTime(b.name, b.v, now, zone)
		if err != nil {
			return UsageAnswer{}, err
		}
		*b.to, zoned = at, zoned || dated
	}
	if sel.Since != "" && sel.Until != "" && sel.Since >= sel.Until {
		return UsageAnswer{}, fail(InvalidArgument, "since must be before until.")
	}
	if q.Days != nil {
		if q.By == UsageByDay {
			return UsageAnswer{}, fail(InvalidArgument, "days is the day series beside another grouping. With by day the groups are the days.")
		}
		span := &task.UsageSpan{}
		for _, b := range []struct {
			name, v string
			to      *string
		}{{"days.since", q.Days.Since, &span.Since}, {"days.until", q.Days.Until, &span.Until}} {
			if *b.to, _, err = usageTime(b.name, b.v, now, zone); err != nil {
				return UsageAnswer{}, err
			}
		}
		if !spanHolds(*span, sel) {
			return UsageAnswer{}, fail(InvalidArgument, "The range of days must hold the range of since and until.")
		}
		sel.Wider, zoned = span, true
	}
	if q.Machines && role != Owner {
		return UsageAnswer{}, fail(InvalidArgument, "Only the owner reads other machines. This read is of this machine.")
	}
	if !q.Machines && (q.By == UsageByMachine || q.Machine != "") {
		return UsageAnswer{}, fail(InvalidArgument, "Only the owner's read across machines names machines. This read is of this machine.")
	}
	if q.By != "" && q.By != UsageByMachine && !slices.Contains(usageBy, q.By) {
		if q.Machines {
			return UsageAnswer{}, fail(InvalidArgument, "by must be day, repository, harness, model, use, task, session or machine.")
		}
		return UsageAnswer{}, fail(InvalidArgument, "by must be day, repository, harness, model, use, task or session.")
	}
	if q.Limit < 0 || q.Limit > UsageGroupsMax {
		return UsageAnswer{}, fail(InvalidArgument, "limit must be 1 to 200.")
	}
	if q.Limit > 0 && q.By == "" {
		return UsageAnswer{}, fail(InvalidArgument, "limit needs by.")
	}
	if q.Delegation && !q.Machines {
		return UsageAnswer{}, fail(InvalidArgument, "Only the owner's read across machines gives the delegated work.")
	}
	if q.Delegation {
		if err := delegationBounds(sel); err != nil {
			return UsageAnswer{}, err
		}
	}
	read := ledgerRead{sel: sel, by: q.By, now: now, priced: q.Prices, zone: zone, named: zoned, delegation: q.Delegation}
	if q.Machines {
		return s.ownerUsage(ctx, read, q)
	}
	return s.tokenUsage(ctx, read, q.Limit)
}

// taskUsage is the usage member of a task view: the same read, priced, for
// one task while who holds it ("" for the owner: any holder). The read's own
// snapshot applies both, so a claim after the view's check gives no turns of
// the new holder.
func (s *Service) taskUsage(ctx context.Context, taskID, who string, at time.Time, ledger usageLedger, id task.Identity) (*UsageAnswer, error) {
	a, err := s.tokenUsage(ctx, ledgerRead{sel: task.UsageSelection{TaskID: taskID, Holder: who}, now: at, zone: utcZone, priced: true, ledger: ledger, id: id}, 0)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// declaredBy counts the selected records by the stored declaration they
// name and by their harness.
type declaredBy struct {
	id      int64
	harness string
}

// spanHolds says whether a range holds a selection's range ("" is open).
func spanHolds(span task.UsageSpan, sel task.UsageSelection) bool {
	return (span.Since == "" || sel.Since != "" && span.Since <= sel.Since) && (span.Until == "" || sel.Until != "" && span.Until >= sel.Until)
}

// ledgerRead is one read of this machine's ledger (localUsage): the
// selection, the grouping and the zone that cuts its days. machines says
// that it is a machine's part of the read across machines.
type ledgerRead struct {
	sel      task.UsageSelection
	by       string
	now      time.Time
	machines bool
	priced   bool
	zone     usageZone
	// named says that the answer names the zone. It is set before the groups
	// are bounded: a cut of days in a named zone says its first known day.
	named bool
	// delegation asks for the delegated work in the same snapshot;
	// delegationBounds checked the ranges.
	delegation bool
	// ledger, when set, is the snapshot that the read folds (a task view's),
	// and id this machine's identity, read before it: the
	// snapshot holds the ledger's one connection.
	ledger usageLedger
	id     task.Identity
}

// usageLedger is where a read's records come from: the store, which opens
// its own snapshot, or a task view's snapshot.
type usageLedger interface {
	ReadUsage(context.Context, task.UsageSelection, func(task.UsageRecord) error) (task.UsageRead, error)
}

// tokenUsage is a task's and an agent's read: this machine's records, with
// the groups bounded for the local API.
func (s *Service) tokenUsage(ctx context.Context, read ledgerRead, limit int) (UsageAnswer, error) {
	out, err := s.localUsage(ctx, read)
	if err == nil {
		boundGroups(&out, limit, UsageAnswerMax, usageSize)
	}
	if err == nil && usageSize(out) > UsageAnswerMax {
		err = fail(Unavailable, "The usage answer is larger than 256 KiB, so it is not sent.")
	}
	return out, err
}

// localUsage is the one read of this machine's ledger behind every view, with
// every group: the caller bounds them. As a machine's part of the read across
// machines (machines: the owner's selection, no holder and no task) it names
// this machine and its history, puts the machine on the groups whose keys are
// a machine's own, and counts the remote delegations by the machine and
// history that took them. Days are cut in the read's zone.
func (s *Service) localUsage(ctx context.Context, in ledgerRead) (UsageAnswer, error) {
	sel, by, now, machines := in.sel, in.by, in.now, in.machines
	// The read's one time: the range check of its running turns and its
	// machine's asOf. It was taken before the snapshot began.
	sel.AsOf = task.Stamp(now)
	ledger, id := in.ledger, in.id
	if ledger == nil {
		var err error
		if id, err = s.store.Identity(ctx); err != nil {
			return UsageAnswer{}, translate(err, machineMessages)
		}
		ledger = s.store
	}
	out := UsageAnswer{By: by, NotCounted: []NotCounted{}}
	if in.named {
		out.Zone = in.zone.name
	}
	var prices *price.Snapshot
	if in.priced {
		prices = price.Embedded()
		if s.prices != nil {
			prices = s.prices.Snapshot()
		}
		out.Total.Amount = &price.Amount{}
	}
	if sel.Since != "" {
		out.Since = sel.Since
	}
	out.Until = sel.Until
	groups := map[string]*UsageSum{}
	declared := map[declaredBy]int{}
	// The day series: the one ledger read gives the records of the wider
	// range, each is folded into its day, and into the total and the groups
	// only when it is in the selection's own range.
	var days map[string]*UsageSum
	if sel.Wider != nil {
		days = map[string]*UsageSum{}
	}
	fold := func(to map[string]*UsageSum, key string, r task.UsageRecord, rows []task.ModelUsage) {
		g := to[key]
		if g == nil {
			g = &UsageSum{}
			to[key] = g
		}
		g.add(r, rows)
		if prices != nil {
			g.addPrice(r, rows, prices)
		}
	}
	// The delegated work: a second fold of the same snapshot.
	var delegated *delegationFold
	if in.delegation {
		delegated = newDelegationFold(in.zone, sel.Since, sel.Until, now)
		sel.Delegation = &task.DelegationSelection{Hours: task.UsageSpan{Since: sel.Since, Until: sel.Until}, Task: delegated.task, Span: delegated.span}
	}
	models := map[string]bool{}
	read, err := ledger.ReadUsage(ctx, sel, func(r task.UsageRecord) error {
		if prices != nil {
			for _, m := range r.Models {
				models[m.Model] = true
			}
		}
		if days != nil {
			fold(days, in.zone.day(r.At), r, nil)
			if r.At < sel.Since || sel.Until != "" && r.At >= sel.Until {
				return nil
			}
		}
		declared[declaredBy{r.Declaration, r.Harness}]++
		out.Total.add(r, nil)
		if prices != nil {
			out.Total.addPrice(r, nil, prices)
		}
		if by == "" || by == UsageByMachine {
			return nil
		}
		for key, rows := range usageKeys(by, r, in.zone) {
			fold(groups, key, r, rows)
		}
		return nil
	})
	if err != nil {
		return UsageAnswer{}, translate(err, taskMessages)
	}
	s.wantPrices(models)
	out.Machines = []UsageMachine{usageMachine(id.MachineID, sel, read, now)}
	if prices != nil {
		info := prices.Info()
		out.Machines[0].Prices = &info
	}
	if machines {
		out.Machines[0].History = id.Epoch
	}
	if delegated != nil {
		d := delegated.done()
		out.Delegation = &d
		out.Machines[0].TasksSince = read.TasksSince
	}
	out.NotCounted, out.Declared = usageDeclared(declared, read, machines)
	if by != "" {
		out.Groups = []UsageGroup{}
		for key, g := range groups {
			out.Groups = append(out.Groups, UsageGroup{Key: key, UsageSum: *g})
		}
		if machines && usageKeyLocal(by) {
			for i := range out.Groups {
				out.Groups[i].Machine = id.MachineID
			}
		}
		if by == UsageByMachine {
			out.Groups = append(out.Groups, UsageGroup{Key: id.MachineID, UsageSum: out.Total})
		}
	}
	if days != nil {
		out.Days = &UsageDays{Since: sel.Wider.Since, Until: sel.Wider.Until, Groups: []UsageGroup{}}
		for key, g := range days {
			out.Days.Groups = append(out.Days.Groups, UsageGroup{Key: key, UsageSum: *g})
		}
	}
	return out, nil
}

// usageKeyLocal says whether the keys of a grouping are a machine's own: a
// repository is a path of that machine, a session and a task are ids of its
// ledger. Such groups name their machine and never merge with another
// machine's.
func usageKeyLocal(by string) bool {
	return by == UsageByRepository || by == UsageBySession || by == UsageByTask
}

// usageMachine states what this machine's answer covers: each source's range,
// and for the reported items their start and the loss evidence the ledger
// has. A gap of the counted scope has no time, so it makes every range
// partial; a refusal of a session outside that scope is listed and changes no
// coverage.
func usageMachine(id string, sel task.UsageSelection, read task.UsageRead, now time.Time) UsageMachine {
	m := UsageMachine{ID: id, State: UsageAnswered, AsOf: task.Stamp(now), CapturedSince: read.CapturedSince, Coverage: UsageCoverageComplete}
	if sel.Since < read.CapturedSince {
		m.Coverage = UsageCoveragePartial
	}
	if items := read.Items; items != nil {
		m.ItemsSince = items.Since
		m.Loss = usageLoss(*items)
		gap := slices.ContainsFunc(m.Loss, func(l UsageLoss) bool { return l.Scope == UsageScopeCounted })
		if items.Since == "" || sel.Since < items.Since || gap {
			m.Coverage = UsageCoveragePartial
		}
	}
	m.Ranges = usageRanges(sel.Since, sel.Until, m.CapturedSince, m.ItemsSince, sel.TaskID == "")
	return m
}

// usageRanges is each source's effective range for a selection: the one
// statement of it, which the read of another machine's answer checks against
// the selection it asked for. The reported items are a source only from their
// first observation on; remote says whether the read counts remote
// delegations.
func usageRanges(since, until, capturedSince, itemsSince string, remote bool) []UsageRange {
	out := []UsageRange{{Source: UsageSourceTurnRows, Since: since, Until: until},
		{Source: UsageSourceRecovered, Since: max(since, capturedSince), Until: until}}
	if itemsSince != "" {
		out = append(out, UsageRange{Source: UsageSourceSessionItems, Since: max(since, itemsSince), Until: until})
	}
	if remote {
		out = append(out, UsageRange{Source: NotCountedRemoteDelegations, Since: since, Until: until})
	}
	return out
}

// usageLoss lists the loss evidence of the reported items, in a fixed order:
// the gaps of the counted scope (the refusals by reason, the largest
// usageRefusedMax and one entry "other" for the rest), then the refusals of
// sessions outside it, by reason and plugin.
func usageLoss(items task.UsageItemsRead) []UsageLoss {
	var out []UsageLoss
	gap := func(l UsageLoss) { l.Scope = UsageScopeCounted; out = append(out, l) }
	if items.Cut > 0 {
		gap(UsageLoss{Evidence: UsageLossCut, Count: items.Cut, Series: items.CutSeries})
	}
	if items.Unkeyed > 0 {
		gap(UsageLoss{Evidence: UsageLossUnkeyed, Count: items.Unkeyed, Series: items.UnkeyedSeries})
	}
	if items.LostSeries > 0 {
		gap(UsageLoss{Evidence: UsageLossLost, Series: items.LostSeries, Since: items.LostSince})
	}
	if items.LostAny != "" {
		gap(UsageLoss{Evidence: UsageLossLostAny, Since: items.LostAny})
	}
	// A gap is counted by reason; a refusal outside the scope keeps its
	// plugin too.
	refused := map[task.SpoolRefusal]int{}
	for k, n := range items.Refused {
		if !refusedOutside(k.Reason) {
			k.Harness = ""
		}
		refused[k] += n
	}
	keys := slices.SortedFunc(maps.Keys(refused), func(a, b task.SpoolRefusal) int {
		if n, m := refused[a], refused[b]; n != m {
			return m - n
		}
		return cmp.Or(strings.Compare(a.Reason, b.Reason), strings.Compare(a.Harness, b.Harness))
	})
	var outside []UsageLoss
	shown, other := 0, 0
	for _, k := range keys {
		n := refused[k]
		switch {
		case refusedOutside(k.Reason):
			outside = append(outside, UsageLoss{Evidence: UsageLossRefused, Scope: UsageScopeOutside, Reason: k.Reason, Harness: k.Harness, Count: n})
		case shown < usageRefusedMax:
			shown++
			gap(UsageLoss{Evidence: UsageLossRefused, Reason: k.Reason, Count: n})
		default:
			other += n
		}
	}
	if other > 0 {
		gap(UsageLoss{Evidence: UsageLossRefused, Reason: "other", Count: other})
	}
	return append(out, outside...)
}

// usageDeclared turns the selected records' stored declarations into the
// answer's notCounted and declared members. It reads no plugin: a record says
// what the declaration stored with it says, and a record without one is
// counted as not recorded. Names are listed by harness, then name; the remote
// delegations of the selection come last.
func usageDeclared(counts map[declaredBy]int, read task.UsageRead, machines bool) ([]NotCounted, UsageDeclared) {
	var d UsageDeclared
	names := map[[2]string]int{} // harness, name
	count := func(to *map[string]int, list []string, n int) {
		for _, name := range list {
			if *to == nil {
				*to = map[string]int{}
			}
			(*to)[name] += n
		}
	}
	for by, n := range counts {
		stored, ok := read.Declarations[by.id]
		if !ok {
			d.NotRecorded += n
			continue
		}
		d.Records += n
		if stored.AsObserved {
			d.AsObserved += n
		}
		count(&d.Includes, stored.Includes, n)
		count(&d.ModelUnknown, stored.ModelUnknown, n)
		for _, name := range stored.NotCounted {
			names[[2]string{by.harness, name}] += n
		}
	}
	out := []NotCounted{}
	for _, key := range slices.SortedFunc(maps.Keys(names), func(a, b [2]string) int { return slices.Compare(a[:], b[:]) }) {
		n := names[key]
		out = append(out, NotCounted{Source: key[1], Harness: key[0], Records: &n})
	}
	for _, provider := range slices.Sorted(maps.Keys(read.Running)) {
		n := read.Running[provider]
		out = append(out, NotCounted{Source: NotCountedRunningTurns, Harness: provider, Records: &n})
	}
	switch {
	case machines:
		// By the machine and history that took them: the merge drops an entry
		// when an answer of that history is in the read.
		for _, r := range read.Remote {
			n := r.Count
			out = append(out, NotCounted{Source: NotCountedRemoteDelegations, Machine: r.MachineID, History: r.Epoch, Count: &n, Newest: r.Newest, Untimed: r.Untimed})
		}
	case read.RemoteDelegations > 0:
		n := read.RemoteDelegations
		out = append(out, NotCounted{Source: NotCountedRemoteDelegations, Count: &n})
	}
	return out, d
}

// usageKeys gives the groups a record is in, each with the token rows that
// count there (nil: all of them). A day is the civil date of the record's
// time in the zone. By model or use, a record is in the group of each of its
// rows' values, and a record without rows in the sums is in the "" group.
func usageKeys(by string, r task.UsageRecord, zone usageZone) map[string][]task.ModelUsage {
	switch by {
	case UsageByDay:
		return map[string][]task.ModelUsage{zone.day(r.At): nil}
	case UsageByRepository:
		return map[string][]task.ModelUsage{r.Repository: nil}
	case UsageByHarness, UsageByProvider:
		return map[string][]task.ModelUsage{r.Harness: nil}
	case UsageByTask:
		return map[string][]task.ModelUsage{r.TaskID: nil}
	case UsageBySession:
		return map[string][]task.ModelUsage{r.SessionID: nil}
	}
	out := map[string][]task.ModelUsage{}
	if r.State != task.UsageReported || len(r.Models) == 0 {
		out[""] = nil
		return out
	}
	for _, m := range r.Models {
		key := m.Model
		if by == UsageByUse {
			key = m.Use
		}
		out[key] = append(out[key], m)
	}
	return out
}

func (u *UsageSum) kinds() [5]*KindSum {
	return [5]*KindSum{&u.Input, &u.Output, &u.CacheRead, &u.CacheWrite, &u.Reasoning}
}

func bump(m *map[string]int, name string, n int) {
	if *m == nil {
		*m = map[string]int{}
	}
	(*m)[name] += n
}

// add counts record r in the sum with rows (nil: all of the record's rows).
// An unattributed item's rows stay out: its tokens have neither a model nor a
// use.
func (u *UsageSum) add(r task.UsageRecord, rows []task.ModelUsage) {
	u.Records++
	if r.State != task.UsageReported {
		// A turn whose adapter reported counts of unknown scope is its own
		// kind of unknown record: the tokens were reported, and are not in
		// the sum.
		state := r.State
		if state == task.UsageUnreadable && r.Reason == harness.ReasonScopeUnknown {
			state = UnknownScope
		}
		bump(&u.UnknownRecords, state, 1)
		for _, k := range u.kinds() {
			k.Partial = true
		}
		return
	}
	if r.Partial != "" {
		bump(&u.PartialRecords, r.Partial, 1)
	}
	if r.Caveat != "" {
		bump(&u.Caveats, r.Caveat, 1)
	}
	if rows == nil {
		rows = r.Models
	}
	fallback := false
	for _, m := range rows {
		fallback = fallback || m.ModelFrom == harness.ModelFromTurnEnd
		for i, c := range [5]task.TokenCount{m.Input, m.Output, m.CacheRead, m.CacheWrite, m.Reasoning} {
			k := u.kinds()[i]
			k.add(c)
			// The record's count is known to hold only part, or its 0
			// may stand for a count that was not sent.
			if r.Partial != "" || (r.Caveat == harness.CaveatZeroOrMissing && c.Tokens != nil && *c.Tokens == 0) {
				k.Partial = true
			}
		}
	}
	if fallback {
		u.FallbackModelRecords++
	}
}

// plus adds n to the sum's tokens with the overflow check: a sum over the
// largest number has no number.
func (k *KindSum) plus(n int64) {
	switch {
	case k.Overflow:
	case k.Tokens == nil:
		k.Tokens = &n
	case n > math.MaxInt64-*k.Tokens:
		k.Tokens, k.Overflow, k.Partial = nil, true, true
	default:
		n += *k.Tokens
		k.Tokens = &n
	}
}

func (k *KindSum) add(c task.TokenCount) {
	switch c.State {
	case harness.TokensReported:
		if c.Tokens != nil && *c.Tokens >= 0 {
			k.plus(*c.Tokens)
		} else {
			k.Incomplete++
			k.Partial = true
		}
	case harness.TokensNotGiven:
		k.NotGiven++
		k.Partial = true
	default:
		k.Incomplete++
		k.Partial = true
	}
}

func (k *KindSum) merge(o KindSum) {
	if o.Overflow {
		k.Tokens, k.Overflow = nil, true
	} else if o.Tokens != nil {
		k.plus(*o.Tokens)
	}
	k.Partial = k.Partial || o.Partial
	k.Incomplete += o.Incomplete
	k.NotGiven += o.NotGiven
}

// merge adds o to the sum (the rest of a cut).
func (u *UsageSum) merge(o UsageSum) {
	if o.Amount != nil {
		if u.Amount == nil {
			u.Amount = &price.Amount{}
		}
		u.Amount.Merge(*o.Amount)
	}
	for i, k := range u.kinds() {
		k.merge(*o.kinds()[i])
	}
	u.Records += o.Records
	for _, m := range []struct {
		to   *map[string]int
		from map[string]int
	}{{&u.UnknownRecords, o.UnknownRecords}, {&u.PartialRecords, o.PartialRecords}, {&u.Caveats, o.Caveats}} {
		for name, n := range m.from {
			bump(m.to, name, n)
		}
	}
	u.FallbackModelRecords += o.FallbackModelRecords
}

// tokens orders the groups: the reported input, output and cache tokens
// (reasoning is part of output), at most the largest number.
func (u UsageSum) tokens() int64 {
	var n int64
	for _, k := range []KindSum{u.Input, u.Output, u.CacheRead, u.CacheWrite} {
		switch {
		case k.Overflow || (k.Tokens != nil && *k.Tokens > math.MaxInt64-n):
			return math.MaxInt64
		case k.Tokens != nil:
			n += *k.Tokens
		}
	}
	return n
}

// FitUsage cuts an answer's groups until size, a wire's own measure of what
// it sends, is at most max: the local API's document here, an MCP result in
// the MCP server. The same cut as the read's: the first groups of the read's
// order stay, the others go to rest, the total never changes. Fixed fields
// that still exceed the bound return an error.
func FitUsage(a *UsageAnswer, max int, size func(UsageAnswer) int) error {
	boundGroups(a, len(a.Groups), max, size)
	if size(*a) > max {
		return fail(Unavailable, "The usage answer is larger than its transport limit, so it is not sent.")
	}
	return nil
}

// grouping is one list of an answer's groups with its rest and its cut: the
// groups of By, or the day series. Both are ordered, cut and merged by the
// same code.
//
// from says that a cut of this list of days states its first known day: the
// answer names its zone.
type grouping struct {
	day    bool
	from   bool
	groups *[]UsageGroup
	rest   **UsageSum
	cut    **UsageCut
}

// groupings lists the answer's groupings: the groups of By first.
func (a *UsageAnswer) groupings() []grouping {
	var out []grouping
	if a.By != "" {
		out = append(out, grouping{a.By == UsageByDay, a.By == UsageByDay && a.Zone != "", &a.Groups, &a.Rest, &a.GroupsCut})
	}
	if a.Days != nil {
		out = append(out, grouping{true, a.Zone != "", &a.Days.Groups, &a.Days.Rest, &a.Days.GroupsCut})
	}
	return out
}

// kept says which groups a cut keeps.
func (g grouping) kept() string {
	if g.day {
		return "newest"
	}
	return "largest"
}

// order puts the groups in the order a cut keeps them: days newest
// first, other groups by tokens, largest first.
func (g grouping) order() {
	if g.day {
		slices.SortFunc(*g.groups, func(x, y UsageGroup) int { return strings.Compare(y.Key, x.Key) })
		return
	}
	slices.SortFunc(*g.groups, func(x, y UsageGroup) int {
		if n, m := x.tokens(), y.tokens(); n != m {
			if n > m {
				return -1
			}
			return 1
		}
		if c := strings.Compare(x.Key, y.Key); c != 0 {
			return c
		}
		return strings.Compare(x.Machine, y.Machine)
	})
}

// cutTo keeps the first n groups and moves the others into the rest.
func (g grouping) cutTo(n int, reason string) {
	if len(*g.groups) <= n {
		return
	}
	if *g.rest == nil {
		*g.rest = &UsageSum{}
	}
	of, from := len(*g.groups), ""
	if *g.cut != nil {
		of, from = (*g.cut).Of, (*g.cut).From
	}
	if g.from {
		// The first day known whole: the oldest day kept (the list is newest
		// first here); with no day kept, the day after the newest one cut. A
		// boundary that a machine's own cut gave stays when it is later.
		first := dayAfter((*g.groups)[0].Key)
		if n > 0 {
			first = (*g.groups)[n-1].Key
		}
		from = max(from, first)
	}
	for _, x := range (*g.groups)[n:] {
		(*g.rest).merge(x.UsageSum)
	}
	*g.groups = (*g.groups)[:n]
	*g.cut = &UsageCut{Shown: n, Of: of, Reason: reason, Kept: g.kept(), From: from}
}

// dayAfter is the day key after a day key; the key itself when it is no
// date.
func dayAfter(key string) string {
	d, err := time.Parse(time.DateOnly, key)
	if err != nil {
		return key
	}
	return d.AddDate(0, 0, 1).Format(time.DateOnly)
}

// boundGroups orders the answer's groups, keeps the first limit of the groups
// of By (default 50) and the newest UsageGroupsMax days of the day series,
// and then, while size is over max, halves the list whose groups take more
// bytes (the groups of By when equal), so a list that is not the cause of the
// size is not cut. Which list is larger is a comparison of the two; the bound
// itself is size, the wire's own measure. A cut of days keeps the newest, of
// other groups the largest. The total never changes. Days are then listed in
// date order.
func boundGroups(a *UsageAnswer, limit, max int, size func(UsageAnswer) int) {
	if limit == 0 {
		limit = UsageGroupsDefault
	}
	lists := a.groupings()
	for i, g := range lists {
		g.order()
		if i == 0 && a.By != "" {
			g.cutTo(limit, "limit")
		} else {
			g.cutTo(UsageGroupsMax, "limit")
		}
	}
	for size(*a) > max {
		var largest *grouping
		most := 0
		for i := range lists {
			if len(*lists[i].groups) == 0 {
				continue
			}
			raw, _ := json.Marshal(*lists[i].groups)
			if largest == nil || len(raw) > most {
				largest, most = &lists[i], len(raw)
			}
		}
		if largest == nil {
			break
		}
		largest.cutTo(len(*largest.groups)/2, "size")
	}
	for _, g := range lists {
		if g.day {
			slices.Reverse(*g.groups)
		}
	}
}

// usageSize is the answer's size with the wire's encoder (the local API
// writes one json.Encoder document).
func usageSize(a UsageAnswer) int {
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(a); err != nil {
		return UsageAnswerMax + 1
	}
	return b.Len()
}

// usageTime reads a since or until value: RFC 3339, a duration back from now
// such as 90m, 24h or 7d, or a date (YYYY-MM-DD), which is the start of that
// day in the zone (dated says so). It returns a ledger stamp.
func usageTime(name, v string, now time.Time, zone usageZone) (stamp string, dated bool, err error) {
	if v == "" {
		return "", false, nil
	}
	if at, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return task.Stamp(at), false, nil
	}
	if at, ok := zone.dayStart(v); ok {
		return task.Stamp(at), true, nil
	}
	d, err := time.ParseDuration(v)
	if days, ok := strings.CutSuffix(v, "d"); ok {
		var n time.Duration
		if n, err = time.ParseDuration(days + "h"); err == nil {
			d = n * 24
		}
	}
	if err != nil || d <= 0 {
		return "", false, fail(InvalidArgument, name+" must be an RFC 3339 time, a date (YYYY-MM-DD) or a duration such as 90m, 24h or 7d.")
	}
	return task.Stamp(now.Add(-d)), false, nil
}
