// Package discovery keeps each provider's catalog (host.DiscoverCatalog) in
// the ledger: refreshed in the background at daemon start, and again when a
// listing finds it missing, older than MaxAge, or read from another adapter
// or harness binary than the one installed now. A refresh never blocks a
// caller, never runs twice at once for one provider, and a failure is
// recorded for its provider only.
package discovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// MaxAge is how long a catalog stays fresh.
const MaxAge = 24 * time.Hour

// Refresher refreshes provider catalogs for the daemon's lifetime.
type Refresher struct {
	ctx     context.Context
	store   *task.Store
	plugins *harness.Registry
	config  func() host.Config // the owner's configuration now
	log     io.Writer
	// discover reads a catalog; tests replace it.
	discover func(context.Context, host.Profile) (harness.Catalog, error)

	mu      sync.Mutex
	running map[string]bool
	wg      sync.WaitGroup
}

// New returns a refresher whose runs end with ctx.
func New(ctx context.Context, store *task.Store, plugins *harness.Registry, config func() host.Config, log io.Writer) *Refresher {
	if log == nil {
		log = io.Discard
	}
	return &Refresher{ctx: ctx, store: store, plugins: plugins, config: config, log: log,
		discover: func(ctx context.Context, p host.Profile) (harness.Catalog, error) {
			return host.DiscoverCatalog(ctx, plugins, p)
		},
		running: map[string]bool{}}
}

// Start refreshes every available provider in the background, except one
// whose plugin declares no discovery.
func (r *Refresher) Start() {
	for _, name := range r.plugins.HostedNames() {
		if p, ok := r.config().ProviderProfile(r.plugins, name); ok && p.Unavailable() == "" && host.Discovers(r.plugins, name) {
			r.refresh(name, p)
		}
	}
}

// Wait waits for the refreshes in flight.
func (r *Refresher) Wait() { r.wg.Wait() }

// Ensure starts a refresh of an available provider whose catalog is
// missing, stale or failed, unless one runs or the last failure is less than
// a minute old (it holds a stale catalog's refresh too), and
// says whether a refresh runs now and whether the catalog is stale: older
// than MaxAge, or read from another adapter or binary than installed now.
// It does not wait for the refresh.
func (r *Refresher) Ensure(provider string) (refreshing, stale bool) {
	p, ok := r.config().ProviderProfile(r.plugins, provider)
	if !ok || p.Unavailable() != "" || !host.Discovers(r.plugins, provider) {
		return false, false
	}
	c, err := r.store.Catalog(r.ctx, provider)
	if err != nil {
		return false, false
	}
	stale = c.Catalog != nil && (old(c.ProbedAt) || c.Fingerprint != Fingerprint(p))
	// A failure less than a minute old holds every refresh, a stale catalog
	// included: the listing keeps the last good catalog and the failure.
	cooling := c.Error != "" && !old(c.FailedAt, time.Minute)
	if !cooling && (c.Catalog == nil || stale || c.Error != "") {
		r.refresh(provider, p)
	}
	r.mu.Lock()
	refreshing = r.running[provider]
	r.mu.Unlock()
	return refreshing, stale
}

// old reports whether a ledger time is older than the bound (default MaxAge)
// or unreadable.
func old(at string, bound ...time.Duration) bool {
	max := MaxAge
	if len(bound) > 0 {
		max = bound[0]
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	return err != nil || time.Since(t) > max
}

// refresh runs one discovery for provider in the background, unless one runs.
func (r *Refresher) refresh(provider string, p host.Profile) {
	r.mu.Lock()
	if r.running[provider] || r.ctx.Err() != nil {
		r.mu.Unlock()
		return
	}
	r.running[provider] = true
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			delete(r.running, provider)
			r.mu.Unlock()
			r.wg.Done()
		}()
		fp := Fingerprint(p)
		c, err := r.discover(r.ctx, p)
		if err == nil {
			var b []byte
			if b, err = json.Marshal(c); err == nil {
				err = r.store.SaveCatalog(context.WithoutCancel(r.ctx), provider, fp, b)
			}
		}
		if err != nil {
			fmt.Fprintf(r.log, "cuejack discovery %s: %v\n", provider, err)
			_ = r.store.CatalogFailed(context.WithoutCancel(r.ctx), provider, err.Error())
		}
	}()
}

// Fingerprint identifies how discovery launches a provider: its launch
// configuration (adapter command and arguments, adapter env, harness binary
// and harness config) and the installed adapter and harness binary by path,
// size and modification time. A change of either makes its catalog stale.
// Only the hash is kept, never the env's values.
func Fingerprint(p host.Profile) string {
	h := sha256.New()
	launch, _ := json.Marshal(struct {
		Command []string          `json:"command"`
		Env     map[string]string `json:"env"`
		Path    string            `json:"path"`
		Config  map[string]any    `json:"config"`
	}{p.Adapter.Command, p.Adapter.Env, p.Path, p.Config})
	h.Write(append(launch, '\n'))
	paths := append([]string{}, p.Adapter.Command...)
	paths = append(paths, p.Path)
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			continue
		}
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
		st, err := os.Stat(path)
		if err != nil || st.IsDir() {
			continue
		}
		fmt.Fprintf(h, "%s %d %d\n", path, st.Size(), st.ModTime().UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
