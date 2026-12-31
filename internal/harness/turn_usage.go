package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Token usage of an executor turn. "Usage"
// here is tokens spent; the quota windows of usage.go stay apart. A plugin
// owns two things for its adapter: a projection, the few paths of the
// prompt result that the host may journal, and a decoder that turns the
// kept values into the one neutral record, TurnUsage. Both come from one
// table (UsageShape), so they cannot drift.

// A UsageProjector is a hosted plugin whose adapter reports token usage in
// its prompt result.
type UsageProjector interface {
	Plugin
	// UsageProjection is the projection for the adapter that a host started
	// now runs. The daemon puts it in the host's spec.
	UsageProjection() UsageProjection
	// UsageReports declares what the current adapter's usage holds, as
	// data: a read says "not given" from it, never from a guess.
	UsageReports() UsageDeclaration
	// DecodeTurnUsage reads the values a host kept under a projection of
	// this plugin, old or current. It has no error: what it cannot read is
	// unreadable in the record, never 0.
	DecodeTurnUsage(env TurnEnvelope, kept []UsageValue) TurnUsage
}

// UsageProjector returns the plugin of that name that projects and decodes
// its adapter's token usage.
func (r *Registry) UsageProjector(name string) (UsageProjector, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(UsageProjector)
	return p, ok
}

// Projection bounds.
const (
	MaxUsagePaths  = 64
	MaxUsageDepth  = 6
	MaxUsageString = 128 // bytes of a value at a string slot
	MaxUsageModels = 16
)

// Slot types of a projection path.
const (
	SlotNumber = "number"
	SlotString = "string"
)

// UsageProjection names the values of a prompt result that a host keeps.
type UsageProjection struct {
	// ID names the projection; the decoder is chosen by it.
	ID    string      `json:"id"`
	Paths []UsagePath `json:"paths"`
}

// UsagePath is one kept slot: object keys joined by ".", where "*" stands
// for every index of an array (never an object key), and the type of the
// value kept there.
type UsagePath struct {
	Path string `json:"path"`
	Type string `json:"type"`
}

var (
	projectionID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	pathSegment  = regexp.MustCompile(`^(\*|[A-Za-z0-9_]{1,64})$`)
)

// Validate checks the projection's bounds and syntax. A path may not be a
// prefix of another: a slot is a leaf.
func (p UsageProjection) Validate() error {
	if !projectionID.MatchString(p.ID) {
		return fmt.Errorf("usage projection id %q is not a lowercase name", p.ID)
	}
	if len(p.Paths) == 0 || len(p.Paths) > MaxUsagePaths {
		return fmt.Errorf("usage projection %s has %d paths; it needs 1 to %d", p.ID, len(p.Paths), MaxUsagePaths)
	}
	for i, path := range p.Paths {
		if path.Type != SlotNumber && path.Type != SlotString {
			return fmt.Errorf("usage projection %s: path %q has type %q", p.ID, path.Path, path.Type)
		}
		segs := strings.Split(path.Path, ".")
		if len(segs) > MaxUsageDepth {
			return fmt.Errorf("usage projection %s: path %q is deeper than %d", p.ID, path.Path, MaxUsageDepth)
		}
		for _, s := range segs {
			if !pathSegment.MatchString(s) {
				return fmt.Errorf("usage projection %s: path %q has an invalid segment", p.ID, path.Path)
			}
		}
		for j, other := range p.Paths {
			if i != j && (other.Path == path.Path || strings.HasPrefix(other.Path, path.Path+".")) {
				return fmt.Errorf("usage projection %s: path %q is listed twice or is a prefix of %q", p.ID, path.Path, other.Path)
			}
		}
	}
	return nil
}

// UsageValue is one value a host kept: the projection path it matched, the
// array indexes that took the place of its "*" segments, and the number or
// the string. A string is untrusted display text of the adapter.
type UsageValue struct {
	Path   string       `json:"p"`
	At     []int        `json:"i,omitempty"`
	Number *json.Number `json:"n,omitempty"`
	String *string      `json:"s,omitempty"`
}

// usageNode is one step of a projection's paths: the next steps by object
// key (or "*" for an array's indexes), or a slot.
type usageNode struct {
	next map[string]*usageNode
	slot *UsagePath
}

// Keep reads a prompt result and returns the values at the projection's
// slots, ordered by index and path: a number at a number slot, a string of
// at most MaxUsageString bytes at a string slot. Every other member is
// dropped and counted; it is never returned. Past limit values the result
// is cut: no value is returned.
func (p UsageProjection) Keep(result json.RawMessage, limit int) (values []UsageValue, dropped int, cut bool) {
	root := &usageNode{next: map[string]*usageNode{}}
	for i := range p.Paths {
		n := root
		for _, seg := range strings.Split(p.Paths[i].Path, ".") {
			if n.next[seg] == nil {
				n.next[seg] = &usageNode{next: map[string]*usageNode{}}
			}
			n = n.next[seg]
		}
		n.slot = &p.Paths[i]
	}
	dec := json.NewDecoder(bytes.NewReader(result))
	dec.UseNumber()
	var doc any
	if dec.Decode(&doc) != nil {
		return nil, 1, false
	}
	var walk func(n *usageNode, v any, at []int)
	walk = func(n *usageNode, v any, at []int) {
		if cut {
			return
		}
		if n.slot != nil {
			out := UsageValue{Path: n.slot.Path, At: append([]int(nil), at...)}
			switch x := v.(type) {
			case json.Number:
				if n.slot.Type != SlotNumber || len(x) > 32 {
					dropped++
					return
				}
				out.Number = &x
			case string:
				if n.slot.Type != SlotString || len(x) > MaxUsageString {
					dropped++
					return
				}
				out.String = &x
			default:
				dropped++
				return
			}
			if values = append(values, out); len(values) > limit {
				cut = true
			}
			return
		}
		switch x := v.(type) {
		case map[string]any:
			for key, member := range x {
				// "*" stands for an array index, never for a key.
				if next := n.next[key]; next != nil && key != "*" {
					walk(next, member, at)
				} else {
					dropped++
				}
			}
		case []any:
			next := n.next["*"]
			if next == nil {
				dropped += len(x)
				return
			}
			for i, member := range x {
				walk(next, member, append(at, i))
			}
		default:
			dropped++
		}
	}
	walk(root, doc, nil)
	if cut {
		return nil, dropped, true
	}
	// A map's order is not the document's: the same result gives the same
	// values in the same order.
	slices.SortFunc(values, func(a, b UsageValue) int {
		if c := slices.Compare(a.At, b.At); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	return values, dropped, false
}

// TurnEnvelope is what the host itself states about a turn's end: which
// adapter answered, under which projection its values were kept, the model
// in effect ("" when the host knew none) and whether this is the first end
// after a session load or resume.
type TurnEnvelope struct {
	Adapter        string
	AdapterVersion string
	Projection     string
	Model          string
	AfterStart     string
}

// Starts a turn end can follow first (TurnEnvelope.AfterStart).
const (
	AfterLoad   = "load"
	AfterResume = "resume"
)

// States of one token kind. Only TokensReported has a number.
const (
	TokensReported   = "reported"
	TokensNotGiven   = "not_given"  // this source never gives the kind
	TokensUnreadable = "unreadable" // wrong type, negative, or not kept
)

// TokenCount is one kind's count with its state.
type TokenCount struct {
	State string
	Value int64
}

// Sources of a turn's rows, and where a row's model name came from.
const (
	SourceModelUsage = "model_usage"
	SourceUsage      = "usage"

	// Where a row's model came from. ModelFromUnknown is the one form of
	// "the model was not captured": the row's Model is "" then, and only
	// then. The decoder and the ledger share it (TurnUsage.Check).
	ModelFromAdapter = "adapter"
	ModelFromTurnEnd = "turn_end"
	ModelFromUnknown = "unknown"

	PartialSubagents = "subagents"
	// PartialNestedCalls: the item's requests used model calls that the
	// provider ran inside a request and reported apart from its usage,
	// so their tokens are in no item.
	PartialNestedCalls  = "nested_calls"
	CaveatZeroOrMissing = "zero_or_missing"
)

// Uses: how tokens were consumed.
const (
	// UseTurn is a turn's own work: an executor turn as its prompt result
	// counts it (UsageDeclaration.Includes says what that holds), or a
	// reported session's main loop.
	UseTurn = "turn"
	// UseSubagent is a subagent's work that a session reported as its own
	// item.
	UseSubagent = "subagent"
	// UseCompaction is a compaction of a session's conversation.
	UseCompaction = "compaction"
	// UseFollowUp is a turn that a notification started. Only an explicit,
	// trusted discriminator gives it, never text, timing or a missing
	// prompt; without one the turn is UseTurn.
	UseFollowUp = "follow_up"
)

// validPartial reports whether p is "" or a Partial* name.
func validPartial(p string) bool {
	return p == "" || p == PartialSubagents || p == PartialNestedCalls
}

// ValidUse reports whether use is a name of the vocabulary.
func ValidUse(use string) bool {
	switch use {
	case UseTurn, UseSubagent, UseCompaction, UseFollowUp:
		return true
	}
	return false
}

// ModelUsage is one token row: the tokens, with the model that spent them,
// the use that consumed them, or both. A row needs one of the two at
// least. Input excludes the cache counts; Reasoning is part of Output.
type ModelUsage struct {
	Model      string
	ModelFrom  string
	Use        string
	Input      TokenCount
	Output     TokenCount
	CacheRead  TokenCount
	CacheWrite TokenCount
	Reasoning  TokenCount
}

// Kinds lists the five counts in their fixed order: input, output, cache
// read, cache write, reasoning.
func (m ModelUsage) Kinds() [5]TokenCount {
	return [5]TokenCount{m.Input, m.Output, m.CacheRead, m.CacheWrite, m.Reasoning}
}

// TurnUsage is the neutral record of a turn's token usage. Its rows are
// increments of this turn; there is no stored total.
type TurnUsage struct {
	// Decoder names the decoder that read the values; "" when none did.
	Decoder string
	// Reason says why a decoder read nothing (a Reason* name); "" when it
	// read the values.
	Reason  string
	Source  string
	Partial string
	Caveat  string
	Models  []ModelUsage
}

// Why a turn's kept values give no usable record. The ledger stores the
// reason with the unreadable turn.
const (
	ReasonUnknownProjection = "unknown_projection" // no decoder knows the projection id
	ReasonAdapterMismatch   = "adapter_mismatch"   // the adapter is not one the projection's decoder reads
	// ReasonNoDecoder: the provider had no decoder in the daemon that
	// imported the turn. Every provider now has a reader, so only a stored
	// record from before has it.
	ReasonNoDecoder   = "no_decoder"
	ReasonNoRows      = "no_rows"
	ReasonTooManyRows = "too_many_rows"
	ReasonRepeatedRow = "repeated_row" // two rows with the same model and use
	ReasonInvalidRow  = "invalid_row"  // a row outside the record's rules
	ReasonNoNumber    = "no_number"    // no kind of any row was reported
	// ReasonScopeUnknown: the adapter reported counts whose scope (this
	// turn, or the session so far) its contract does not state. They are
	// not counted as the turn's spending.
	ReasonScopeUnknown = "scope_unknown"
	// ReasonUnattributed: a row has tokens and neither a model nor a use.
	// Its tokens are an unattributed remainder: kept as such where the
	// ledger keeps one (a reported item), never added to a total as if
	// attributed.
	ReasonUnattributed = "unattributed"
)

// Check is the one validation of a record, which a decoder's caller and the
// ledger both use: a record that passes it is one the ledger stores, so no
// decoded turn can stop an import. It returns "" for a usable record, else
// the reason (a Reason* name). The rules:
//   - 1 to MaxUsageModels rows, no two with the same model and use;
//   - a row has a model, a use or both; a use is a name of the vocabulary;
//     a row with neither is unattributed (ReasonUnattributed), when the
//     record has no other fault;
//   - Model is "" exactly when ModelFrom is ModelFromUnknown, else it has at
//     most MaxUsageString bytes and comes from the adapter or the turn end;
//   - a kind holds a number, 0 or more, only when it is reported;
//   - one kind at least is reported.
func (u TurnUsage) Check() string {
	switch {
	case u.Reason != "":
		return u.Reason
	case len(u.Models) == 0:
		return ReasonNoRows
	case len(u.Models) > MaxUsageModels:
		return ReasonTooManyRows
	case u.Source != SourceModelUsage && u.Source != SourceUsage,
		!validPartial(u.Partial), u.Caveat != "" && u.Caveat != CaveatZeroOrMissing:
		return ReasonInvalidRow
	}
	seen, reported, unattributed := map[string]bool{}, false, false
	for _, m := range u.Models {
		named := m.ModelFrom == ModelFromAdapter || m.ModelFrom == ModelFromTurnEnd
		unattributed = unattributed || (m.Model == "" && m.ModelFrom == ModelFromUnknown && m.Use == "")
		switch {
		case m.Model == "" && m.ModelFrom != ModelFromUnknown,
			m.Model != "" && (!named || len(m.Model) > MaxUsageString),
			m.Use != "" && !ValidUse(m.Use):
			return ReasonInvalidRow
		}
		for _, k := range m.Kinds() {
			switch k.State {
			case TokensReported:
				reported = true
				if k.Value < 0 {
					return ReasonInvalidRow
				}
			case TokensNotGiven, TokensUnreadable:
				if k.Value != 0 {
					return ReasonInvalidRow
				}
			default:
				return ReasonInvalidRow
			}
		}
		key := m.Use + "\x00" + m.Model
		if seen[key] {
			return ReasonRepeatedRow
		}
		seen[key] = true
	}
	if !reported {
		return ReasonNoNumber
	}
	if unattributed {
		return ReasonUnattributed
	}
	return ""
}

// Usable reports whether the record passes Check.
func (u TurnUsage) Usable() bool { return u.Check() == "" }

// Token kind names, in the fixed order of ModelUsage.Kinds.
var TokenKinds = [5]string{"input", "output", "cache_read", "cache_write", "reasoning"}

// UsageDeclaration is what a harness's executor turns can report.
type UsageDeclaration struct {
	// Adapters and Projection are the pair a host started now runs under:
	// the adapter names whose results the current projection's decoder
	// reads.
	Adapters   []string `json:"adapters"`
	Projection string   `json:"projection"`
	// Kinds are the token kinds a turn's rows give (TokenKinds names);
	// every other kind is not given.
	Kinds []string `json:"kinds"`
	// PerModel says that the adapter names the model of a turn's rows (a
	// row per model, or one count with its model beside it); without it
	// the model is the one in effect at the turn's end.
	PerModel bool `json:"perModel"`
	// Includes names what a turn's rows hold beyond the main loop's own
	// calls (Includes* names); empty for the main loop or root thread only.
	Includes []string `json:"includes,omitempty"`
	// Fallback says that a turn without a model row can still be read
	// from a count without a model.
	Fallback bool `json:"fallback"`
	// NotCounted names the spend that no turn end of this harness holds
	// (NotCounted* names). A read lists it; it is unknown, never 0.
	NotCounted []string `json:"notCounted,omitempty"`
	// ModelUnknown says, by use (Use* names), why a row of that use can
	// have no model (ModelFromUnknown): plain sentences of the source's
	// property, for a read to show beside those rows. A use it does not
	// name has no such reason.
	ModelUnknown map[string]string `json:"modelUnknown,omitempty"`
	// AsObserved says that a reported item is an observation of an
	// integration (a hook run), not of an upstream event. A UsageReporter
	// declaration sets it.
	AsObserved bool `json:"asObserved,omitempty"`
}

// What a turn's rows hold beyond the main loop (UsageDeclaration.Includes).
const (
	// IncludesSubagents: the subagent calls that ended inside the turn.
	IncludesSubagents = "subagents"
	// IncludesSideCalls: the harness's side calls (a session title).
	IncludesSideCalls = "side_calls"
)

// Spend that a harness's turn ends do not hold (UsageDeclaration.NotCounted).
const (
	// NotCountedAfterTurn: work the harness does by itself after a turn's
	// result (a follow-up it starts, a subagent call that ends later).
	NotCountedAfterTurn = "after_turn"
	// NotCountedChildThreads: the harness's own child threads.
	NotCountedChildThreads = "child_threads"
	// NotCountedSideCalls: the harness's side calls (a session title)
	// that no item holds.
	NotCountedSideCalls = "side_calls"
	// NotCountedCompactions: the requests that compact a conversation,
	// where the harness reports them to no item.
	NotCountedCompactions = "compactions"
	// NotCountedNestedCalls: model calls that the provider runs inside a
	// request and reports apart from its usage; an item whose requests
	// used one is marked PartialNestedCalls.
	NotCountedNestedCalls = "nested_calls"
	// NotCountedCacheWritePremium: the source reports no cache write and
	// counts the written tokens as input, so they are priced as input. A
	// provider that prices cache writes higher (Anthropic) is undercounted
	// by the difference; one with no write price (Google) is not. The
	// split is unknown, so a read names it and guesses none.
	NotCountedCacheWritePremium = "cache_write_premium"
)

// UsageKinds says where a source holds each kind: a path, or "" for a kind
// the source never gives.
type UsageKinds struct {
	Input, Output, CacheRead, CacheWrite, Reasoning string
}

func (k UsageKinds) paths() [5]string {
	return [5]string{k.Input, k.Output, k.CacheRead, k.CacheWrite, k.Reasoning}
}

// UsageShape is the table of one adapter's prompt result: its projection
// and its decoder in one. A new adapter version that moves a field gets a
// new shape with a new ID; the old one stays for journals written under it.
type UsageShape struct {
	// ID is the projection id and the decoder id.
	ID string
	// Adapters are the names (the adapter's own, from its initialize
	// answer) of the adapters whose result has this shape. Values kept
	// under ID from an adapter of another name are not read. A version is
	// not part of the pair: the ID names the shape, an adapter update that
	// keeps the shape keeps the ID, and one that changes it gets a new
	// shape after its recorded fixture failed the conformance table.
	Adapters []string
	// Model and Rows describe the per-model list: the path of a row's
	// model name and of its kinds, each with one "*" for the row. Rows win
	// over Flat when the adapter sent one row at least.
	Model string
	Rows  UsageKinds
	// Flat is the result's single count, used when no row was sent. A
	// zero Flat has none. FlatModel is the path of the model name beside
	// that count, for a source whose usage object carries its model as
	// one string; without it, or when it was not kept, the count is under
	// the model of the envelope.
	Flat      UsageKinds
	FlatModel string
	// Includes names what the rows hold beyond the main loop's calls.
	Includes []string
	// NotCounted names the spend that no turn end holds.
	NotCounted []string
	// FlatPartial is the Partial of a Flat reading ("" when it is whole).
	FlatPartial string
	// AfterStartPartial is the Partial of the first turn end after a load
	// or resume ("" when the adapter's first reading is whole).
	AfterStartPartial string
	// ZeroMayBeMissing says that the adapter sends a counter it did not
	// get as 0: a reported 0 carries the caveat.
	ZeroMayBeMissing bool
}

// Projection is the shape's kept paths.
func (s UsageShape) Projection() UsageProjection {
	p := UsageProjection{ID: s.ID}
	add := func(path, typ string) {
		if path != "" {
			p.Paths = append(p.Paths, UsagePath{Path: path, Type: typ})
		}
	}
	add(s.Model, SlotString)
	add(s.FlatModel, SlotString)
	for _, path := range s.Rows.paths() {
		add(path, SlotNumber)
	}
	for _, path := range s.Flat.paths() {
		add(path, SlotNumber)
	}
	return p
}

// Decode reads kept values under this shape. A kind whose value was not
// kept, is not a whole number or is negative is unreadable.
func (s UsageShape) Decode(env TurnEnvelope, kept []UsageValue) TurnUsage {
	out := TurnUsage{Decoder: s.ID}
	byPath := map[string]*UsageValue{}
	rows := map[int]bool{}
	for i := range kept {
		v := &kept[i]
		byPath[valueKey(v.Path, v.At)] = v
		if s.Model != "" && len(v.At) == 1 && (v.Path == s.Model || contains(s.Rows.paths(), v.Path)) {
			rows[v.At[0]] = true
		}
	}
	zero := false
	read := func(paths UsageKinds, at []int) (m ModelUsage) {
		m.Use = UseTurn // every row of a prompt result is the turn's
		counts := [5]*TokenCount{&m.Input, &m.Output, &m.CacheRead, &m.CacheWrite, &m.Reasoning}
		for i, path := range paths.paths() {
			switch v := byPath[valueKey(path, at)]; {
			case path == "":
				counts[i].State = TokensNotGiven
			case v == nil || v.Number == nil:
				counts[i].State = TokensUnreadable
			default:
				n, err := strconv.ParseInt(v.Number.String(), 10, 64)
				if err != nil || n < 0 {
					counts[i].State = TokensUnreadable
					continue
				}
				*counts[i] = TokenCount{State: TokensReported, Value: n}
				zero = zero || n == 0
			}
		}
		return m
	}
	switch {
	case len(rows) > 0:
		out.Source = SourceModelUsage
		for _, i := range slices.Sorted(maps.Keys(rows)) {
			// A row whose model was not kept (missing, empty, not a string,
			// over the slot's bound) keeps its tokens under its use, with
			// the model unknown. The envelope's model is not taken: it is
			// the fallback of the count without a model only.
			m := read(s.Rows, []int{i})
			m.ModelFrom = ModelFromUnknown
			if v := byPath[valueKey(s.Model, []int{i})]; v != nil && v.String != nil && *v.String != "" {
				m.Model, m.ModelFrom = *v.String, ModelFromAdapter
			}
			out.Models = append(out.Models, m)
		}
	case s.Flat != UsageKinds{}:
		// One source per turn: the flat count is read only without rows.
		out.Source = SourceUsage
		m := read(s.Flat, nil)
		m.Model, m.ModelFrom = env.Model, ModelFromTurnEnd
		if v := byPath[valueKey(s.FlatModel, nil)]; s.FlatModel != "" && v != nil && v.String != nil && *v.String != "" {
			m.Model, m.ModelFrom = *v.String, ModelFromAdapter
		} else if m.Model == "" {
			m.ModelFrom = ModelFromUnknown
		}
		out.Models, out.Partial = []ModelUsage{m}, s.FlatPartial
	}
	if env.AfterStart != "" && out.Partial == "" {
		out.Partial = s.AfterStartPartial
	}
	if zero && s.ZeroMayBeMissing {
		out.Caveat = CaveatZeroOrMissing
	}
	return out
}

func valueKey(path string, at []int) string {
	return fmt.Sprint(path, at)
}

func contains(list [5]string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// UsageShapes are a plugin's shapes, oldest first. The last is the one of
// the adapter that a host started now runs; the earlier ones read journals
// written under them.
type UsageShapes []UsageShape

// Projection is the current shape's projection.
func (s UsageShapes) Projection() UsageProjection { return s[len(s)-1].Projection() }

// Declaration is what the current shape reports.
func (s UsageShapes) Declaration() UsageDeclaration {
	shape := s[len(s)-1]
	paths, d := shape.Rows.paths(), UsageDeclaration{Adapters: shape.Adapters, Projection: shape.ID, PerModel: shape.Model != "" || shape.FlatModel != "", Includes: shape.Includes, Fallback: shape.Flat != UsageKinds{}, NotCounted: shape.NotCounted}
	if shape.Model == "" {
		paths = shape.Flat.paths()
	}
	for i, path := range paths {
		if path != "" {
			d.Kinds = append(d.Kinds, TokenKinds[i])
		}
	}
	return d
}

// Decode reads kept values under the shape that the envelope's adapter and
// projection select. A projection that no shape knows, or an adapter that
// the projection's shape does not name, gives a record without a decoder
// and with the reason: nothing is guessed from matching paths.
func (s UsageShapes) Decode(env TurnEnvelope, kept []UsageValue) TurnUsage {
	for _, shape := range s {
		if shape.ID != env.Projection {
			continue
		}
		if !slices.Contains(shape.Adapters, env.Adapter) {
			return TurnUsage{Reason: ReasonAdapterMismatch}
		}
		return shape.Decode(env, kept)
	}
	return TurnUsage{Reason: ReasonUnknownProjection}
}
