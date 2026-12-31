package service

import (
	"context"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
)

// Retry bounds of the view and import workers after a failed read.
const (
	// hostAwayRetry caps the backoff while the relay says the machine's
	// host is away: a short gap (a dropped room socket) ends within it,
	// and its first steps (250 ms, 500 ms) stay. It holds for the first
	// hostAwayFast of an away period; then the backoff grows again, so a
	// machine away for hours costs few requests.
	hostAwayRetry = time.Second
	hostAwayFast  = time.Minute
	// viewMute is when a gap mutes the machine; before it, a view's backoff
	// stays at most viewGraceMax, so a machine that comes back within it is
	// read again within that.
	viewMute     = 30 * time.Second
	viewGraceMax = 2 * time.Second
)

// wakeC is the channel that the next wake closes, or nil.
func (s *Service) wakeC() <-chan struct{} {
	if s.fed.Wake == nil {
		return nil
	}
	return s.fed.Wake()
}

// pause waits d, until ctx ends, or until wake closes: a wake from
// sleep or a network change reads again at once.
func pause(ctx context.Context, d time.Duration, wake <-chan struct{}) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wake:
	case <-t.C:
	}
}

// failureLog tells a worker which failures in a row to log: the first, and
// each whose diagnosis, the text the log shows, differs from the one
// before. An error's own text carries addresses and ports that change at
// each try, so it is not compared.
type failureLog struct {
	last   federation.Diagnosis
	failed bool
}

// changed reports whether err starts a new state to log.
func (l *failureLog) changed(err error) bool {
	d := federation.Diagnose(err)
	if l.failed && d == l.last {
		return false
	}
	l.last, l.failed = d, true
	return true
}

// ok ends the failures in a row: the next one is logged.
func (l *failureLog) ok() { l.failed = false }

// linkRetry is a worker's wait after each failure in a row.
type linkRetry struct {
	base, max time.Duration
	// graceMax, when set, caps the wait while the gap is younger than
	// viewMute.
	graceMax time.Duration
	next     time.Duration
	gap      time.Time
	away     time.Time
}

// failed returns the wait after err at now.
func (r *linkRetry) failed(err error, now time.Time) time.Duration {
	if r.gap.IsZero() {
		r.gap = now
	}
	wait := max(r.next, r.base)
	if r.graceMax > 0 && now.Sub(r.gap) < viewMute {
		wait = min(wait, r.graceMax)
	}
	if federation.HostAway(err) {
		if r.away.IsZero() {
			r.away = now
		}
		if now.Sub(r.away) < hostAwayFast {
			wait = min(wait, hostAwayRetry)
		}
	} else {
		r.away = time.Time{}
	}
	r.next = min(2*wait, r.max)
	return wait
}

// ok ends the gap.
func (r *linkRetry) ok() { r.next, r.gap, r.away = 0, time.Time{}, time.Time{} }
