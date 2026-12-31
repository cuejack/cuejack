package service

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Bounds of usage reads.
const (
	// UsageFresh is how old a reading may be before a status read that
	// asks for usage reads again.
	UsageFresh = 60 * time.Second
	// UsageStale marks a reading older than this past its reader's least
	// age as stale (UsageStaleAfter).
	UsageStale = 15 * time.Minute
	// usageRead bounds one read, which may start a private harness
	// process; it runs on past the status read that started it.
	usageRead = 15 * time.Second
	// usagePages bounds the originator pages read for accounts.
	usagePages = 10
	// UsageRefreshFloor is the least time between two reads of one
	// account, however often the owner refreshes.
	UsageRefreshFloor = 30 * time.Second
)

// UsageView is one provider account's usage as last read: the owner's status
// only. A provider with no usage source has Supported false and nothing else.
// Error says why there is no reading, or why the last read failed (the reading
// shown is then the one before); Reading marks a read that runs now.
type UsageView struct {
	Provider  string `json:"provider"`
	Account   string `json:"account"`
	Supported bool   `json:"supported"`
	Source    string `json:"source,omitempty"`
	// Arrival is how the reading came: pushed or pulled.
	Arrival    harness.UsageArrival  `json:"arrival,omitempty"`
	ObservedAt string                `json:"observedAt,omitempty"`
	Plan       string                `json:"plan,omitempty"`
	Windows    []UsageWindowView     `json:"windows"`
	Credits    *harness.UsageCredits `json:"credits,omitempty"`
	Stale      bool                  `json:"stale"`
	Reading    bool                  `json:"reading,omitempty"`
	Error      string                `json:"error"`
	// RetryAt is the earliest time a read may start again after a failed one: a
	// read starts only when a client asks for usage, so it is no promise of a
	// read.
	RetryAt string `json:"retryAt,omitempty"`
	// Reached is why the account is held now, as the harness names it.
	Reached string `json:"reached,omitempty"`
	// WindowsUnread counts the windows the last full read could not read.
	WindowsUnread int `json:"windowsUnread,omitempty"`
}

// UsageWindowView is a window as read; Reset marks one whose reset time
// has passed, whose percent is then void.
type UsageWindowView struct {
	harness.UsageWindow
	Reset bool `json:"reset,omitempty"`
}

// ProviderUsage is a provider's fullest window for agents: its label, used
// percent and reset time, with the reading's time and age; no account, plan or
// credits. Note says why there is none.
type ProviderUsage struct {
	Window      string `json:"window,omitempty"`
	UsedPercent *int   `json:"usedPercent,omitempty"`
	ResetsAt    string `json:"resetsAt,omitempty"`
	ObservedAt  string `json:"observedAt,omitempty"`
	Age         string `json:"age,omitempty"`
	Note        string `json:"note,omitempty"`
}

// noSend is the error of an answer whose reader did not report its
// request (harness.RequestSent).
const noSend = "the usage reader did not report its request"

// NoUsageReading is said where a provider has a usage source and no
// reading.
const NoUsageReading = "no reading yet"

type usageKey struct{ provider, account string }

// usageEntry is one account's last reading, in memory only: empty after a
// restart.
type usageEntry struct {
	reading harness.Usage
	have    bool
	// err is the last read's failure, "" after a good one; tried is when
	// the last read started; done is open while a read runs.
	err   string
	tried time.Time
	done  chan struct{}
	// fails counts the failed reads since the last good one; retryAt is when
	// the gate after them lets a read start.
	fails   int
	retryAt time.Time
	// While a read runs: before is the account's time when it started
	// (zero without a reading); sent is when its request went out
	// (harness.RequestSent; zero before), which opens the overlay: the
	// sparse readings applied since, merged into one (hasOverlay), to
	// apply again over its answer.
	before     time.Time
	sent       time.Time
	overlay    harness.Usage
	hasOverlay bool
	// tier is the account's subscription tier as its adapter last told it,
	// apart from the reading: it is no observation of the windows and never
	// moves the reading's time.
	tier string
}

// usageTable is the daemon's usage table. now is its clock (tests set one).
type usageTable struct {
	mu      sync.Mutex
	entries map[usageKey]*usageEntry
	now     func() time.Time
}

func (t *usageTable) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t *usageTable) entry(k usageKey) *usageEntry {
	if t.entries == nil {
		t.entries = map[usageKey]*usageEntry{}
	}
	e := t.entries[k]
	if e == nil {
		e = &usageEntry{}
		t.entries[k] = e
	}
	return e
}

// start begins a read of k unless one runs (whose end it returns, with whether
// k has a reading already), or the last one started less than UsageFresh ago,
// or with refresh less than UsageRefreshFloor ago, or less than minAge ago, the
// reader's own least age (nil: the last reading stands). The read runs under
// its own bound, not its caller's: a status read that stops waiting leaves it
// to finish for the next.
func (t *usageTable) start(k usageKey, refresh bool, minAge time.Duration, read func(context.Context) (harness.Usage, error)) (<-chan struct{}, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entry(k)
	if e.done != nil {
		return e.done, e.have
	}
	gate := UsageFresh
	if refresh {
		gate = UsageRefreshFloor
	}
	gate = max(gate, readerGate(minAge, e.fails))
	if !e.tried.IsZero() && t.clock().Sub(e.tried) < gate {
		return nil, e.have
	}
	done := make(chan struct{})
	e.tried, e.done = t.clock(), done
	e.before, e.sent, e.overlay, e.hasOverlay = time.Time{}, time.Time{}, harness.Usage{}, false
	if e.have {
		e.before = e.reading.ObservedAt
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), usageRead)
		defer cancel()
		// The request's send time is taken under the table's lock, so a
		// push merged after it is not older, and one merged before it is
		// older than the answer, which replaces it.
		// The first report counts: it opened the overlay.
		ctx = harness.WithRequestSent(ctx, func() time.Time {
			t.mu.Lock()
			defer t.mu.Unlock()
			if e.sent.IsZero() {
				e.sent = time.Now()
			}
			return e.sent
		})
		u, err := read(ctx)
		t.mu.Lock()
		defer t.mu.Unlock()
		switch {
		case err != nil:
			e.err = oneLine(clean(err.Error(), 400))
			e.fails++
			e.retryAt = e.tried.Add(max(UsageFresh, readerGate(minAge, e.fails)))
		case e.sent.IsZero():
			// The table owns the answer's time: without a reported send it has
			// none, and the answer is refused.
			e.err = noSend
			e.fails++
			e.retryAt = e.tried.Add(max(UsageFresh, readerGate(minAge, e.fails)))
		default:
			// The answer's time is the send, whatever the reader put on it:
			// the one moment that opened the overlay.
			u.ObservedAt = e.sent
			e.land(u)
			e.err, e.fails, e.retryAt = "", 0, time.Time{}
		}
		e.done, e.sent, e.overlay, e.hasOverlay = nil, time.Time{}, harness.Usage{}, false
		close(done)
	}()
	return done, e.have
}

// usageBackoff is the first wait after a failed read of a reader with a least
// age: the service's own gate, so no path (a refresh too) reads such a reader
// again sooner; each further failure doubles it, up to the least age.
const usageBackoff = UsageFresh

// readerGate is the reader's own least time before the next read: its least age
// after a good read, and after failed ones usageBackoff doubled per further
// failure, never past the least age. A reader without a least age adds nothing.
func readerGate(minAge time.Duration, fails int) time.Duration {
	if fails == 0 || minAge <= 0 {
		return minAge
	}
	wait := usageBackoff
	for i := 1; i < fails && wait < minAge; i++ {
		wait *= 2
	}
	return min(wait, minAge)
}

// owned is a copy of u that shares nothing with the plugin's value: merge
// changes the table's windows in place.
func owned(u harness.Usage) harness.Usage {
	u.Windows = slices.Clone(u.Windows)
	if u.Credits != nil {
		c := *u.Credits
		u.Credits = &c
	}
	return u
}

// merge folds a sparse reading into k's.
func (t *usageTable) merge(k usageKey, u harness.Usage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entry(k)
	if e.apply(u, false) && e.done != nil && !e.sent.IsZero() && !u.ObservedAt.Before(e.sent) {
		// Only pushes from the request's send on: earlier ones are older than
		// the answer. Sparse readings merge only what they carry, later values
		// winning, so merging them in order into one overlay equals applying
		// them again in order. It is bounded by the window ids and fields.
		mergeSparse(&e.overlay, owned(u))
		e.hasOverlay = true
	}
}

// land applies a full read's answer: dropped when older than what the account
// had applied before the read started; otherwise it replaces the reading,
// absence included, and the overlay of the sparse readings applied from its
// request's send on is applied over it once. Pushes during a read never make
// its answer lost, and one from before the send never comes back over it.
func (e *usageEntry) land(u harness.Usage) {
	if e.have && u.ObservedAt.Before(e.before) {
		return
	}
	e.reading, e.have = owned(u), true
	if e.hasOverlay {
		e.apply(e.overlay, false)
	}
}

// apply applies a reading to e. e's reading's ObservedAt is the newest
// observation applied; a reading older than it is dropped whole, so nothing
// older is ever half applied or brought back (a full read's answer lands
// through land instead). A full reading replaces e's; a sparse one merges only
// what it carries and never clears. It reports whether it applied u.
func (e *usageEntry) apply(u harness.Usage, full bool) bool {
	if e.have && u.ObservedAt.Before(e.reading.ObservedAt) {
		return false
	}
	u = owned(u)
	e.have = true
	if full {
		e.reading = u
	} else {
		mergeSparse(&e.reading, u)
	}
	return true
}

// mergeSparse merges a sparse reading u (owned) into r: only what u
// carries, never clearing; u's source, arrival and time.
func mergeSparse(r *harness.Usage, u harness.Usage) {
	for _, w := range u.Windows {
		i := slices.IndexFunc(r.Windows, func(o harness.UsageWindow) bool { return o.ID == w.ID })
		if i < 0 {
			r.Windows = append(r.Windows, w)
			continue
		}
		old := &r.Windows[i]
		old.UsedPercent, old.Unused = w.UsedPercent, w.Unused
		if w.WindowMinutes != 0 {
			old.WindowMinutes, old.Label, old.Group = w.WindowMinutes, w.Label, w.Group
		}
		if w.ResetsAt != "" {
			old.ResetsAt = w.ResetsAt
		}
	}
	if u.Plan != "" {
		r.Plan = u.Plan
	}
	if u.Credits != nil {
		r.Credits = u.Credits
	}
	if u.Reached != "" {
		r.Reached = u.Reached
	}
	r.Source, r.Arrival, r.ObservedAt = u.Source, u.Arrival, u.ObservedAt
}

// setTier keeps the subscription tier an account's adapter told, the latest to
// arrive: "" when it told none, which clears it. It is no reading: the windows,
// their source and time stay as they are.
func (t *usageTable) setTier(k usageKey, tier string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entry(k).tier = tier
}

// UsageStaleAfter is how old a reading of provider may be before it is stale.
// Every judge of staleness (status, CLI, menu bar, the limit cards) takes it
// from here; a paired machine's reading is judged by this build's plugin.
func (s *Service) UsageStaleAfter(provider string) time.Duration {
	r, _ := s.plugins.UsageReader(provider)
	return harness.UsageMinAgeOf(r) + UsageStale
}

// HarnessName is a harness's name on the owner's screens, ProviderName its
// short name on a card of its account; the key when no plugin names it.
func (s *Service) HarnessName(key string) string       { return s.plugins.DisplayName(key) }
func (s *Service) ProviderName(provider string) string { return s.plugins.ShortName(provider) }

// UsageLongestWindow is the longest usage window provider's plugin declares,
// in minutes (harness.UsageLongest); 0 when it declares none. A paired
// machine's reading is judged by this build's plugin.
func (s *Service) UsageLongestWindow(provider string) int {
	return s.plugins.UsageLongestWindow(provider)
}

// view is k's entry as the owner sees it at now; a reading older than
// staleAfter is stale.
func (t *usageTable) view(k usageKey, now time.Time, staleAfter time.Duration) UsageView {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := UsageView{Provider: k.provider, Account: k.account, Supported: true, Windows: []UsageWindowView{}}
	e := t.entries[k]
	if e == nil {
		v.Error = NoUsageReading
		return v
	}
	v.Reading, v.Error = e.done != nil, e.err
	if e.err != "" && e.done == nil && t.clock().Before(e.retryAt) {
		v.RetryAt = e.retryAt.UTC().Format(time.RFC3339)
	}
	if !e.have {
		if v.Error == "" {
			v.Error = NoUsageReading
		}
		return v
	}
	r := e.reading
	// A reading's own plan, else the tier its adapter told.
	v.Source, v.Plan, v.ObservedAt = oneLine(clean(r.Source, 40)), oneLine(clean(cmp.Or(r.Plan, e.tier), 40)), r.ObservedAt.UTC().Format(time.RFC3339)
	v.Arrival = r.Arrival
	v.WindowsUnread = max(r.WindowsUnread, 0)
	v.Stale = now.Sub(r.ObservedAt) > staleAfter
	v.Reached = oneLine(clean(r.Reached, 64))
	if r.Credits != nil {
		c := *r.Credits
		c.Balance = oneLine(clean(c.Balance, 40))
		v.Credits = &c
	}
	for _, w := range r.Windows {
		w.ID, w.Label, w.Group = oneLine(clean(w.ID, 80)), oneLine(clean(w.Label, 80)), oneLine(clean(w.Group, 80))
		wv := UsageWindowView{UsageWindow: w}
		if at, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && !now.Before(at) {
			wv.Reset = true
		}
		v.Windows = append(v.Windows, wv)
	}
	return v
}

// keys lists the table's accounts of provider.
func (t *usageTable) keys(provider string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for k := range t.entries {
		if k.provider == provider {
			out = append(out, k.account)
		}
	}
	return out
}

// watchUsage sends the readers' unasked readings into the table.
func (s *Service) watchUsage() {
	for _, name := range s.plugins.UsageReaders() {
		r, _ := s.plugins.UsageReader(name)
		// A watched connection is Cuejack's own reader's.
		r.WatchUsage(func(account string, u harness.Usage) {
			u.Arrival = harness.UsagePulled
			s.usage.merge(usageKey{name, account}, u)
		})
	}
}

// usageProviders are the providers a usage view lists: the hosted ones and
// those with a usage source (a reader or a pusher), sorted.
func (s *Service) usageProviders() []string {
	names := append(append(s.plugins.HostedNames(), s.plugins.UsageReaders()...), s.plugins.UsagePushers()...)
	sort.Strings(names)
	return slices.Compact(names)
}

// usageSource reports whether provider has a usage source: a plugin that
// reads its usage or whose harness pushes it.
func (s *Service) usageSource(provider string) bool {
	_, read := s.plugins.UsageReader(provider)
	_, push := s.plugins.UsagePusher(provider)
	return read || push
}

// UsageReportRequest is a usage report from an attached session's driver, under
// its waiter. Usage is the plugin's own shape.
type UsageReportRequest struct {
	Originator string          `json:"originator"`
	Waiter     string          `json:"waiter"`
	Usage      json.RawMessage `json:"usage"`
}

// ReportUsage merges a pull session's usage report into its account's reading:
// a sparse reading observed when it arrived, from the session's current waiter
// only. Recorded says whether it was merged.
func (s *Service) ReportUsage(ctx context.Context, role Role, in UsageReportRequest) (Observed, error) {
	if err := require(role, Agent, "reporting usage"); err != nil {
		return Observed{}, err
	}
	p, err := s.pull(in.Originator)
	if err != nil {
		return Observed{}, err
	}
	pusher, ok := s.plugins.UsagePusher(p.Name())
	if !ok {
		return Observed{}, fail(InvalidArgument, "The plugin of "+quote(in.Originator)+" takes no usage reports.")
	}
	if len(in.Usage) > 16<<10 {
		return Observed{}, fail(InvalidArgument, "The usage report must be 16 KiB or less.")
	}
	if err := s.store.CheckWaiter(ctx, in.Originator, in.Waiter); err != nil {
		return Observed{}, translate(err, waiterMessages)
	}
	account, u, ok, err := pusher.SessionUsage(in.Usage)
	if err != nil {
		return Observed{}, fail(InvalidArgument, "The usage report is not valid: "+clean(err.Error(), 200))
	}
	if !ok {
		return Observed{}, nil
	}
	u.ObservedAt, u.Arrival = s.usage.clock(), harness.UsagePushed
	s.usage.merge(usageKey{p.Name(), account}, u)
	return Observed{Recorded: true}, nil
}

// ExecutorUsage merges the rate limits a host journaled at the end of an
// executor's turn into the profile's account: a sparse reading observed when
// the host received it.
func (s *Service) ExecutorUsage(provider, account string, raw json.RawMessage, at time.Time) {
	pusher, ok := s.plugins.UsagePusher(provider)
	if !ok {
		return
	}
	u, ok := pusher.ExecutorUsage(raw)
	if !ok || at.IsZero() {
		return
	}
	u.ObservedAt, u.Arrival = at, harness.UsagePushed
	s.usage.merge(usageKey{provider, account}, u)
}

// ExecutorTier keeps the subscription tier an executor's adapter told for the
// profile's account. Only a live notice comes here, in the order notices reach
// the daemon: the latest stands.
func (s *Service) ExecutorTier(provider, account, tier string) {
	if _, ok := s.plugins.UsagePusher(provider); !ok {
		return
	}
	s.usage.setTier(usageKey{provider, account}, tier)
}

// usageAccounts are the accounts of a provider Cuejack knows: the default (""),
// its profiles' homes, its registered originators' addresses (a reader's only;
// r nil for a push-only source) and the table's. A ledger read that fails is
// the status read's failure, never an account silently left out.
func (s *Service) usageAccounts(ctx context.Context, name string, r harness.UsageReader) ([]string, error) {
	set := map[string]bool{"": true}
	cfg := s.cfg()
	for _, p := range cfg.Profiles {
		if p.Provider == name {
			set[p.Account(s.plugins)] = true
		}
	}
	if p, ok := cfg.ProviderProfile(s.plugins, name); ok {
		set[p.Account(s.plugins)] = true
	}
	after := ""
	for range usagePages {
		if r == nil {
			// A push-only source: registered addresses name no account.
			break
		}
		list, err := s.store.Originators(ctx, name+":", after)
		if err != nil {
			return nil, err
		}
		for _, o := range list {
			if a, ok := r.UsageAccount(o.Address); ok {
				set[a] = true
			}
		}
		if len(list) < 100 {
			break
		}
		after = list[len(list)-1].ID
	}
	for _, a := range s.usage.keys(name) {
		set[a] = true
	}
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Strings(out)
	return out, nil
}

// readUsage starts the reads a status read asks for. The returned function
// waits, until wait ends, only for the reads of accounts with no reading yet,
// and gives the views: an account with a reading shows it at once with Reading
// while its read runs (stale while revalidate), and the read finishes for a
// later status.
func (s *Service) readUsage(ctx context.Context, refresh bool) (func(wait context.Context) []UsageView, error) {
	type startedRead struct {
		key  usageKey
		done <-chan struct{}
	}
	var keys []usageKey
	var started []startedRead
	for _, name := range s.usageProviders() {
		if !s.usageSource(name) {
			keys = append(keys, usageKey{provider: name})
			continue
		}
		r, read := s.plugins.UsageReader(name)
		accounts, err := s.usageAccounts(ctx, name, r)
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			k := usageKey{name, account}
			keys = append(keys, k)
			if !read {
				// A push-only source: its readings come unasked.
				continue
			}
			read := func(ctx context.Context) (harness.Usage, error) {
				u, err := r.ReadUsage(ctx, account)
				// Cuejack's own read.
				u.Arrival = harness.UsagePulled
				return u, err
			}
			if done, have := s.usage.start(k, refresh, harness.UsageMinAgeOf(r), read); done != nil && !have {
				started = append(started, startedRead{k, done})
			}
		}
	}
	return func(wait context.Context) []UsageView {
		for _, r := range started {
			select {
			case <-r.done:
			case <-wait.Done():
			}
		}
		now := time.Now()
		out := make([]UsageView, 0, len(keys))
		for _, k := range keys {
			if !s.usageSource(k.provider) {
				out = append(out, UsageView{Provider: k.provider, Windows: []UsageWindowView{}})
				continue
			}
			v := s.usage.view(k, now, s.UsageStaleAfter(k.provider))
			if p, ok := s.plugins.UsagePusher(k.provider); ok && v.Error == NoUsageReading && !v.Reading {
				// Why a push-only account has no reading yet.
				if _, read := s.plugins.UsageReader(k.provider); !read {
					v.Error = NoUsageReading + ": " + oneLine(clean(p.NoUsage(), 400))
				}
			}
			out = append(out, v)
		}
		return out
	}, nil
}

// providerUsage is a provider's fullest window over its accounts' last
// readings, for agents. It reads nothing; nil for a provider with no usage
// source.
func (s *Service) providerUsage(name string) *ProviderUsage {
	if !s.usageSource(name) {
		return nil
	}
	now := time.Now()
	var best *UsageWindowView
	var at string
	read := false
	for _, account := range s.usage.keys(name) {
		v := s.usage.view(usageKey{name, account}, now, s.UsageStaleAfter(name))
		if v.ObservedAt == "" {
			continue
		}
		read = true
		for i, w := range v.Windows {
			if !w.Reset && (best == nil || w.UsedPercent > best.UsedPercent) {
				best, at = &v.Windows[i], v.ObservedAt
			}
		}
	}
	switch {
	case best != nil:
		used := best.UsedPercent
		return &ProviderUsage{Window: best.Title(), UsedPercent: &used, ResetsAt: best.ResetsAt, ObservedAt: at, Age: age(now, at)}
	case read:
		return &ProviderUsage{Note: "every window has reset since the last reading"}
	}
	return &ProviderUsage{Note: NoUsageReading}
}

// age is the time since at in short words: 40s, 12m, 3h, 2d.
func age(now time.Time, at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return ""
	}
	d := max(now.Sub(t), 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dd", d/(24*time.Hour))
}
