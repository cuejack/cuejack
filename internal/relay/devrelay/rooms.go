package devrelay

import (
	"crypto/subtle"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

// Rooms, as the Cloudflare relay serves them: an open service, nothing is
// registered. A host opens its room with the room's secret;
// players reach it by the room id. The limits are those of
// relay/src/protocol.ts; both tests read
// internal/relay/testdata/room-limits.json.
const (
	// RoomMaxPlayers bounds a room's player sockets: 32 players and 16
	// more in a handshake, a preview, a join or a leave.
	RoomMaxPlayers = 48
	// Frames per second and burst of one socket (a token bucket).
	HostRate    = 200
	HostBurst   = 2000
	PlayerRate  = relay.PlayerRate
	PlayerBurst = relay.PlayerBurst
	// MaxSocketAge: a room's host socket, and with it its players, lives
	// at most this long; the host then opens the room again.
	MaxSocketAge = 24 * time.Hour
	// Per client address: open rooms (host sockets), and room opens in
	// the last minute.
	RoomsPerAddress = 64
	OpensPerMinute  = 60
)

var (
	roomPattern   = regexp.MustCompile(`^/v1/table/([0-9a-f]{64})(/host)?$`)
	secretPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
)

func roomPath(path string) (room string, host, ok bool) {
	m := roomPattern.FindStringSubmatch(path)
	if m == nil {
		return "", false, false
	}
	return m[1], m[2] != "", true
}

// RoomOf is the room id that a host's secret proves: the SHA-256 (hex)
// of the secret's text, or "" for a secret of another form.
func RoomOf(secret string) string {
	if !secretPattern.MatchString(secret) {
		return ""
	}
	return relay.CredentialHash(secret)
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// serveRoom admits a room request: a host proves the room's secret, and
// its address is within the limits of room opens; a player needs nothing
// more.
func (s *Server) serveRoom(w http.ResponseWriter, r *http.Request, room string, host bool) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "WebSocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	if !host {
		s.runPlayer(w, r, room)
		return
	}
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(RoomOf(secret)), []byte(room)) != 1 {
		http.Error(w, "room secret refused", http.StatusUnauthorized)
		return
	}
	addr := addressOf(r.RemoteAddr)
	if reason, retry := s.open(addr); reason != "" {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		http.Error(w, reason, http.StatusTooManyRequests)
		return
	}
	// The address's open room is given back when the host socket ends.
	defer s.release(addr)
	s.runHost(w, r, room)
}

func (s *Server) socketAge() time.Duration {
	if s.SocketAge > 0 {
		return s.SocketAge
	}
	return MaxSocketAge
}

// address is one client address's open rooms and recent room opens.
type address struct {
	open  int
	opens []time.Time
}

// open takes one of addr's open rooms, or gives the refusal's reason
// and its Retry-After in seconds.
func (s *Server) open(addr string) (string, int) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addresses == nil {
		s.addresses = map[string]*address{}
	}
	a := s.addresses[addr]
	if a == nil {
		a = &address{}
		s.addresses[addr] = a
	}
	recent := a.opens[:0]
	for _, at := range a.opens {
		if at.After(now.Add(-time.Minute)) {
			recent = append(recent, at)
		}
	}
	a.opens = recent
	if len(a.opens) >= OpensPerMinute {
		return "too many room opens from this address", 60
	}
	if a.open >= RoomsPerAddress {
		return "too many open rooms from this address", 60
	}
	a.opens = append(a.opens, now)
	a.open++
	return "", 0
}

// release gives back one of addr's open rooms.
func (s *Server) release(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.addresses[addr]; a != nil {
		a.open--
		if a.open == 0 && len(a.opens) == 0 {
			delete(s.addresses, addr)
		}
	}
}

// addressOf is the client address a limit counts: an IPv4 address, or
// the /64 prefix of an IPv6 address.
func addressOf(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	switch {
	case ip == nil:
		return "unknown"
	case ip.To4() != nil:
		return ip.To4().String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// bucket is a socket's frame budget.
type bucket struct {
	rate, burst float64
	tokens      float64
	at          time.Time
}

func newBucket(host bool, now time.Time) *bucket {
	if host {
		return &bucket{rate: HostRate, burst: HostBurst, tokens: HostBurst, at: now}
	}
	return &bucket{rate: PlayerRate, burst: PlayerBurst, tokens: PlayerBurst, at: now}
}

func (b *bucket) spend(now time.Time) bool {
	b.tokens = min(b.burst, b.tokens+max(0, now.Sub(b.at).Seconds())*b.rate)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
