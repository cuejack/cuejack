package federation

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Bounds of the dial hints that a machine gives with its routes.
const (
	// HintLookup bounds one lookup of one name.
	HintLookup = 2 * time.Second
	// HintRefresh is the time between two lookups of the names; a wake
	// looks up at once.
	HintRefresh = 10 * time.Minute
)

// DialHints is the IPs that this machine's own direct names resolve to on
// this machine, for the health answer: looked up in the background with the
// system resolver, never while an answer waits.
type DialHints struct {
	// Routes is the advertised routes.
	Routes []string
	// Lookup resolves one name; nil is the system resolver. Tests give
	// a fake one.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// Timeout bounds one name's lookup; zero is HintLookup.
	Timeout time.Duration

	mu    sync.Mutex
	hints map[string][]string
}

// Get is the newest lookup's hints: route URL to IP texts. It never
// waits for a lookup; before the first one it is nil.
func (h *DialHints) Get() map[string][]string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.hints
}

// Refresh looks up each route's name, one after another, each within
// the timeout, and replaces the hints: at most MaxAddresses routes and
// MaxHints IPs of each, each IP through ParseHint, in the resolver's
// order. A route whose host is an IP address needs no hint; a name that
// does not resolve, or whose lookup failed, has none.
func (h *DialHints) Refresh(ctx context.Context) {
	lookup := h.Lookup
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	timeout := h.Timeout
	if timeout <= 0 {
		timeout = HintLookup
	}
	out := map[string][]string{}
	for i, r := range h.Routes {
		if i == MaxAddresses || ctx.Err() != nil {
			break
		}
		a, err := ParseAddress(r)
		if err != nil {
			continue
		}
		name := hostOnly(a.Host)
		if _, err := netip.ParseAddr(name); err == nil {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, timeout)
		ips, err := lookup(lctx, name)
		cancel()
		if err != nil {
			continue
		}
		var list []string
		for _, ip := range ips {
			if len(list) == MaxHints {
				break
			}
			hint, err := ParseHint(ip.Unmap().String())
			if err == nil && !slices.Contains(list, hint.String()) {
				list = append(list, hint.String())
			}
		}
		if len(list) > 0 {
			out[r] = list
		}
	}
	if len(out) == 0 {
		out = nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hints = out
}

// Run refreshes the hints at once, every HintRefresh and at each wake
// until ctx ends. wake gives the channel that the next wake closes; nil
// is none.
func (h *DialHints) Run(ctx context.Context, wake func() <-chan struct{}) {
	tick := time.NewTicker(HintRefresh)
	defer tick.Stop()
	for {
		var w <-chan struct{}
		if wake != nil {
			w = wake()
		}
		h.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-w:
		}
	}
}
