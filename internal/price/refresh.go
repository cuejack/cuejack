package price

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/safehttp"
)

// Options supplies controlled I/O and time to synthetic tests. The production
// zero value uses the fixed public source and the wall clock.
type Options struct {
	Fetch func(context.Context) (safehttp.Response, error)
	Now   func() time.Time
}
type cache struct {
	Models    map[string][]Entry `json:"models"`
	CheckedAt string             `json:"checkedAt,omitempty"`
	State     string             `json:"state"`
	// Table is the embedded table version of the last saved check. A
	// release that changes it makes the next start check at once.
	Table string `json:"table,omitempty"`
}

// Floor is how long an asked refresh answers the last attempt instead of
// fetching again.
const Floor = 10 * time.Minute

// An early check that answers and still quotes no price for a model makes
// the next early check for that model wait: an hour, then twice as long each
// time, up to the daily check. A model that the source never quotes so ends
// at the daily check alone.
const (
	earlyWait = time.Hour
	daily     = 24 * time.Hour
)

// maxWanted bounds the unpriced models that early checks remember; the daily
// check still covers the others.
const maxWanted = 256

// maxUnread bounds the model names of Result.Unread.
const maxUnread = 20

// Result is one refresh attempt, in the words an owner reads.
type Result struct {
	// At is when the attempt ended.
	At string `json:"at"`
	// State is checked, partial or failed.
	State     string `json:"state"`
	CheckedAt string `json:"checkedAt,omitempty"`
	// Admitted are models that got their first price; Changed are models
	// whose rates changed. Both are sorted.
	Admitted []string `json:"admitted,omitempty"`
	Changed  []string `json:"changed,omitempty"`
	// Unread are the models that made the check partial: the answer has a
	// quote that could not be used. Sorted, at most maxUnread names;
	// UnreadCount counts them all.
	Unread      []string `json:"unread,omitempty"`
	UnreadCount int      `json:"unreadCount,omitempty"`
	// Reason says why a failed attempt failed. It is a fixed text, never
	// upstream error text.
	Reason string `json:"reason,omitempty"`
	// Repeat says that this answer is the last attempt's, not a new fetch.
	Repeat bool `json:"repeat,omitempty"`
}

// Refusals of an asked refresh.
var (
	ErrDisabled    = errors.New("price refresh was off when the daemon started (admin settings --price-refresh); restart the daemon after you turn it on")
	ErrUnavailable = errors.New("the saved prices file cannot be read, so no refresh runs; it is kept for inspection")
)

// Manager has one writer (Run) and immutable per-read snapshots.
type Manager struct {
	path    string
	options Options
	saved   cache
	current atomic.Pointer[Snapshot]
	// asks carries asked refreshes into Run, which does one at a time.
	asks chan chan Result
	// last is the last attempt and lastDone its end on mono, the
	// monotonic clock that times Floor; only Run reads and writes them.
	// At is for display only: a wall clock change cannot move the floor.
	last     *Result
	lastDone time.Time
	mono     func() time.Time
	// wanted are the unpriced models that Want saw since Run last took
	// them; wake tells Run that there are some.
	mu     sync.Mutex
	wanted map[string]bool
	wake   chan struct{}
	// waits is how long after the last attempt an unpriced model may ask
	// for the next one. Only Run reads and writes it.
	waits map[string]time.Duration
}

func New(dir string, enabled bool, opt Options) *Manager {
	m := &Manager{path: filepath.Join(dir, "prices-fetched.json"), options: opt, saved: cache{Models: map[string][]Entry{}, State: "embedded"}, asks: make(chan chan Result), mono: time.Now,
		wanted: map[string]bool{}, wake: make(chan struct{}, 1), waits: map[string]time.Duration{}}
	b, err := readCache(m.path)
	if err == nil {
		if err = decode(b, &m.saved); err == nil {
			err = validateCache(m.saved)
		}
	}
	if err != nil && !os.IsNotExist(err) {
		m.current.Store(snapshot(nil, Info{State: "unavailable"}))
		return m
	}
	state := m.saved.State
	if !enabled {
		state = "disabled"
	}
	m.current.Store(snapshot(m.saved.Models, Info{State: state, CheckedAt: m.saved.CheckedAt}))
	return m
}
func readCache(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("price cache is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err = f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("price cache is not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxCache+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxCache {
		return nil, errors.New("price cache exceeds limit")
	}
	return b, nil
}
func validateCache(c cache) error {
	if c.Models == nil {
		return errors.New("missing price history")
	}
	if c.State != "embedded" && c.State != "checked" && c.State != "partial" && c.State != "failed" {
		return errors.New("invalid cache state")
	}
	if len(c.CheckedAt) > 64 || len(c.Table) > 128 {
		return errors.New("invalid check time")
	}
	if c.CheckedAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, c.CheckedAt); err != nil {
			return err
		}
	}
	for id, list := range c.Models {
		if len(list) == 0 {
			return errors.New("empty price history")
		}
		allowed, reviewed := floor.Models[id]
		provider := list[0].Provider
		if reviewed {
			provider = allowed[0].Provider
		}
		if _, ok := floor.Providers[provider]; !ok {
			return errors.New("unreviewed provider")
		}
		var preset *Entry
		for i, e := range list {
			if e.Provider != provider || e.Source != Source || e.Unknown || e.Basis != Observed && e.Basis != Admitted && e.Basis != Preset {
				return errors.New("invalid observation")
			}
			if e.Basis == Preset {
				// One release preset per admitted model.
				if preset != nil || e.RefreshUntil != "" {
					return errors.New("invalid release preset")
				}
				preset = &list[i]
			}
			if !reviewed {
				// Only admission creates history for a model without a review.
				if e.Basis == Observed || e.RefreshUntil != "" {
					return errors.New("invalid observation")
				}
				continue
			}
			// Admitted entries can predate a later review of their model; they
			// stay valid and the review's entries win from their own instants.
			base := allowed[0]
			if e.Basis == Observed && instant(e.From).Before(instant(base.From)) || base.RefreshUntil != "" && !instant(e.From).Before(instant(base.RefreshUntil)) {
				return errors.New("invalid observation")
			}
		}
		if preset != nil {
			for _, e := range list {
				if e.Basis != Preset && !instant(preset.From).Before(instant(e.From)) {
					return errors.New("release preset after an observation")
				}
			}
		}
	}
	return validate(c.Models)
}
func (m *Manager) Snapshot() *Snapshot { return m.current.Load() }
func (m *Manager) now() time.Time {
	if m.options.Now != nil {
		return m.options.Now().UTC()
	}
	return time.Now().UTC()
}
func fetch(ctx context.Context) (safehttp.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Source, nil)
	if err != nil {
		return safehttp.Response{}, err
	}
	req.Header.Set("User-Agent", "Cuejack")
	return (safehttp.Client{}).Do(req, 30*time.Second, 16<<20)
}

// Run refreshes outside reads: once a day, on an owner's ask, and early when
// usage names a model without a price (Want). Shutdown cancels a fetch and
// joins this call. Restarts make no exact scheduling promise. One check runs
// at a time.
func (m *Manager) Run(ctx context.Context) {
	if !m.refreshes() {
		return
	}
	// next is when timer fires, on mono.
	first := m.firstDelay()
	timer, next := time.NewTimer(first), m.mono().Add(first)
	defer timer.Stop()
	schedule := func(d time.Duration) {
		timer.Reset(d)
		next = m.mono().Add(d)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			m.attempt(ctx)
			schedule(daily)
		case <-m.wake:
			if d, ok := m.early(); ok && m.mono().Add(d).Before(next) {
				schedule(d)
			}
		case reply := <-m.asks:
			if m.last != nil && m.mono().Sub(m.lastDone) < Floor {
				r := *m.last
				r.Repeat = true
				reply <- r
				continue
			}
			reply <- m.attempt(ctx)
			// A check now makes the next daily one due a day later.
			schedule(daily)
		}
	}
}

// refreshes says whether this manager runs checks at all.
func (m *Manager) refreshes() bool {
	state := m.Snapshot().Info().State
	return state != "disabled" && state != "unavailable"
}

// Want names models that usage has. For those without any price it asks Run
// for an early check. It never waits: a read and a record call it.
func (m *Manager) Want(models ...string) {
	if !m.refreshes() {
		return
	}
	s := m.Snapshot()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range models {
		if id != "" && len(id) <= maxID && !s.has(id) && len(m.wanted) < maxWanted {
			m.wanted[id] = true
		}
	}
	if len(m.wanted) > 0 {
		select {
		case m.wake <- struct{}{}:
		default:
		}
	}
}

// early takes the wanted models and says how long to wait for the check that
// they ask for: Floor after the last attempt for a model that no check has
// missed yet, else that model's own wait.
func (m *Manager) early() (time.Duration, bool) {
	m.mu.Lock()
	wanted := m.wanted
	m.wanted = map[string]bool{}
	m.mu.Unlock()
	s := m.Snapshot()
	soonest, ok := time.Duration(0), false
	for id := range wanted {
		wait, known := m.waits[id]
		if s.has(id) || !known && len(m.waits) >= maxWanted {
			continue
		}
		m.waits[id] = wait
		if !ok || wait < soonest {
			soonest, ok = wait, true
		}
	}
	if m.last == nil {
		return 0, ok
	}
	return max(0, max(soonest, Floor)-m.mono().Sub(m.lastDone)), ok
}

// settle updates the waits after an attempt. Only an answer without the model
// doubles its wait: a failed check says nothing about the model.
func (m *Manager) settle(answered bool) {
	s := m.Snapshot()
	for id, wait := range m.waits {
		switch {
		case s.has(id):
			delete(m.waits, id)
		case answered:
			m.waits[id] = min(max(2*wait, earlyWait), daily)
		default:
			m.waits[id] = max(wait, earlyWait)
		}
	}
}

// firstDelay is the wait before the first check of a run: none without a
// saved check or after a new table version, else a day after the saved
// check. A saved check ahead of the clock fails and waits a day.
func (m *Manager) firstDelay() time.Duration {
	checked := instant(m.saved.CheckedAt)
	switch {
	case checked.IsZero():
		return 0
	case checked.After(m.now()):
		m.failed()
		return daily
	case m.saved.Table != floor.Version:
		return 0
	}
	return max(time.Duration(0), daily-m.now().Sub(checked))
}

// Refresh asks Run for a refresh now and waits for its result. A repeat
// within Floor of the last attempt answers that attempt.
func (m *Manager) Refresh(ctx context.Context) (Result, error) {
	switch m.Snapshot().Info().State {
	case "disabled":
		return Result{}, ErrDisabled
	case "unavailable":
		return Result{}, ErrUnavailable
	}
	reply := make(chan Result, 1)
	select {
	case m.asks <- reply:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	select {
	case r := <-reply:
		return r, nil
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

// attempt runs one refresh and records it as the last attempt.
func (m *Manager) attempt(ctx context.Context) Result {
	r := m.refresh(ctx)
	r.At = m.now().Format(time.RFC3339Nano)
	if r.State == "failed" {
		m.failed()
		r.CheckedAt = m.saved.CheckedAt
	}
	m.last, m.lastDone = &r, m.mono()
	m.settle(r.State != "failed")
	return r
}
func (m *Manager) failed() {
	info := m.Snapshot().Info()
	info.State = "failed"
	m.current.Store(snapshot(m.saved.Models, info))
}

// fail is a failed attempt with a fixed reason.
func fail(reason string) Result { return Result{State: "failed", Reason: reason} }

func (m *Manager) refresh(ctx context.Context) Result {
	do := m.options.Fetch
	if do == nil {
		do = fetch
	}
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := do(bounded)
	switch {
	case ctx.Err() != nil:
		return fail("the daemon stopped during the fetch")
	case err != nil && bounded.Err() != nil:
		return fail("models.dev did not answer within 30 s")
	case err != nil:
		return fail("the fetch from models.dev failed")
	case resp.Status != http.StatusOK:
		return fail(fmt.Sprintf("models.dev answered HTTP %d", resp.Status))
	case len(resp.Body) > 16<<20:
		return fail("the models.dev answer exceeds 16 MiB")
	}
	now := m.now()
	entries, unreadIDs, err := observations(resp.Body, now, m.saved.Models)
	if err != nil {
		return fail("the models.dev answer has no usable prices or an unexpected shape")
	}
	// Observations and all-model checks must advance the saved clock.
	clock := fail("this machine's clock is not after the last saved check")
	if !instant(m.saved.CheckedAt).Before(now) {
		return clock
	}
	for _, list := range m.saved.Models {
		for _, e := range list {
			// A release preset can lie ahead of the clock.
			if e.Basis != Preset && !instant(e.From).Before(now) {
				return clock
			}
		}
	}
	next := cache{Models: map[string][]Entry{}, CheckedAt: m.saved.CheckedAt, State: "checked", Table: floor.Version}
	for id, list := range m.saved.Models {
		next.Models[id] = append([]Entry(nil), list...)
	}
	out := Result{}
	previous := m.Snapshot()
	for id, e := range entries {
		list := previous.models[id]
		var last *Entry
		for i := range list {
			if !instant(list[i].From).After(now) {
				last = &list[i]
			}
		}
		if _, reviewed := floor.Models[id]; reviewed && last == nil {
			return fail("a reviewed model has no price before now")
		}
		before := len(next.Models[id])
		if p, ok := releasePreset(id, e, next.Models[id]); ok {
			next.Models[id] = append(next.Models[id], p)
		}
		// Before a release day no observation is published: the preset holds
		// the first quote from the release on.
		if !beforeRelease(next.Models[id], now) && (last == nil || !sameRates(*last, e)) {
			e.release = time.Time{}
			next.Models[id] = append(next.Models[id], e)
		}
		switch {
		case len(next.Models[id]) == before:
		case len(list) == 0:
			out.Admitted = append(out.Admitted, id)
		default:
			out.Changed = append(out.Changed, id)
		}
	}
	if len(unreadIDs) > 0 {
		next.State = "partial"
		out.Unread, out.UnreadCount = unreadIDs[:min(len(unreadIDs), maxUnread)], len(unreadIDs)
	} else {
		next.CheckedAt = now.Format(time.RFC3339Nano)
	}
	if err := validateCache(next); err != nil {
		return fail("the new prices did not pass validation; the last prices stay")
	}
	body, err := json.Marshal(next)
	if err != nil || len(body) > MaxCache {
		return fail("the saved prices would exceed their size limit")
	}
	if ctx.Err() != nil {
		return fail("the daemon stopped during the fetch")
	}
	if err := writeCache(m.path, body); err != nil {
		// Rename already committed on ErrNotDurable. Keep that observation so a
		// later write cannot remove it, while reporting the failed durability check.
		if errors.Is(err, atomicfile.ErrNotDurable) {
			m.saved = next
		}
		return fail("the saved prices file could not be written")
	}
	m.saved = next
	m.current.Store(snapshot(next.Models, Info{State: next.State, CheckedAt: next.CheckedAt}))
	sort.Strings(out.Admitted)
	sort.Strings(out.Changed)
	out.State, out.CheckedAt = next.State, next.CheckedAt
	return out
}
func sameRates(a, b Entry) bool {
	if a.Unknown != b.Unknown {
		return false
	}
	for i, v := range a.values() {
		w := b.values()[i]
		if (v == nil) != (w == nil) {
			return false
		}
		if v != nil {
			x, _ := rate(*v)
			y, _ := rate(*w)
			if x != y {
				return false
			}
		}
	}
	return true
}
func writeCache(path string, b []byte) error { return atomicfile.Write(path, b, 0600) }

func decode(b []byte, v any) error {
	if err := UniqueDocument(json.NewDecoder(bytes.NewReader(b)), 0); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("price data is not one document")
	}
	return nil
}

// object reads selected members and rejects duplicate selected keys. Unrelated
// upstream metadata is skipped, not retained.
func object(b []byte, selected func(string) bool) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return nil, errors.New("price data is not an object")
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		key := t.(string)
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		if selected(key) {
			if _, ok := out[key]; ok {
				return nil, errors.New("duplicate price member")
			}
			out[key] = v
		}
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("price data is not one document")
	}
	return out, nil
}

// answer is what the source says about one model: in one provider's row
// (quote), then over all reviewed providers (resolve). Only quoted publishes
// rates; the others keep the last ones.
type answer int

const (
	// gone: no quote. Retired models leave the source; the check stays full.
	gone answer = iota
	// quoted: a complete quote that can be used.
	quoted
	// unread: something is said that cannot be used. The check is partial
	// when the model has a price.
	unread
)

// row is what one provider says about a model: its answer, with the entry when
// it is quoted, and whether it competes for the id. An exact id with both base
// rates usable competes, also when a bad cache value keeps the row unread.
type row struct {
	entry    Entry
	answer   answer
	competes bool
}

// resolve gives the one answer for a model from its rows by provider, and the
// provider whose quote is used. own is the provider of the model's price, ""
// without one; a reviewed model's provider wins over any other's quote.
// quoting are the providers with any quote at all.
func resolve(own string, reviewed bool, rows map[string]row, quoting map[string]bool) (string, answer) {
	var competing []string
	said := false
	for provider, r := range rows {
		said = said || r.answer != gone
		if r.competes {
			competing = append(competing, provider)
		}
	}
	switch {
	case reviewed && rows[own].answer == quoted:
		return own, quoted
	case rows[own].answer == unread:
		return "", unread
	case len(competing) == 1 && rows[competing[0]].answer == quoted && (own == "" || competing[0] == own):
		return competing[0], quoted
	case said:
		// Several providers compete, only another one than its own does, or
		// nothing that is said can be published.
		return "", unread
	case own != "" && !quoting[own]:
		// A provider that quotes nothing did not retire all its models: its
		// part of the answer could not be used.
		return "", unread
	}
	return "", gone
}

// observations reads the reviewed providers' quotes: the entries of the
// quoted models, and, sorted, the priced models whose answer is unread.
func observations(body []byte, now time.Time, saved map[string][]Entry) (entries map[string]Entry, unreadIDs []string, err error) {
	root, err := object(body, func(k string) bool { _, ok := floor.Providers[k]; return ok })
	if err != nil {
		return nil, nil, err
	}
	rows, raw, quoting := map[string]map[string]row{}, map[string]map[string]json.RawMessage{}, map[string]bool{}
	for provider, b := range root {
		p, err := object(b, func(k string) bool { return k == "models" })
		if err != nil {
			return nil, nil, err
		}
		list, err := object(p["models"], func(string) bool { return true })
		if err != nil {
			return nil, nil, err
		}
		raw[provider] = list
		for id, b := range list {
			if len(id) > maxID {
				continue
			}
			recipe := floor.Providers[provider].CacheWritePolicy
			if base := floor.Models[id]; len(base) > 0 && base[0].Provider == provider {
				recipe = base[0].CacheWritePolicy
			}
			r := quote(b, id, provider, recipe, now)
			quoting[provider] = quoting[provider] || r.answer == quoted
			if rows[id] == nil {
				rows[id] = map[string]row{}
			}
			rows[id][provider] = r
		}
	}
	// own is the provider of each model's price, "" for a model without one.
	own := map[string]string{}
	for id := range rows {
		own[id] = ""
	}
	for id, history := range saved {
		own[id] = history[0].Provider
	}
	for id, list := range floor.Models {
		if now.Before(instant(list[0].From)) {
			return nil, nil, errors.New("clock before reference observation")
		}
		own[id] = list[0].Provider
	}
	out := map[string]Entry{}
	for id, provider := range own {
		base, reviewed := floor.Models[id]
		if reviewed && base[0].RefreshUntil != "" && !now.Before(instant(base[0].RefreshUntil)) {
			continue
		}
		from, a := resolve(provider, reviewed, rows[id], quoting)
		switch {
		case a == quoted:
			e := rows[id][from].entry
			if reviewed {
				e.Basis, e.RefreshUntil = Observed, base[0].RefreshUntil
			} else {
				e.Basis, e.release = Admitted, releaseDay(raw[from][id])
			}
			out[id] = e
		case a == unread && provider != "":
			unreadIDs = append(unreadIDs, id)
		}
	}
	if len(out) == 0 {
		return nil, nil, errors.New("no usable model")
	}
	slices.Sort(unreadIDs)
	return out, unreadIDs, nil
}

// Basis values of saved entries. Preset is the table's word for an
// assumed rollout entry; refresh saves one only for an admitted model.
const (
	Observed = "observed"
	Admitted = "admitted"
	Preset   = "preset"
)

// releaseDay is the model's release_date (YYYY-MM-DD) as a UTC day start.
// Any other value gives no release day.
func releaseDay(b json.RawMessage) time.Time {
	model, err := object(b, func(k string) bool { return k == "release_date" })
	var day string
	if err != nil || json.Unmarshal(model["release_date"], &day) != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return time.Time{}
	}
	return t
}

// beforeRelease reports that a saved release preset lies after now.
func beforeRelease(history []Entry, now time.Time) bool {
	for _, h := range history {
		if h.Basis == Preset && instant(h.From).After(now) {
			return true
		}
	}
	return false
}

// releasePreset gives an admitted model once its price from its release day,
// at the quote of its first observation, as the table's rollout presets do.
// A model without a release day, or one that already has its preset, gets
// none.
func releasePreset(id string, e Entry, history []Entry) (Entry, bool) {
	if _, reviewed := floor.Models[id]; reviewed || e.release.IsZero() {
		return Entry{}, false
	}
	first, saved := e, false
	for _, h := range history {
		if h.Basis == Preset {
			return Entry{}, false
		}
		if h.Basis == Admitted && instant(h.From).Before(instant(first.From)) {
			first, saved = h, true
		}
	}
	// A release at or after a saved observation cannot unprice its history;
	// one at the observation instant needs no preset.
	if saved && !e.release.Before(instant(first.From)) || e.release.Equal(instant(e.From)) {
		return Entry{}, false
	}
	p := first
	p.From, p.Basis, p.Read, p.release = e.release.Format(time.RFC3339Nano), Preset, e.Read, time.Time{}
	p.Note = "Release preset: models.dev release_date as a UTC day start, at the first observation's quote. An assumption, not an observation."
	return p, true
}

// quote reads one provider's row: the exact id and the selected cost fields.
// A row without any selected rate is gone. A bad value, or rates without both
// base rates, make the whole row unread: no part of it is published.
func quote(b json.RawMessage, id, provider string, recipe *Recipe, now time.Time) row {
	model, err := object(b, func(k string) bool { return k == "id" || k == "cost" })
	var exact string
	if err != nil || json.Unmarshal(model["id"], &exact) != nil || exact == "" || exact != id {
		return row{answer: unread}
	}
	if absent(model["cost"]) {
		return row{answer: gone}
	}
	cost, err := object(model["cost"], func(k string) bool { return k == "input" || k == "output" || k == "cache_read" || k == "cache_write" })
	if err != nil {
		return row{answer: unread}
	}
	e := Entry{From: now.Format(time.RFC3339Nano), Provider: provider, Source: Source, Read: now.Format(time.DateOnly), RawCost: map[string]string{}, CacheWritePolicy: recipe}
	vals := [4]*string{}
	// The base rates come first: a bad cache value finds them read.
	for i, k := range []string{"input", "output", "cache_read", "cache_write"} {
		raw := cost[k]
		if absent(raw) {
			continue
		}
		// Decode into interface so quoted strings cannot become json.Number.
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var v any
		if d.Decode(&v) != nil {
			return row{answer: unread, competes: vals[0] != nil && vals[1] != nil}
		}
		n, good := v.(json.Number)
		if !good {
			return row{answer: unread, competes: vals[0] != nil && vals[1] != nil}
		}
		value := n.String()
		if _, err := rate(value); err != nil {
			return row{answer: unread, competes: vals[0] != nil && vals[1] != nil}
		}
		e.RawCost[k] = value
		if k == "cache_write" && recipe != nil {
			if value, err = normalize(value, recipe.Multiply); err != nil {
				return row{answer: unread, competes: vals[0] != nil && vals[1] != nil}
			}
		}
		vals[i] = &value
	}
	switch {
	case len(e.RawCost) == 0:
		return row{answer: gone}
	case vals[0] == nil || vals[1] == nil:
		return row{answer: unread}
	}
	e.Input, e.Output, e.CacheRead, e.CacheWrite = vals[0], vals[1], vals[2], vals[3]
	return row{entry: e, answer: quoted, competes: true}
}

// absent is a member that the source does not give: missing or null.
func absent(raw json.RawMessage) bool { return len(raw) == 0 || bytes.Equal(raw, []byte("null")) }

// InfoValid validates the compact per-machine wire metadata.
func InfoValid(i Info) bool {
	if len(i.Table) == 0 || len(i.Table) > 128 {
		return false
	}
	if len(i.CheckedAt) > 64 {
		return false
	}
	if i.CheckedAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, i.CheckedAt); err != nil {
			return false
		}
	}
	switch i.State {
	case "embedded", "checked", "partial", "failed", "disabled", "unavailable":
		return true
	}
	return false
}

// UniqueDocument reads one JSON value of d and refuses it when an object in it
// repeats a member, which a decode into a struct or a map would hide. Its depth is bounded independently of the file's bytes.
func UniqueDocument(d *json.Decoder, depth int) error {
	if depth > 16 {
		return errors.New("JSON nesting exceeds limit")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			s, ok := key.(string)
			if !ok || seen[s] {
				return errors.New("duplicate JSON member")
			}
			seen[s] = true
			if err := UniqueDocument(d, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := UniqueDocument(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON")
	}
	_, err = d.Token()
	return err
}
