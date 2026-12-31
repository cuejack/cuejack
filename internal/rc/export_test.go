package rc

import (
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

// SetChannelSilence replaces ChannelSilence for s; call it before s serves.
func SetChannelSilence(s *Server, d time.Duration) { s.silence = d }

// SetCallTimeout replaces CallTimeout for s; call it before s serves.
func SetCallTimeout(s *Server, d time.Duration) { s.callTimeout = d }

// SetReplySent runs f after each reply's send on s's channels; call it
// before s serves.
func SetReplySent(s *Server, f func()) { s.replySent = f }

// SetWorkerDone runs f when a stream worker of s has returned, before
// its goroutine gives back a place it holds; call it before s serves.
func SetWorkerDone(s *Server, f func()) { s.workerDone = f }

// ChannelStream reads, for the live channel of key, a stream's current
// sub and whether its next event waits for the writer (1) or not (0).
func ChannelStream(s *Server, key string, k relay.Stream) (gen uint64, waiting int) {
	s.chMu.Lock()
	c := s.channels[key]
	s.chMu.Unlock()
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streams[k].next != nil {
		waiting = 1
	}
	return c.streams[k].gen, waiting
}

// AuthorizeRelayKey checks the common key policy for synthetic direct peers.
func (s *Server) AuthorizeRelayKey(ctx context.Context, key []byte) error {
	return s.authorizeRelay(ctx, key)
}

// HoldSlots takes n of s's request slots, as n requests at work would.
func HoldSlots(s *Server, n int) {
	for range n {
		s.slots <- struct{}{}
	}
}

// HoldBudget takes n counts of the budget of s's route at path, as n
// open sockets would.
func HoldBudget(s *Server, path string, n int) {
	for range n {
		s.routes[path].budget <- struct{}{}
	}
}

// BudgetCount is the number of counts of the route at path held.
func BudgetCount(s *Server, path string) int { return len(s.routes[path].budget) }

// AdvertisedRoutes is the server's advertised routes.
func AdvertisedRoutes(s *Server) []string { return s.advertised }

// SetClock fixes the time of a usage view.
func SetClock(s *Server, f func() time.Time) { s.clock = f }

// SetUsageWait replaces UsageViewWait and returns the call that puts it
// back.
func SetUsageWait(d time.Duration) func() {
	old := usageWait
	usageWait = d
	return func() { usageWait = old }
}

// ReplyRoom is the room of a reply's body in one message.
var ReplyRoom = relay.MaxMessage - replyHeader
