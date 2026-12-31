package table

import (
	"context"
	"encoding/hex"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/task"
)

// room keeps a hosted table's room open at the relay while the daemon runs
// and the table exists.
type room struct {
	table  string
	cancel context.CancelFunc
	done   chan struct{}
	// drain, once closed, closes the room's socket after the frames already
	// queued.
	drain     chan struct{}
	drainOnce sync.Once
	// tried closes after the first dial's result.
	tried     chan struct{}
	triedOnce sync.Once

	mu        sync.Mutex
	connected bool
	since     time.Time
	lastErr   string
	// serving counts the room's channels from their handshake until their
	// handler returned and their transport ended; quiet, when set, closes
	// when it falls to zero.
	serving int
	quiet   chan struct{}
}

// enter counts a channel of the room.
func (m *room) enter() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.serving++
}

// leave ends a channel's count.
func (m *room) leave() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.serving--; m.serving == 0 && m.quiet != nil {
		close(m.quiet)
		m.quiet = nil
	}
}

// settled closes when the room serves no channel.
func (m *room) settled() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.quiet == nil {
		m.quiet = make(chan struct{})
	}
	c := m.quiet
	if m.serving == 0 {
		close(c)
		m.quiet = nil
	}
	return c
}

func (m *room) set(connected bool, err error, now time.Time) {
	defer m.triedOnce.Do(func() { close(m.tried) })
	m.mu.Lock()
	defer m.mu.Unlock()
	if connected != m.connected {
		m.connected, m.since = connected, now
	}
	if err != nil {
		m.lastErr = err.Error()
	} else if connected {
		m.lastErr = ""
	}
}

func (m *room) view() *LinkView {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := &LinkView{Connected: m.connected, Error: m.lastErr}
	if !m.since.IsZero() {
		v.Since = task.Stamp(m.since)
	}
	return v
}

// relayURL is the relay that this Cuejack's tables use: the relay setting,
// read at each use.
func (r *Runtime) relayURL(ctx context.Context) (string, error) {
	s, err := r.store.Settings(ctx)
	if err != nil {
		return "", err
	}
	u := s.Relay()
	if len(u) > maxRelayURL {
		return "", fail(Unavailable, "the relay URL is longer than %d bytes, too long for a table invitation", maxRelayURL)
	}
	return u, nil
}

// openRoom starts the room of a hosted table unless it runs, and gives
// it.
func (r *Runtime) openRoom(id string) *room {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.rooms[id]; m != nil || r.life.Err() != nil {
		return m
	}
	ctx, cancel := context.WithCancel(r.life)
	m := &room{table: id, cancel: cancel, done: make(chan struct{}), drain: make(chan struct{}), tried: make(chan struct{})}
	r.rooms[id] = m
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer close(m.done)
		r.runRoom(ctx, m)
	}()
	return m
}

// closeRoom ends a table's room: its socket closes after the frames already
// queued, and the room never opens again.
func (r *Runtime) closeRoom(id string) {
	r.mu.Lock()
	m := r.rooms[id]
	delete(r.rooms, id)
	r.mu.Unlock()
	if m == nil {
		return
	}
	m.drainOnce.Do(func() { close(m.drain) })
	// A room that is not connected has nothing to drain.
	go func() {
		select {
		case <-m.done:
		case <-time.After(sendTimeout):
			m.cancel()
		}
	}()
}

// runRoom keeps the room's host socket at the relay with the shared keeper
// until ctx ends or the room is drained.
func (r *Runtime) runRoom(ctx context.Context, m *room) {
	defer m.cancel()
	connector.KeepRoom(ctx, connector.Host{
		Name: "table " + m.table, URL: r.relayURL, Key: r.ownerKey, Label: roomLabel + m.table,
		Room: connector.Room{Protocol: Protocol, MaxChannels: maxChannels, Handler: hostChannels{r, m}, Log: r.opts.Log, Drain: m.drain},
		Logf: r.logf, Now: r.now,
		State: func(connected bool, err error) { m.set(connected, err, r.now()) },
	})
}

// hostChannels admits the channels of a hosted table's room: any key under
// maxPerKey completes the handshake, then its first message decides. The room
// counts each channel while it lives.
type hostChannels struct {
	r *Runtime
	m *room
}

func (h hostChannels) AuthorizeRelay(_ context.Context, key []byte) (func(), error) {
	r := h.r
	peer := hex.EncodeToString(key)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.perKey[peer] >= maxPerKey {
		return nil, relay.ErrBusy
	}
	// Reserve before the handshake reply. The next hello can arrive
	// before this channel's confirmation or ServeChannel does.
	r.perKey[peer]++
	h.m.enter()
	// The connector releases only after the channel handler and transport
	// have ended, including a handshake that never reaches ServeChannel.
	return func() {
		defer h.m.leave()
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.perKey[peer]--; r.perKey[peer] == 0 {
			delete(r.perKey, peer)
		}
	}, nil
}

func (h hostChannels) ServeChannel(life context.Context, conn *relay.Conn) {
	r := h.r
	peer := hex.EncodeToString(conn.PeerKey().Bytes())
	actx, cancel := context.WithTimeout(life, admitTimeout)
	first, err := recvFrame(actx, conn)
	cancel()
	if err != nil {
		conn.Close(context.Background(), relay.CloseProtocol)
		return
	}
	r.first(life, conn, peer, first)
}
