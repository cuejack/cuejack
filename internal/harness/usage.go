package harness

import (
	"context"
	"encoding/json"
	"time"
)

// The usage capability: a plugin that can read its harness's subscription
// usage (windows, plan, credits) for a harness account, without reading a
// credential where the harness reads it for Cuejack, else with the
// harness's own sign-in, read only. A reading is an observation of
// one moment, never a limit: it does not clear or set what the harness
// reported at a turn's end.

// A UsageReader reads its harness's usage per account. An account is the
// harness home, "" for the default (the one the daemon's environment
// gives), as host.Profile.Account names it.
type UsageReader interface {
	Plugin
	// UsageAccount is the account a registered address names; ok is false
	// when it names none.
	UsageAccount(address json.RawMessage) (account string, ok bool)
	// ReadUsage reads the account's usage now, within ctx. An error says
	// why there is no reading, in words for the owner, and never holds a
	// credential.
	ReadUsage(ctx context.Context, account string) (Usage, error)
	// WatchUsage gives the plugin where to send the sparse readings it
	// receives unasked on connections it already holds, to be merged into
	// the account's last reading; nil stops.
	WatchUsage(merge func(account string, u Usage))
}

// A UsageMinAger is a UsageReader whose read costs the owner more than a
// call (such as a harness process, a log file and network reads): its
// least time between two reads of one account.
type UsageMinAger interface {
	UsageReader
	UsageMinAge() time.Duration
}

// UsageMinAgeOf is r's least time between two reads, 0 when it declares
// none.
func UsageMinAgeOf(r UsageReader) time.Duration {
	if m, ok := r.(UsageMinAger); ok {
		return max(m.UsageMinAge(), 0)
	}
	return 0
}

// A UsageLongest is a plugin that declares the length of the longest usage
// window its provider has, in minutes. Two readings of one account key prove
// one account only with a matching window of that length: a match of a
// shorter window alone (whose resets may collide) never merges two cards.
type UsageLongest interface {
	Plugin
	UsageLongestWindow() int
}

// UsageLongestWindow is the declared longest window of the plugin named
// name, in minutes; 0 when it declares none.
func (r *Registry) UsageLongestWindow(name string) int {
	if r == nil {
		return 0
	}
	if p, ok := r.plugins[name].(UsageLongest); ok {
		return max(p.UsageLongestWindow(), 0)
	}
	return 0
}

// A UsagePusher is a plugin whose harness tells Cuejack its usage unasked:
// its driver in attached sessions (a report under the session's waiter),
// and its executors' adapter (journaled by the host at a turn's end). Each
// push is a sparse reading, merged into the account's last one and never
// clearing it. The plugin turns the harness's own shape into a Usage; it
// reads nothing and holds no credential.
type UsagePusher interface {
	Plugin
	// SessionUsage reads a usage report from an attached session's driver:
	// the account it names and its sparse reading (Source set, ObservedAt
	// left to the caller). ok is false when it carries no usable window.
	SessionUsage(report json.RawMessage) (account string, u Usage, ok bool, err error)
	// ExecutorUsage reads the rate limits a host journaled for a turn of
	// this provider's executor (Source set, ObservedAt left to the caller);
	// ok is false when none is usable.
	ExecutorUsage(raw json.RawMessage) (u Usage, ok bool)
	// NoUsage says why an account has no reading yet, in words for the
	// owner (after "no reading yet: ").
	NoUsage() string
}

// Usage is one reading of an account's usage. In a sparse reading an
// absent field or window leaves the last one as it was. ObservedAt of a
// full read is when its request was sent (RequestSent; the answer is at
// least that new); of a sparse one, when it arrived.
type Usage struct {
	// Source names the input, such as "app-server".
	Source string
	// Arrival is how the reading came: pushed by the harness or pulled by
	// Cuejack's own read (UsageArrival). The service sets it from the path
	// it took; a plugin leaves it empty.
	Arrival    UsageArrival
	ObservedAt time.Time
	Plan       string
	Windows    []UsageWindow
	Credits    *UsageCredits
	// Reached is why the account is held now, as the harness names it
	// (such as "rate_limit_reached"); "" when it is not, or unknown.
	Reached string
	// WindowsUnread counts the windows the source gave that a full read
	// could not read (partial evidence keeps what it saw).
	WindowsUnread int
}

// UsageArrival is how a reading came to Cuejack.
type UsageArrival string

const (
	// UsagePushed: the harness told it unasked (a UsagePusher's session
	// report or executor turn). Its age says no read failed: nobody
	// pushed again.
	UsagePushed UsageArrival = "pushed"
	// UsagePulled: Cuejack read it (a UsageReader's read or its watched
	// connection). Its age says Cuejack's own read failed or stopped.
	UsagePulled UsageArrival = "pulled"
)

// UsageWindow is one rolling usage window. ID is stable per window (the
// plugin's), Label is short words for it; Group names the set of models
// the window is of when the provider groups its windows ("" when it does
// not); ResetsAt is RFC 3339, "" when unknown. UsedPercent can pass 100.
type UsageWindow struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	Group         string `json:"group,omitempty"`
	WindowMinutes int    `json:"windowMinutes,omitempty"`
	UsedPercent   int    `json:"usedPercent"`
	ResetsAt      string `json:"resetsAt,omitempty"`
	// Unused says the source's exact figure was no use at all, read
	// before any rounding: a used percent of 0 may be a rounded small use.
	// false when the source gives no such evidence (it gives whole
	// percents).
	Unused bool `json:"unused,omitempty"`
}

// Title is the window's name alone, with its group: "Gemini Models ·
// 5h", else its label.
func (w UsageWindow) Title() string {
	if w.Group == "" {
		return w.Label
	}
	return w.Group + " · " + w.Label
}

// UsageCredits is an account's credit balance, as the harness says it.
type UsageCredits struct {
	HasCredits bool   `json:"hasCredits"`
	Unlimited  bool   `json:"unlimited"`
	Balance    string `json:"balance,omitempty"`
}

// UsageReader returns the plugin of that name that reads usage.
func (r *Registry) UsageReader(name string) (UsageReader, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(UsageReader)
	return p, ok
}

// UsagePusher returns the plugin of that name whose harness pushes usage.
func (r *Registry) UsagePusher(name string) (UsagePusher, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(UsagePusher)
	return p, ok
}

// UsagePushers lists the names of the plugins whose harness pushes usage,
// sorted.
func (r *Registry) UsagePushers() []string {
	return r.names(func(p Plugin) bool { _, ok := p.(UsagePusher); return ok })
}

// UsageReaders lists the names of the plugins that read usage, sorted.
func (r *Registry) UsageReaders() []string {
	return r.names(func(p Plugin) bool { _, ok := p.(UsageReader); return ok })
}

type requestSentKey struct{}

// WithRequestSent gives a read's ctx the function RequestSent calls: the
// caller (the daemon's usage table) learns when the read's request goes
// out, and the time it returns is the reading's ObservedAt.
func WithRequestSent(ctx context.Context, sent func() time.Time) context.Context {
	return context.WithValue(ctx, requestSentKey{}, sent)
}

// RequestSent is called by a reader just before it sends the request whose
// answer is the reading (after any connection setup). It returns the
// reading's ObservedAt: the caller's time from WithRequestSent, else now.
func RequestSent(ctx context.Context) time.Time {
	if sent, ok := ctx.Value(requestSentKey{}).(func() time.Time); ok {
		return sent()
	}
	return time.Now()
}
