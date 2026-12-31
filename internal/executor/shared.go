package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// SharedTick is the longest a timeline page waits in the daemon for the
// shared import: with the host's own sync tick (host.TimelineSync) a
// timeline line reaches the ledger within their sum.
const SharedTick = time.Second

// Bounds of one shared transaction: what one journal page can hold, so
// its worst case is the worst case of one Import.
const (
	sharedRecords = 500
	sharedBytes   = host.JournalPageBytes
)

// sharedImport imports the timeline pages of all sessions in one ledger
// transaction a tick. A session takes its pages back before it steps, so a
// step never runs beside an import of its session. The pages are held in
// memory only: the ledger's cursor moves with the commit, so a daemon that
// dies before it reads them again.
type sharedImport struct {
	store  *task.Store
	tick   time.Duration
	report func(key string, err error)
	// kick holds a token from when a page starts to wait: no page, no timer.
	kick chan struct{}

	mu      sync.Mutex
	waiting map[string]*sharedPage
	order   []string // sessions in the order their page started to wait
	// flight holds the sessions of the transaction that runs; landed is
	// closed when it ended.
	flight map[string]bool
	landed chan struct{}
}

// sharedPage is what one session has waiting: journal pages that follow
// each other, as one page.
type sharedPage struct {
	page           task.SessionPage
	records, bytes int
	// failed tells the session that its page was not imported: it steps
	// and imports for itself.
	failed func()
}

func newSharedImport(store *task.Store, tick time.Duration, report func(string, error)) *sharedImport {
	if tick == 0 {
		tick = SharedTick
	}
	return &sharedImport{store: store, tick: tick, report: report, kick: make(chan struct{}, 1), waiting: map[string]*sharedPage{}}
}

// add makes the session's records [from, next) wait for the next shared
// transaction, after what the session has waiting. It reports false, and
// changes nothing, when they do not follow it or when the session would
// have more waiting than one transaction holds: the session then imports
// for itself.
func (b *sharedImport) add(sessionID string, from, next int64, obs []task.Observation, records, bytes int, failed func()) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.waiting[sessionID]
	if w == nil {
		if records > sharedRecords || bytes > sharedBytes {
			return false
		}
		b.waiting[sessionID] = &sharedPage{page: task.SessionPage{SessionID: sessionID, From: from, Next: next, Obs: obs},
			records: records, bytes: bytes, failed: failed}
		b.order = append(b.order, sessionID)
		if len(b.waiting) == 1 {
			select {
			case b.kick <- struct{}{}:
			default:
			}
		}
		return true
	}
	if w.page.Next != from || w.records+records > sharedRecords || w.bytes+bytes > sharedBytes {
		return false
	}
	w.page.Next, w.page.Obs = next, append(w.page.Obs, obs...)
	w.records, w.bytes = w.records+records, w.bytes+bytes
	return true
}

// remove takes back what the session has waiting and returns once no
// transaction holds a page of it: after it the ledger's cursor of the
// session moves only by the caller.
func (b *sharedImport) remove(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.waiting, sessionID)
	for b.flight[sessionID] {
		landed := b.landed
		b.mu.Unlock()
		<-landed
		b.mu.Lock()
	}
}

// run imports what waits, one tick after the first page started to wait,
// until ctx ends. With nothing waiting it holds no timer.
func (b *sharedImport) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.kick:
		}
		if !sleep(ctx, nil, nil, b.tick) {
			return
		}
		for b.flush(ctx) {
		}
	}
}

// take moves the next transaction's pages from waiting to flight: in the
// order they started to wait, as many as the bounds hold, at least one.
func (b *sharedImport) take() []*sharedPage {
	b.mu.Lock()
	defer b.mu.Unlock()
	var batch []*sharedPage
	records, bytes := 0, 0
	for len(b.order) > 0 {
		w := b.waiting[b.order[0]]
		if w != nil {
			if len(batch) > 0 && (records+w.records > sharedRecords || bytes+w.bytes > sharedBytes) {
				break
			}
			batch = append(batch, w)
			records, bytes = records+w.records, bytes+w.bytes
			delete(b.waiting, w.page.SessionID)
		}
		b.order = b.order[1:]
	}
	if len(batch) > 0 {
		b.flight, b.landed = map[string]bool{}, make(chan struct{})
		for _, w := range batch {
			b.flight[w.page.SessionID] = true
		}
	}
	return batch
}

// flush runs one shared transaction and reports whether it had pages.
func (b *sharedImport) flush(ctx context.Context) bool {
	batch := b.take()
	if len(batch) == 0 {
		return false
	}
	pages := make([]task.SessionPage, len(batch))
	for i, w := range batch {
		pages[i] = w.page
	}
	errs, err := b.store.ImportShared(ctx, pages)
	b.mu.Lock()
	b.flight = nil
	close(b.landed)
	b.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	// A page that was not imported goes back to its session, whose step
	// imports it and reports what refuses it: here no error is a session's.
	b.report("shared import", err)
	for i, w := range batch {
		if err != nil || errs[i] != nil {
			w.failed()
		}
	}
	return true
}

// readPage decodes a journal page: what the ledger imports of it, the
// usage readings of its turn ends, and whether it holds a state record
// (any kind outside host.TimelineKinds).
func readPage(plugins *harness.Registry, records []json.RawMessage) (obs []task.Observation, usage []turnUsage, state bool, _ error) {
	obs = make([]task.Observation, 0, len(records))
	for _, raw := range records {
		var r host.Record
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, nil, false, fmt.Errorf("journal record: %w", err)
		}
		if !host.TimelineKinds[r.Type] {
			state = true
		}
		o, ok, err := observe(plugins, r)
		if err != nil {
			return nil, nil, false, err
		}
		if ok {
			obs = append(obs, o)
		}
		if u, ok := usageOf(r); ok {
			usage = append(usage, u)
		}
	}
	return obs, usage, state, nil
}
