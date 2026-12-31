package codex

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

// Bounds of the names read without a shared app-server.
const (
	// nameEvery is how often one thread's name is read at most.
	nameEvery = 10 * time.Minute
	// nameWait bounds one read, with the app-server's start.
	nameWait = 15 * time.Second
	// maxNames bounds the threads kept.
	maxNames = 256
)

// names keeps the names of threads that no shared app-server serves, read with
// Cuejack's private app-server in the background, for the daemon's lifetime.
// Nothing waits: one read runs at a time, and a read that finds it busy is
// skipped (the next observation tries again).
type names struct {
	mu   sync.Mutex
	m    map[string]*nameEntry
	read func(ctx context.Context, home, thread string) (threadInfo, error)
	// one is the one read slot, taken without waiting.
	one chan struct{}
}

type nameEntry struct {
	// info is the thread's metadata from the last read that gave it: its
	// name and its originator.
	info    threadInfo
	readAt  time.Time
	reading bool
	// read: a read gave the thread.
	read bool
}

func newNames(read func(ctx context.Context, home, thread string) (threadInfo, error)) *names {
	return &names{m: map[string]*nameEntry{}, read: read, one: make(chan struct{}, 1)}
}

// get returns the thread as last read (its name and originator), false before a read gave
// one. When none ran for nameEvery, the read slot is free and current is
// given, it starts one in the background for the open current reports on,
// which it checks again before it starts the app-server; a nil current
// starts nothing. The cache holds at most maxNames
// threads: at most one entry is reading, so one that is not can always
// make room.
func (n *names) get(home, thread string, current func() bool) (threadInfo, bool) {
	key := home + "\x00" + thread
	n.mu.Lock()
	defer n.mu.Unlock()
	e := n.m[key]
	if e == nil {
		if len(n.m) >= maxNames {
			for k, old := range n.m {
				if !old.reading {
					delete(n.m, k)
					break
				}
			}
		}
		e = &nameEntry{}
		n.m[key] = e
	}
	// Fail closed: without a guard (no open holds the session under the
	// snapshot's registration) no read starts.
	if current != nil && !e.reading && time.Since(e.readAt) >= nameEvery {
		select {
		case n.one <- struct{}{}:
			e.reading = true
			go n.refresh(e, home, thread, current)
		default:
			// Busy: skipped, not queued.
		}
	}
	return e.info, e.read
}

func (n *names) refresh(e *nameEntry, home, thread string, current func() bool) {
	var info threadInfo
	var err error
	ran := current()
	if ran {
		ctx, cancel := context.WithTimeout(context.Background(), nameWait)
		info, err = n.read(ctx, home, thread)
		cancel()
	}
	<-n.one
	n.mu.Lock()
	defer n.mu.Unlock()
	e.reading = false
	if !ran {
		// The open ended before the read: nothing ran, nothing is kept.
		return
	}
	e.readAt = time.Now()
	if err == nil && info.ID == thread {
		e.info, e.read = info, true
	}
}

// nameOf is a thread's display name: its name, else its preview.
func nameOf(info threadInfo) harness.Name {
	switch {
	case strings.TrimSpace(info.Name) != "" && !strings.HasPrefix(info.Name, harness.OpenedNamePrefix):
		return harness.Name{Text: info.Name, Source: harness.NameAuto}
	case strings.TrimSpace(info.Preview) != "":
		return harness.Name{Text: info.Preview, Source: harness.NamePreview}
	}
	return harness.Name{}
}

// stdioRead reads a thread's metadata with Cuejack's private app-server
// of home.
func (b *bells) stdioRead(ctx context.Context, home, thread string) (threadInfo, error) {
	c, err := b.stdio(ctx, home)
	if err != nil {
		return threadInfo{}, err
	}
	defer c.Close()
	var v struct {
		Thread threadInfo `json:"thread"`
	}
	err = c.Call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": false}, &v)
	return v.Thread, err
}
