package harness

import (
	"context"
	"encoding/json"
	"sync"
)

// ConversationChanges is an optional source of hints for an open live read. A
// hint says only that the conversation may have changed; After still supplies
// all content and turn state. Lost hints repair by Poll.
type ConversationChanges interface {
	Conversation
	// WatchConversation registers before the first After. Hints coalesce in
	// a one-slot channel, including hints received during a read. Stop frees
	// the subscription and any connection it owns; it must be called. The
	// channel is never closed: cancellation is the caller's context or Stop.
	WatchConversation(ctx context.Context, t Target) (changed <-chan struct{}, stop func())
	// ReportConversation receives only a successfully stored driver report.
	// The plugin decides whether it describes a conversation change.
	ReportConversation(originator string, report json.RawMessage)
}

// ConversationSignals holds only open subscriptions. Plugins give reports
// a revision from their own turn and item fields, so repeated heartbeats do
// not wake reads. The zero value is ready; a nil receiver watches nothing.
type ConversationSignals struct {
	mu   sync.Mutex
	open map[string]map[chan struct{}]string
}

func (s *ConversationSignals) Watch(originator, revision string) (chan struct{}, func()) {
	if s == nil {
		return nil, func() {}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == nil {
		s.open = make(map[string]map[chan struct{}]string)
	}
	if s.open[originator] == nil {
		s.open[originator] = make(map[chan struct{}]string)
	}
	ch := make(chan struct{}, 1)
	s.open[originator][ch] = revision
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.open[originator], ch)
		if len(s.open[originator]) == 0 {
			delete(s.open, originator)
		}
	}
}

// Report wakes each reader whose last report revision differs. It keeps no
// report, content or session record when the conversation is closed.
func (s *ConversationSignals) Report(originator, revision string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch, last := range s.open[originator] {
		if last != revision {
			s.open[originator][ch] = revision
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}
