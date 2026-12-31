package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/task"
)

// The owner's usage read across machines. A machine's answer is its own
// truth: it is the read of that machine's ledger only, it is never computed
// again here and never stored. A record is in one ledger, and a machine
// answers with no other machine's records, so no record is in two answers.

const (
	// usagePeersMax bounds the machines one read asks; the others are entries
	// "not_asked".
	usagePeersMax = 16
)

// peerUsage is a paired machine's part of a read: its entry and, when it
// answered, its answer.
type peerUsage struct {
	machine UsageMachine
	answer  *UsageAnswer
}

// ownerUsage is the owner's read: this machine's records and each viewable
// paired machine's own answer, merged. With q.Machine it is kept to one
// machine.
func (s *Service) ownerUsage(ctx context.Context, read ledgerRead, q UsageQuery) (UsageAnswer, error) {
	sel := read.sel
	self, err := s.store.Identity(ctx)
	if err != nil {
		return UsageAnswer{}, translate(err, machineMessages)
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return UsageAnswer{}, translate(err, machineMessages)
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return UsageAnswer{}, translate(err, messages{})
	}
	peers := usagePeers(self.MachineID, machines)
	local := true
	out := UsageAnswer{By: q.By, Since: sel.Since, Until: sel.Until}
	if read.named {
		out.Zone = read.zone.name
	}
	if q.Machine != "" {
		if q.Machine == "this" || q.Machine == self.MachineID {
			peers = nil
		} else {
			i := slices.IndexFunc(peers, func(m task.Machine) bool {
				return m.Name == q.Machine || m.MachineID == q.Machine || m.PairingID == q.Machine
			})
			if i < 0 {
				return UsageAnswer{}, fail(NotFound, "No paired machine has this name or id. This machine is \"this\"; to list the others, give your user this command: cuejack machine list.")
			}
			peers, local = peers[i:i+1], false
		}
		out.Machine = self.MachineID
		if !local {
			out.Machine = peers[0].MachineID
		}
	}
	// The peers are asked while this machine reads its own ledger. Each
	// machine is asked for as many groups as a read may hold, so that its own
	// cut is rare: its rest cannot be split here.
	wire := federation.UsageQuery{Prices: q.Prices, Since: sel.Since, Until: sel.Until, By: q.By}
	if sel.Wider != nil {
		// The day series comes with the same call. The answer has it also
		// when no machine answered: no day then.
		wire.Days = &federation.UsageSpan{Since: sel.Wider.Since, Until: sel.Wider.Until}
		out.Days = &UsageDays{Since: sel.Wider.Since, Until: sel.Wider.Until}
	}
	if q.By == UsageByDay || wire.Days != nil {
		// Every machine cuts the same days: the zone goes with the query when
		// a machine must cut days.
		wire.Zone = read.zone.name
	}
	if q.By == UsageBySession {
		// A machine gives its session keys to no other machine: it is asked
		// for its one sum.
		wire.By = UsageByMachine
	}
	if q.By != "" {
		wire.Limit = UsageGroupsMax
	}
	if q.Delegation {
		// The delegated work comes with the same call. The answer has it also
		// when no machine answered: no task then.
		wire.Delegation = true
		out.Delegation = &UsageDelegation{}
	}
	answers := s.askPeers(ctx, peers, wire, settings.MachineNames)
	var parts []peerUsage
	if local {
		read.machines = true
		a, err := s.localUsage(ctx, read)
		if err != nil {
			return UsageAnswer{}, err
		}
		a.Machines[0].Name = DisplayName(settings.MachineNames, self.MachineID, HostName())
		parts = append(parts, peerUsage{machine: a.Machines[0], answer: &a})
	}
	for _, p := range <-answers {
		if p.answer != nil && q.By == UsageBySession {
			allOfMachine(p.answer)
		}
		parts = append(parts, p)
	}
	if q.Prices {
		out.Total.Amount = &price.Amount{}
	}
	mergeBounded(&out, parts, q.Limit)
	if usageSize(out) > UsageAnswerMax {
		return UsageAnswer{}, fail(Unavailable, "The usage answer is larger than 256 KiB, so it is not sent.")
	}
	return out, nil
}

// allOfMachine turns a machine's answer by machine into its part of a read by
// session: one group that holds every record of that machine, with no key.
func allOfMachine(a *UsageAnswer) {
	a.By = UsageBySession
	for i := range a.Groups {
		a.Groups[i] = UsageGroup{Machine: a.Groups[i].Key, AllOfMachine: true, UsageSum: a.Groups[i].UsageSum}
	}
}

// mergeBounded merges the parts into out and bounds the groups for the local
// API: one fitting path. A group that lacks a machine's part has its mark
// before the cut is chosen, so the measured size holds it; the mark is one
// boolean, a constant number of bytes a group. Then each shown group with the
// mark gets its kinds partial, which makes the document no larger ("true" for
// "false"). The rest and the total keep their unmarked sums: a cut merges a
// group's sums only.
func mergeBounded(out *UsageAnswer, parts []peerUsage, limit int) {
	mergeUsage(out, parts)
	boundGroups(out, limit, UsageAnswerMax, usageSize)
	for _, list := range out.groupings() {
		for i := range *list.groups {
			if g := &(*list.groups)[i]; g.Lacking {
				for _, k := range g.kinds() {
					k.Partial = true
				}
			}
		}
	}
}

// usagePeers is the paired machines a read covers: the active pairings,
// at most one for each machine id, never this machine itself.
func usagePeers(self string, machines []task.Machine) []task.Machine {
	var out []task.Machine
	for _, m := range machines {
		if m.State == "active" && m.MachineID != self {
			out = append(out, m)
		}
	}
	return out
}

// askPeers asks every peer for its usage at once and gives their parts, in
// the peers' order, after at most wait, the remote wait.
func (s *Service) askPeers(ctx context.Context, peers []task.Machine, q federation.UsageQuery, names map[string]string) <-chan []peerUsage {
	done := make(chan []peerUsage, 1)
	calls := askEach(ctx, s.remoteWait, peers, names, func(ctx context.Context, m task.Machine) (UsageAnswer, error) { return s.askPeer(ctx, m, q) })
	go func() {
		got := <-calls
		parts := make([]peerUsage, len(got))
		for i, c := range got {
			parts[i] = peerUsage{machine: c.machine}
			if c.answer != nil {
				c.answer.Machines[0].Name = c.machine.Name
				parts[i] = peerUsage{machine: c.answer.Machines[0], answer: c.answer}
			}
		}
		done <- parts
	}()
	return done
}

// peerCall is a paired machine's part of a read across machines: its
// entry and, when it answered, its answer.
type peerCall[T any] struct {
	machine UsageMachine
	answer  *T
}

// askEach calls every peer at once and gives their parts, in the peers'
// order, on the channel after at most wait, the remote wait: a machine that
// has not answered then is "slow", whatever its call does afterwards. At most
// usagePeersMax machines are asked; a pairing without the view scope is not
// asked. One machine never holds another's answer. A machine that answered
// has the state answered.
func askEach[T any](ctx context.Context, wait time.Duration, peers []task.Machine, names map[string]string, call func(context.Context, task.Machine) (T, error)) <-chan []peerCall[T] {
	done := make(chan []peerCall[T], 1)
	parts := make([]peerCall[T], len(peers))
	type result struct {
		i    int
		part peerCall[T]
	}
	results := make(chan result, len(peers))
	ctx, cancel := context.WithTimeout(ctx, wait)
	waiting := 0
	for i, m := range peers {
		entry := UsageMachine{ID: m.MachineID, Name: DisplayName(names, m.MachineID, m.Name)}
		switch {
		case i >= usagePeersMax:
			entry.State, entry.Reason = UsageNotAsked, fmt.Sprintf("One read asks at most %d machines.", usagePeersMax)
			parts[i] = peerCall[T]{machine: entry}
		case !m.Scopes.View:
			entry.State, entry.Reason = UsageRefused, "The pairing has no view grant."
			parts[i] = peerCall[T]{machine: entry}
		default:
			entry.State, entry.Reason = UsageSlow, fmt.Sprintf("No answer within %d seconds.", int(wait.Seconds()))
			parts[i] = peerCall[T]{machine: entry}
			waiting++
			go func() {
				a, err := call(ctx, m)
				part := peerCall[T]{machine: entry}
				if err != nil {
					part.machine.State, part.machine.Reason = usagePeerState(err)
				} else {
					part.machine.State, part.machine.Reason = UsageAnswered, ""
					part.answer = &a
				}
				results <- result{i, part}
			}()
		}
	}
	go func() {
		defer cancel()
		for ; waiting > 0; waiting-- {
			select {
			case r := <-results:
				parts[r.i] = r.part
			case <-ctx.Done():
				// An answer that came with the bound still counts.
				for {
					select {
					case r := <-results:
						parts[r.i] = r.part
						continue
					default:
					}
					break
				}
				done <- parts
				return
			}
		}
		done <- parts
	}()
	return done
}

// errUsageUnreadable: a machine's usage answer cannot be read whole.
var errUsageUnreadable = errors.New("the answer cannot be read")

// askPeer reads one paired machine's own answer: its health for the runtime
// id, then the usage call. The answer is decoded whole and checked, or it is
// an error: no part of an answer that this build cannot fully read is used.
func (s *Service) askPeer(ctx context.Context, m task.Machine, q federation.UsageQuery) (UsageAnswer, error) {
	client, h, err := s.link(ctx, m)
	if err != nil {
		return UsageAnswer{}, err
	}
	raw, err := client.Usage(ctx, h.RuntimeID, q)
	if err != nil {
		return UsageAnswer{}, err
	}
	return readPeerUsage(raw, m.MachineID, q)
}

// readPeerUsage decodes a machine's usage answer at the one boundary: exactly
// one document of the shape this build reads, that is what this build's own
// encoder writes for what it read (so no member is unknown, and none that the
// encoder always writes is absent, null or of another type), for that machine
// alone, with the effective ranges of the selection asked for. Anything else
// is an error, and no part of the answer is used.
func readPeerUsage(raw []byte, machineID string, q federation.UsageQuery) (UsageAnswer, error) {
	var doc federation.Usage
	if err := decodeExact(raw, &doc); err != nil {
		return UsageAnswer{}, fmt.Errorf("%w: %v", errUsageUnreadable, err)
	}
	wantShape := federation.UsageShape
	if q.Prices {
		wantShape = federation.UsagePriceShape
	}
	if doc.Shape != wantShape {
		return UsageAnswer{}, fmt.Errorf("%w: it has shape %d, this machine reads shape %d", errUsageUnreadable, doc.Shape, federation.UsageShape)
	}
	var a UsageAnswer
	if err := decodeExact(doc.Answer, &a); err != nil {
		return UsageAnswer{}, fmt.Errorf("%w: %v", errUsageUnreadable, err)
	}
	wrong := func(what string) (UsageAnswer, error) {
		return UsageAnswer{}, fmt.Errorf("%w: %s", errUsageUnreadable, what)
	}
	if len(a.Machines) != 1 || a.NotCounted == nil {
		return wrong("it is not that machine's own answer")
	}
	m := a.Machines[0]
	if err := validateUsagePrice(a, q.Prices); err != nil {
		return wrong(err.Error())
	}
	switch {
	case m.ID != machineID || m.State != UsageAnswered || m.History == "" || m.HistoryChanged || m.AsOf == "" || m.CapturedSince == "":
		return wrong("it is not that machine's own answer")
	case a.Since != q.Since || a.Until != q.Until || a.By != q.By || a.Machine != "" || a.Coverage != "" || a.By == UsageBySession:
		return wrong("it answers another selection")
	case a.Zone != q.Zone:
		// Days of another cut never merge as if they were these: an answer
		// names the zone asked, or none when none was asked.
		return wrong("its days are not cut in the zone asked")
	case !slices.Equal(m.Ranges, usageRanges(q.Since, q.Until, m.CapturedSince, m.ItemsSince, true)):
		return wrong("its ranges are not those of the selection")
	case m.Coverage != UsageCoveragePartial && (m.Coverage != UsageCoverageComplete || q.Since < m.CapturedSince || m.ItemsSince == "" || q.Since < m.ItemsSince):
		return wrong("its coverage does not follow from its ranges")
	case a.By == "" && (a.Groups != nil || a.Rest != nil || a.GroupsCut != nil):
		return wrong("it has groups that were not asked for")
	case a.GroupsCut != nil && a.Rest == nil || m.GroupsCut || m.DaysCut:
		return wrong("its cut groups have no rest")
	case (a.Days == nil) != (q.Days == nil):
		return wrong("its day series is not the one asked for")
	case m.DaysFrom != "" || !cutFromValid(a.GroupsCut, a.Groups, a.By == UsageByDay && q.Zone != ""):
		return wrong("its cut does not say the first day it kept")
	case m.TasksSince != "" && (a.Delegation == nil || !validStamp(m.TasksSince)):
		return wrong("its first task is not a time of its delegated work")
	}
	if err := checkDelegation(a.Delegation, q); err != nil {
		return wrong(err.Error())
	}
	if d := a.Days; d != nil {
		// The day series of the range asked, in the zone asked: plain day
		// groups of that machine.
		if d.Since != q.Days.Since || d.Until != q.Days.Until || d.Groups == nil || d.GroupsCut != nil && d.Rest == nil || !cutFromValid(d.GroupsCut, d.Groups, true) {
			return wrong("its day series is not the one asked for")
		}
		for _, g := range d.Groups {
			if g.Machine != "" || g.AllOfMachine || g.Lacking {
				return wrong("a day group names a machine")
			}
		}
	}
	for _, n := range a.NotCounted {
		if n.Source == NotCountedRemoteDelegations && (n.Machine == "" || n.History == "" || n.Count == nil) || n.Source != NotCountedRemoteDelegations && n.Records == nil {
			return wrong("a not-counted entry has no count")
		}
	}
	for _, g := range a.Groups {
		want := ""
		if usageKeyLocal(a.By) {
			want = machineID
		}
		if g.Machine != want || g.AllOfMachine || g.Lacking || a.By == UsageByMachine && (g.Key != machineID || len(a.Groups) != 1) {
			return wrong("a group names another machine")
		}
	}
	return a, nil
}

// cutFromValid checks the first known day of a machine's own cut. A cut of
// days in a named zone (days) says it: a date, the key of its oldest shown
// day, which leads the groups, or with no day shown any date. Every other cut
// says none.
func cutFromValid(c *UsageCut, groups []UsageGroup, days bool) bool {
	switch {
	case c == nil:
		return true
	case !days:
		return c.From == ""
	}
	if _, err := time.Parse(time.DateOnly, c.From); err != nil {
		return false
	}
	return len(groups) == 0 || groups[0].Key == c.From
}

// decodeExact decodes exactly one JSON document into v, and accepts it
// only when it is what this build's encoder writes for v: a member that v
// does not have is refused, and so is a member that the encoder always
// writes and the document lacks, gives as null, gives twice or gives in
// another form.
// So the members a document must have come from the Go type and its
// encoder, in one place.
func decodeExact(raw []byte, v any) error {
	if err := price.UniqueDocument(json.NewDecoder(bytes.NewReader(raw)), 0); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("more than one document")
	}
	again, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var got, want any
	for _, x := range []struct {
		raw []byte
		to  *any
	}{{raw, &got}, {again, &want}} {
		d := json.NewDecoder(bytes.NewReader(x.raw))
		d.UseNumber()
		if err := d.Decode(x.to); err != nil {
			return err
		}
	}
	if !reflect.DeepEqual(got, want) {
		return errors.New("a member is absent, null or not in this build's form")
	}
	return nil
}

// usagePeerState turns a failed read of a paired machine into its entry's
// state and reason.
func usagePeerState(err error) (state, reason string) {
	var se *federation.StatusError
	var ae *federation.AnswerError
	var ve *federation.VersionError
	switch {
	case errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed):
		// A route this build lacks: the listener's mux answers in plain
		// text, no refusal document.
		state = UsageNotSupported
	case errors.As(err, &ve) && ve.PeerOlder():
		state = UsageNotSupported
	case errors.As(err, &ve):
		state = UsageNewer
	case errors.Is(err, errUsageUnreadable):
		state = UsageUnreadable
	case errors.Is(err, federation.ErrUsageTooLarge), errors.Is(err, federation.ErrReadingsTooLarge):
		state = UsageTooLarge
	case errors.Is(err, context.DeadlineExceeded):
		state = UsageSlow
	case errors.As(err, &se):
		switch {
		case se.Reason == federation.UsageReasonTooLarge:
			state = UsageTooLarge
		case se.Reason == federation.UsageReasonZone, se.Status == http.StatusNotFound, se.Status == http.StatusMethodNotAllowed:
			// Its zone data does not hold the zone asked, or it lacks a route
			// added since: an added route raises no wire version. A machine
			// of another version never gets here: its answer is refused
			// first.
			state = UsageNotSupported
		case se.Status >= 400 && se.Status < 500:
			state = UsageRefused
		default:
			state = UsageUnreachable
		}
	default:
		state = UsageUnreachable
	}
	return state, usageReason(err)
}

// usageReason is a failed read's reason in fixed words: the sentence of an
// answer this build cannot read or one over the bound, else the typed
// diagnosis. Never the error's text: a refusal's message or a decode error
// can carry the other machine's words.
func usageReason(err error) string {
	switch {
	case errors.Is(err, errUsageUnreadable):
		return errUsageUnreadable.Error()
	case errors.Is(err, federation.ErrUsageTooLarge):
		return federation.ErrUsageTooLarge.Error()
	case errors.Is(err, federation.ErrReadingsTooLarge):
		return federation.ErrReadingsTooLarge.Error()
	}
	return federation.Diagnose(err).String()
}

// mergeUsage merges the machines' parts into out.
func mergeUsage(out *UsageAnswer, parts []peerUsage) {
	out.NotCounted, out.Coverage, out.Machines = []NotCounted{}, UsageCoverageComplete, []UsageMachine{}
	for _, p := range parts {
		if out.Days == nil && p.answer != nil && p.answer.Days != nil {
			out.Days = &UsageDays{Since: p.answer.Days.Since, Until: p.answer.Days.Until}
		}
	}
	// Each machine's answer: a delegation is in an answer only of the history
	// that took it, and only when that answer's snapshot is not older than
	// the task.
	answered := map[string]UsageMachine{}
	for _, p := range parts {
		if p.answer != nil {
			answered[p.machine.ID] = p.machine
		}
	}
	type declaredKey struct{ source, harness string }
	type remoteKey struct{ machine, history string }
	declared := map[declaredKey]int{}
	remote := map[remoteKey]int{}
	var groups, days []groupsPart
	for _, p := range parts {
		out.Machines = append(out.Machines, p.machine)
		if p.answer == nil || p.machine.Coverage != UsageCoverageComplete {
			out.Coverage = UsageCoveragePartial
		}
		a := p.answer
		if a == nil {
			continue
		}
		out.Total.merge(a.Total)
		groups = append(groups, groupsPart{p.machine.ID, a.Groups, a.Rest, a.GroupsCut})
		if a.Days != nil {
			days = append(days, groupsPart{p.machine.ID, a.Days.Groups, a.Days.Rest, a.Days.GroupsCut})
		}
		for _, n := range a.NotCounted {
			switch {
			case n.Source != NotCountedRemoteDelegations:
				if n.Records != nil {
					declared[declaredKey{n.Source, n.Harness}] += *n.Records
				}
			case n.Count != nil:
				// Work that a machine of this read gave away and that
				// no answer of the read is known to hold: in no total.
				if listed := outside(n, answered[n.Machine]); listed > 0 {
					remote[remoteKey{n.Machine, n.History}] += listed
				}
			}
		}
		out.Declared.merge(a.Declared)
	}
	for _, k := range slices.SortedFunc(maps.Keys(declared), func(a, b declaredKey) int {
		return strings.Compare(a.harness+"\x00"+a.source, b.harness+"\x00"+b.source)
	}) {
		n := declared[k]
		out.NotCounted = append(out.NotCounted, NotCounted{Source: k.source, Harness: k.harness, Records: &n})
	}
	for _, k := range slices.SortedFunc(maps.Keys(remote), func(a, b remoteKey) int {
		return strings.Compare(a.machine+"\x00"+a.history, b.machine+"\x00"+b.history)
	}) {
		n := remote[k]
		out.NotCounted = append(out.NotCounted, NotCounted{Source: NotCountedRemoteDelegations, Machine: k.machine, History: k.history, Count: &n})
		// The machine answered, from another history than the one that
		// took these delegations.
		for i := range out.Machines {
			if m := &out.Machines[i]; m.ID == k.machine && m.State == UsageAnswered && m.History != k.history {
				m.HistoryChanged = true
			}
		}
	}
	// The groups of By and the day series merge by one function.
	mark := func(cut map[string]bool, set func(*UsageMachine)) {
		for i := range out.Machines {
			if cut[out.Machines[i].ID] {
				set(&out.Machines[i])
			}
		}
	}
	if out.Delegation != nil {
		out.Delegation = mergeDelegation(parts)
	}
	var cut map[string]bool
	if out.By != "" {
		out.Groups, out.Rest, out.GroupsCut, cut = mergeGroups(groups, out.By == UsageByDay, out.By == UsageByMachine)
		mark(cut, func(m *UsageMachine) { m.GroupsCut = true })
	}
	if out.Days != nil {
		out.Days.Groups, out.Days.Rest, out.Days.GroupsCut, cut = mergeGroups(days, true, false)
		mark(cut, func(m *UsageMachine) { m.DaysCut = true })
		// Each machine that cut says the first day it kept.
		for _, p := range days {
			if p.cut != nil {
				mark(map[string]bool{p.machine: true}, func(m *UsageMachine) { m.DaysFrom = p.cut.From })
			}
		}
	}
}

// groupsPart is one machine's part of a grouping: its groups, and its
// rest and cut when it cut them.
type groupsPart struct {
	machine string
	groups  []UsageGroup
	rest    *UsageSum
	cut     *UsageCut
}

// mergeGroups merges the machines' parts of one grouping, the groups of By or
// the day series. A group whose key is a machine's own stays that machine's;
// other groups merge by equal key. A machine's rest cannot be split, so it
// goes to the rest, and cut names the machines that cut their own groups. A
// merged group that lacks such a machine's part is marked. For days the
// machines that cut give one boundary, the latest first day that one of them
// kept (the cut's From): a day before it is not known, so its group is
// marked, and a date without a group there is not known either, which only
// the boundary can say. For other keys (a machine kept its largest groups) a
// group is marked when a machine that cut did not show it. whole says that a
// group is of one machine by its nature (by machine), so none lacks a part.
func mergeGroups(parts []groupsPart, day, whole bool) (out []UsageGroup, rest *UsageSum, cut *UsageCut, cutBy map[string]bool) {
	type groupKey struct {
		machine, key string
		all          bool
	}
	merged := map[groupKey]*UsageGroup{}
	shown := map[string]map[string]bool{}
	hidden, kept, from := 0, "", ""
	cutBy = map[string]bool{}
	for _, p := range parts {
		for _, g := range p.groups {
			k := groupKey{g.Machine, g.Key, g.AllOfMachine}
			if merged[k] == nil {
				merged[k] = &UsageGroup{Key: g.Key, Machine: g.Machine, AllOfMachine: g.AllOfMachine}
			}
			merged[k].merge(g.UsageSum)
		}
		if p.rest != nil {
			if rest == nil {
				rest = &UsageSum{}
			}
			rest.merge(*p.rest)
		}
		if c := p.cut; c != nil {
			cutBy[p.machine] = true
			hidden += c.Of - c.Shown
			kept, from = c.Kept, max(from, c.From)
			shown[p.machine] = map[string]bool{}
			for _, g := range p.groups {
				shown[p.machine][g.Key] = true
			}
		}
	}
	out = make([]UsageGroup, 0, len(merged))
	for k, g := range merged {
		if k.machine == "" && !whole {
			for _, keys := range shown {
				if day && from != "" {
					g.Lacking = g.Lacking || g.Key < from
				} else {
					g.Lacking = g.Lacking || !keys[g.Key]
				}
			}
		}
		out = append(out, *g)
	}
	if len(shown) > 0 {
		cut = &UsageCut{Shown: len(out), Of: len(out) + hidden, Reason: "machine", Kept: kept, From: from}
	}
	return out, rest, cut, cutBy
}

// outside is how many delegations of one not-counted entry no answer of the
// read is known to hold, given the entry of the machine that took them (the
// zero entry: no answer). An answer of another history holds none. An answer
// of the same history holds those whose task that machine created, by its own
// clock, not after the answer's snapshot: when the newest is later, the
// entry's one time cannot say how many are, so all of them stay listed for
// this read; a delegation with no such time is never cleared.
func outside(n NotCounted, m UsageMachine) int {
	if m.State != UsageAnswered || m.History != n.History {
		return *n.Count
	}
	if n.Newest == "" {
		return n.Untimed
	}
	newest, err1 := time.Parse(time.RFC3339Nano, n.Newest)
	asOf, err2 := time.Parse(time.RFC3339Nano, m.AsOf)
	if err1 != nil || err2 != nil || newest.After(asOf) {
		return *n.Count
	}
	return n.Untimed
}

// merge adds o's counts of stored declarations.
func (d *UsageDeclared) merge(o UsageDeclared) {
	d.Records += o.Records
	d.NotRecorded += o.NotRecorded
	d.AsObserved += o.AsObserved
	for name, n := range o.Includes {
		bump(&d.Includes, name, n)
	}
	for name, n := range o.ModelUnknown {
		bump(&d.ModelUnknown, name, n)
	}
}

// ErrUsageShape is LinkUsage's refusal of a request for a shape that this
// machine does not send, and ErrUsageTooLarge of an answer that is over
// federation.MaxUsage with no group left to cut; the route sends each with
// its stable reason.
var (
	// ErrUsageZone refuses a zone that this machine cannot cut days in.
	ErrUsageZone     = fail(InvalidArgument, "This machine does not know the time zone of the request.")
	ErrUsageShape    = fail(InvalidArgument, fmt.Sprintf("This machine answers usage in token shape %d or price shape %d.", federation.UsageShape, federation.UsagePriceShape))
	ErrUsageTooLarge = fail(Unavailable, "This machine's usage answer is larger than 256 KiB, so it is not sent.")
)

// LinkUsage is the usage route: this machine's own answer to the paired
// machine's selection, as its owner reads it, of this machine's ledger only.
// It never asks another machine, so an answer never carries another machine's
// records. It needs the view scope. The times are those the caller resolved,
// never a duration. The groups are cut until the document, as it is sent, is
// at most federation.MaxUsage bytes.
func (s *Service) LinkUsage(ctx context.Context, g MachineGrant, shape string, q UsageQuery) ([]byte, error) {
	if !g.Scopes.View {
		return nil, fail(PermissionDenied, "This machine did not grant view.")
	}
	if shape != fmt.Sprint(federation.UsageShape) && shape != fmt.Sprint(federation.UsagePriceShape) {
		return nil, ErrUsageShape
	}
	// Without a zone the days are UTC dates and the answer names no zone.
	zone := utcZone
	if q.Zone != "" {
		var err error
		if zone, err = parseZone(q.Zone); err != nil {
			return nil, ErrUsageZone
		}
	}
	sel := task.UsageSelection{}
	for _, t := range []struct {
		name string
		v    string
		to   *string
	}{{"since", q.Since, &sel.Since}, {"until", q.Until, &sel.Until}} {
		if t.v == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, t.v)
		if err != nil {
			return nil, fail(InvalidArgument, t.name+" must be an RFC 3339 time.")
		}
		*t.to = task.Stamp(at)
	}
	switch {
	case sel.Since != "" && sel.Until != "" && sel.Since >= sel.Until:
		return nil, fail(InvalidArgument, "since must be before until.")
	case q.By == UsageBySession:
		// Session keys are this machine's own (a joined session's is its
		// native key): the view grant does not show them.
		return nil, fail(InvalidArgument, "This machine gives its sessions to no other machine. Ask by machine.")
	case q.By != "" && q.By != UsageByMachine && !slices.Contains(usageBy, q.By):
		return nil, fail(InvalidArgument, "by must be day, repository, harness, model, use, task or machine.")
	case q.Limit < 0 || q.Limit > UsageGroupsMax:
		return nil, fail(InvalidArgument, "limit must be 1 to 200.")
	case q.Limit > 0 && q.By == "", q.Machine != "", q.Originator != "", q.Machines:
		return nil, fail(InvalidArgument, "The request names what this route does not take.")
	}
	if q.Days == nil && q.Delegation {
		return nil, fail(InvalidArgument, "The delegated work needs the day series.")
	}
	if q.Days != nil {
		// The day series: times as the caller resolved them, in the zone it
		// names.
		span := &task.UsageSpan{}
		for _, t := range []struct {
			v  string
			to *string
		}{{q.Days.Since, &span.Since}, {q.Days.Until, &span.Until}} {
			if t.v == "" {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, t.v)
			if err != nil {
				return nil, fail(InvalidArgument, "The range of days must be RFC 3339 times.")
			}
			*t.to = task.Stamp(at)
		}
		if q.Zone == "" || q.By == UsageByDay || !spanHolds(*span, sel) {
			return nil, fail(InvalidArgument, "The day series needs a zone, another grouping than day, and a range that holds the range of since and until.")
		}
		sel.Wider = span
	}
	if q.Delegation {
		if err := delegationBounds(sel); err != nil {
			return nil, err
		}
	}
	a, err := s.localUsage(ctx, ledgerRead{sel: sel, by: q.By, now: time.Now(), machines: true, priced: shape == fmt.Sprint(federation.UsagePriceShape), zone: zone, named: q.Zone != "", delegation: q.Delegation})
	if err != nil {
		return nil, err
	}
	return fitLinkUsage(&a, q.Limit)
}

// fitLinkUsage bounds an answer's groups for the usage route and gives the
// document to send: the query's limit, then the same halving as the local
// API's until the whole document is at most federation.MaxUsage bytes. An
// answer that is over the bound with no group left is refused.
func fitLinkUsage(a *UsageAnswer, limit int) ([]byte, error) {
	var body []byte
	size := func(a UsageAnswer) int {
		body = linkUsageBody(a)
		if body == nil {
			return federation.MaxUsage + 1
		}
		return len(body)
	}
	boundGroups(a, limit, federation.MaxUsage, size)
	if size(*a) > federation.MaxUsage {
		return nil, ErrUsageTooLarge
	}
	return body, nil
}

// linkUsageBody is the usage route's document as it is sent; nil when it
// cannot be encoded.
func linkUsageBody(a UsageAnswer) []byte {
	answer, err := json.Marshal(a)
	if err != nil {
		return nil
	}
	body, err := json.Marshal(federation.Usage{Shape: usageShape(a), Answer: answer})
	if err != nil {
		return nil
	}
	return body
}
