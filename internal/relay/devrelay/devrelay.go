// Package devrelay is a local relay service for tests and development: it speaks the protocol of the Cloudflare
// relay over WebSocket. It pairs a room's host socket with player sockets
// and forwards opaque frames, reading only their header (rooms.go has the
// admission and the limits), and serves the ingress (ingress.go). It is not
// shipped as a service.
package devrelay

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// Server is the relay's HTTP handler: rooms and the ingress.
type Server struct {
	// Tamper, for tests, gives the frames to forward in place of each
	// data or handshake frame (toMac: from a device to the Mac): it can
	// drop, repeat, hold and reorder frames, as a hostile relay may.
	Tamper func(toMac bool, frame []byte) [][]byte

	// Now replaces the clock of the room opens per minute, and SocketAge
	// MaxSocketAge (tests).
	Now       func() time.Time
	SocketAge time.Duration

	// IngressHeadTimeout and IngressMaxRequest replace the ingress's
	// timeouts (tests).
	IngressHeadTimeout time.Duration
	IngressMaxRequest  time.Duration

	mu    sync.Mutex
	hosts map[string]*host
	// pending are the host sockets whose upgrade runs, by host key, and
	// seq numbers them in arrival order.
	pending map[string]*candidate
	seq     uint64
	// ingress are the live ingress sockets by id, and the request rates
	// per client address and per id.
	ingress      map[string]*ingressMac
	addressRates map[string]*bucket
	idRates      map[string]*bucket
	// addresses count room opens per client address.
	addresses map[string]*address
}

// candidate is a host socket (a room's host, a Mac's ingress
// socket) whose upgrade runs.
type candidate struct {
	seq  uint64
	done chan struct{}
}

// propose records a candidate for the host key.
func (s *Server) propose(key string) *candidate {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]*candidate{}
	}
	s.seq++
	c := &candidate{seq: s.seq, done: make(chan struct{})}
	s.pending[key] = c
	return c
}

// settleLocked ends a candidate's upgrade; the caller holds s.mu and has
// made the candidate live, or not.
func (s *Server) settleLocked(key string, c *candidate) {
	if s.pending[key] == c {
		delete(s.pending, key)
	}
	close(c.done)
}

// waitHost waits until no candidate of the host key is upgrading. It
// reports false when ctx ended first.
func (s *Server) waitHost(ctx context.Context, key string) bool {
	for {
		s.mu.Lock()
		c := s.pending[key]
		s.mu.Unlock()
		if c == nil {
			return true
		}
		select {
		case <-c.done:
		case <-ctx.Done():
			return false
		}
	}
}

// host is one live host socket and the player sockets that it carries.
type host struct {
	seq     uint64 // its candidate's
	conn    *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	devices map[[relay.ChannelIDSize]byte]*websocket.Conn
	count   int // player sockets, bound or not
	ended   bool
	// players are the player sockets, bound or not: the end closes each
	// with its reason.
	players map[*websocket.Conn]bool
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The ingress's public requests take every method.
	if id, forward, ok := IngressPath(r.URL.EscapedPath()); ok {
		s.serveIngressRequest(w, r, id, forward)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if room, host, ok := roomPath(r.URL.Path); ok {
		s.serveRoom(w, r, room, host)
		return
	}
	if m := ingressSocketPath.FindStringSubmatch(r.URL.Path); m != nil {
		s.serveIngressMac(w, r, m[1])
		return
	}
	http.Error(w, "unknown path", http.StatusNotFound)
}

func (s *Server) tamper(toMac bool, frame []byte) [][]byte {
	if s.Tamper == nil {
		return [][]byte{frame}
	}
	return s.Tamper(toMac, frame)
}

// runHost serves a host socket of room.
func (s *Server) runHost(w http.ResponseWriter, r *http.Request, room string) {
	c := s.propose(room)
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		s.mu.Lock()
		s.settleLocked(room, c)
		s.mu.Unlock()
		return
	}
	conn.SetReadLimit(relay.MaxFrame)
	ctx, cancel := context.WithCancel(context.Background())
	m := &host{seq: c.seq, conn: conn, ctx: ctx, cancel: cancel, devices: map[[relay.ChannelIDSize]byte]*websocket.Conn{},
		players: map[*websocket.Conn]bool{}}
	s.mu.Lock()
	if s.hosts == nil {
		s.hosts = map[string]*host{}
	}
	old := s.hosts[room]
	live := old == nil || old.seq < m.seq
	if live {
		s.hosts[room] = m
	}
	s.settleLocked(room, c)
	s.mu.Unlock()
	if !live {
		// A later host socket is live already: it replaced this one.
		cancel()
		conn.Close(websocket.StatusPolicyViolation, "replaced")
		return
	}
	if old != nil {
		// A second host socket replaces the first, which may be half open.
		s.end(old, websocket.StatusPolicyViolation, "replaced")
	}
	defer func() {
		s.mu.Lock()
		if s.hosts[room] == m {
			delete(s.hosts, room)
		}
		s.mu.Unlock()
		s.end(m, websocket.StatusNormalClosure, "")
	}()
	budget := newBucket(true, s.now())
	// The host socket, and so its players, lives at most its age.
	age := time.AfterFunc(s.socketAge(), func() { s.end(m, websocket.StatusNormalClosure, "socket age limit") })
	defer age.Stop()
	for {
		typ, frame, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if !budget.spend(s.now()) {
			conn.Close(websocket.StatusPolicyViolation, "frame rate limit")
			return
		}
		if typ != websocket.MessageBinary {
			conn.Close(websocket.StatusUnsupportedData, "binary frames only")
			return
		}
		kind, channel, ok := relay.Header(frame)
		if !ok {
			conn.Close(websocket.StatusPolicyViolation, "bad frame header")
			return
		}
		if kind == relay.KindEnd {
			if d := s.device(m, channel); d != nil {
				d.CloseNow()
			}
			continue
		}
		for _, f := range s.tamper(false, frame) {
			kind, channel, ok := relay.Header(f)
			if !ok || (kind != relay.KindMacHello && kind != relay.KindReject && kind != relay.KindData) {
				continue
			}
			// A blocking write: the host socket waits for a slow player.
			if d := s.device(m, channel); d != nil {
				_ = d.Write(ctx, websocket.MessageBinary, f)
			}
		}
	}
}

func (s *Server) device(m *host, channel [relay.ChannelIDSize]byte) *websocket.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return m.devices[channel]
}

// end closes a host socket and every player socket it carries.
func (s *Server) end(m *host, code websocket.StatusCode, reason string) {
	s.mu.Lock()
	m.ended = true
	players := slices.Collect(maps.Keys(m.players))
	s.mu.Unlock()
	for _, p := range players {
		// As the Cloudflare relay: the players hear why.
		go p.Close(websocket.StatusGoingAway, "host away")
	}
	if code == websocket.StatusNormalClosure && reason == "" {
		m.cancel()
		m.conn.CloseNow()
		return
	}
	// The socket's reader ends with the close and then ends it normally.
	go m.conn.Close(code, reason)
}

// runPlayer serves a player socket of room.
func (s *Server) runPlayer(w http.ResponseWriter, r *http.Request, room string) {
	if !s.waitHost(r.Context(), room) {
		return
	}
	s.mu.Lock()
	m := s.hosts[room]
	switch {
	case m == nil || m.ended:
		s.mu.Unlock()
		http.Error(w, "host away", http.StatusServiceUnavailable)
		return
	case m.count >= RoomMaxPlayers:
		s.mu.Unlock()
		w.Header().Set("Retry-After", "5")
		http.Error(w, "room full", http.StatusServiceUnavailable)
		return
	}
	m.count++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		m.count--
		s.mu.Unlock()
	}()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(relay.MaxFrame)
	// The socket outlives the host's context, so that the room's close
	// reaches it with its reason (end).
	s.mu.Lock()
	gone := m.ended
	m.players[conn] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(m.players, conn)
		s.mu.Unlock()
	}()
	if gone {
		conn.Close(websocket.StatusGoingAway, "host away")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	budget := newBucket(false, s.now())
	var bound *[relay.ChannelIDSize]byte
	defer func() {
		if bound == nil {
			return
		}
		s.mu.Lock()
		if m.devices[*bound] == conn {
			delete(m.devices, *bound)
		}
		ended := m.ended
		s.mu.Unlock()
		if !ended {
			_ = m.conn.Write(m.ctx, websocket.MessageBinary, relay.EndFrame(*bound))
		}
	}()
	for {
		typ, frame, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if !budget.spend(s.now()) {
			conn.Close(websocket.StatusPolicyViolation, "frame rate limit")
			return
		}
		if typ != websocket.MessageBinary {
			conn.Close(websocket.StatusUnsupportedData, "binary frames only")
			return
		}
		kind, channel, ok := relay.Header(frame)
		switch {
		case !ok:
			conn.Close(websocket.StatusPolicyViolation, "bad frame header")
			return
		case bound == nil:
			if kind != relay.KindClientHello {
				conn.Close(websocket.StatusPolicyViolation, "the first frame must be a client hello")
				return
			}
			s.mu.Lock()
			_, used := m.devices[channel]
			if !used && !m.ended {
				m.devices[channel] = conn
			}
			s.mu.Unlock()
			if used {
				conn.Close(websocket.StatusPolicyViolation, "channel id in use")
				return
			}
			bound = &channel
		case kind != relay.KindData || channel != *bound:
			conn.Close(websocket.StatusPolicyViolation, "frame of another kind or channel")
			return
		}
		for _, f := range s.tamper(true, frame) {
			if err := m.conn.Write(ctx, websocket.MessageBinary, f); err != nil {
				return
			}
		}
	}
}
