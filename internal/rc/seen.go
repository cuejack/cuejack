package rc

import (
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// seenMax bounds the device keys whose newest channel the Mac keeps.
// While every kept key has a live channel (at most MaxChannels), there
// is always one that ended.
const seenMax = 16

// seenChannels is each device key's newest channel: its route, when it
// opened and when it ended (zero while live). In memory only.
type seenChannels map[string]service.DeviceChannel

func (m *seenChannels) opened(key, route string, at time.Time) {
	if *m == nil {
		*m = seenChannels{}
	}
	if _, ok := (*m)[key]; !ok && len(*m) >= seenMax {
		oldest := ""
		for k, c := range *m {
			if !c.Ended.IsZero() && (oldest == "" || c.Ended.Before((*m)[oldest].Ended)) {
				oldest = k
			}
		}
		delete(*m, oldest)
	}
	(*m)[key] = service.DeviceChannel{Key: key, Route: route, Opened: at}
}

func (m seenChannels) ended(key string, at time.Time) {
	if c, ok := m[key]; ok {
		c.Ended = at
		m[key] = c
	}
}

// DeviceChannels lists each kept device key's newest channel, for the
// owner's runtime health.
func (s *Server) DeviceChannels() []service.DeviceChannel {
	s.chMu.Lock()
	defer s.chMu.Unlock()
	out := make([]service.DeviceChannel, 0, len(s.seen))
	for _, c := range s.seen {
		out = append(out, c)
	}
	return out
}
