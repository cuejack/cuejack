package local

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
)

const (
	// roomChannels is the relay's cap of a room's player sockets.
	roomChannels = 48
	// roomCheck is how often the keeper reads whether the room is needed,
	// besides its wakes: a code expires unannounced.
	roomCheck = time.Minute
	// roomOpenWait bounds Open, below the owner socket's 10 s write timeout.
	roomOpenWait = 8 * time.Second
)

// hostedRoom is one room that this machine hosts at its relay while it needs
// it: the federation room, and the room of its phones. run is its only
// keeper.
type hostedRoom struct {
	// name starts the log lines; label is the room secret's.
	name, label string
	// need reads whether something needs the room now, and relay the relay
	// setting, at start, at each wake and every roomCheck.
	need  func(context.Context) (bool, error)
	relay func(context.Context) (string, error)
	key   func(context.Context) (*ownerrelay.MacKey, error)
	// room is how the socket is served; the keeper sets its drain.
	room connector.Room
	log  io.Writer
	wake chan struct{}
	// hosted: the last read of need.
	hosted atomic.Bool

	mu sync.Mutex
	// holds counts the callers of Open that still need the room.
	holds int
	// cur is the attempt that has the room open or opens it, nil while there
	// is none. An attempt that is no longer cur never gets a new caller.
	// changed closes at the next change of cur or of its state.
	cur     *roomAttempt
	changed chan struct{}
	// last closes when the newest attempt has ended: the next one dials after
	// it, so the relay never replaces a socket that still drains.
	last chan struct{}
}

// roomAttempt is one keeper of the room at one relay.
type roomAttempt struct {
	url string
	// open: the host socket is up; err is why the last dial or socket ended.
	// Neither: the first dial runs.
	open bool
	err  error
	// drain closes the socket after the frames already queued; cancel ends
	// the attempt at once.
	drain  chan struct{}
	cancel context.CancelFunc
}

func newHostedRoom(name, label string, log io.Writer) *hostedRoom {
	return &hostedRoom{name: name, label: label, log: log, wake: make(chan struct{}, 1), changed: make(chan struct{})}
}

// Wake makes the keeper read now whether the room is needed, and where.
func (h *hostedRoom) Wake() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *hostedRoom) logf(format string, args ...any) {
	fmt.Fprintf(h.log, "cuejack "+format+"\n", args...)
}

// tell wakes the callers of Open; h.mu is held.
func (h *hostedRoom) tell() {
	close(h.changed)
	h.changed = make(chan struct{})
}

// retire ends the attempt: it stops being the current one, then it drains.
// h.mu is held.
func (h *hostedRoom) retire() {
	a := h.cur
	h.cur = nil
	if a.open {
		close(a.drain)
	} else {
		a.cancel()
	}
	h.tell()
}

// run hosts the room until ctx ends.
func (h *hostedRoom) run(ctx context.Context) {
	tick := time.NewTicker(roomCheck)
	defer tick.Stop()
	for {
		h.step(ctx)
		select {
		case <-ctx.Done():
			h.mu.Lock()
			last := h.last
			h.mu.Unlock()
			if last != nil {
				<-last
			}
			return
		case <-h.wake:
		case <-tick.C:
		}
	}
}

// step reads whether the room is needed, and where, and opens, moves or
// closes it. What it cannot read changes nothing.
func (h *hostedRoom) step(ctx context.Context) {
	need, err := h.need(ctx)
	if err != nil {
		if ctx.Err() == nil {
			h.logf("%s: read whether the room is needed: %v", h.name, err)
		}
		return
	}
	h.hosted.Store(need)
	url, err := h.relay(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !need && h.holds == 0 {
		// A wake since the read makes it old: the next step decides.
		if h.cur != nil && len(h.wake) == 0 {
			h.retire()
		}
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			h.logf("%s: read the relay setting: %v", h.name, err)
		}
		return
	}
	if h.cur != nil {
		if h.cur.url == url {
			return
		}
		h.retire()
	}
	h.open(ctx, url)
}

// open starts an attempt at url, which dials once the last one ended. h.mu is
// held.
func (h *hostedRoom) open(ctx context.Context, url string) {
	ctx, cancel := context.WithCancel(ctx)
	a := &roomAttempt{url: url, drain: make(chan struct{}), cancel: cancel}
	before, done := h.last, make(chan struct{})
	h.cur, h.last = a, done
	h.tell()
	room := h.room
	room.Log, room.Drain = h.log, a.drain
	go func() {
		defer close(done)
		defer cancel()
		if before != nil {
			<-before
		}
		connector.KeepRoom(ctx, connector.Host{
			Name:  h.name,
			URL:   func(context.Context) (string, error) { return url, nil },
			Key:   func() (*ownerrelay.MacKey, error) { return h.key(ctx) },
			Label: h.label,
			Room:  room,
			Logf:  h.logf,
			State: func(open bool, err error) {
				h.mu.Lock()
				defer h.mu.Unlock()
				a.open, a.err = open, err
				h.tell()
			},
		})
	}()
}

// Open has the room open at the relay that the setting names, and waits for
// it at most roomOpenWait from the call. The room is needed until the caller
// calls done; done is nil with an error.
func (h *hostedRoom) Open(ctx context.Context) (url string, done func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, roomOpenWait)
	defer cancel()
	h.mu.Lock()
	h.holds++
	// A failure from before this call says nothing of now, and its backoff is
	// not waited for.
	if h.cur != nil && !h.cur.open && h.cur.err != nil {
		h.retire()
	}
	h.mu.Unlock()
	// The wake comes with the end of the hold: a step that read the ledger
	// before what this caller stored sees one of the two.
	done = func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.holds--
		h.Wake()
	}
	h.Wake()
	for {
		h.mu.Lock()
		changed := h.changed
		h.mu.Unlock()
		if url, err = h.relay(ctx); err != nil {
			done()
			return "", nil, err
		}
		h.mu.Lock()
		var open bool
		if a := h.cur; a != nil && a.url == url {
			open, err = a.open, a.err
		}
		h.mu.Unlock()
		switch {
		case open:
			return url, done, nil
		case err != nil:
			done()
			return url, nil, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			done()
			return url, nil, &connector.ReachError{Err: ctx.Err()}
		}
	}
}
