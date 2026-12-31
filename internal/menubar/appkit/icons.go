package appkit

import "time"

// Data changes are immediate; independent appearance changes are sampled at
// most once a second, and at once after a move of the item's window
// (resample). Unchanged event iterations do no native icon work.
type iconRefresh struct {
	state string
	next  time.Time
}

func (r *iconRefresh) due(now time.Time, state string) bool {
	if state == r.state && now.Before(r.next) {
		return false
	}
	r.state, r.next = state, now.Add(time.Second)
	return true
}

// resample makes the next check due.
func (r *iconRefresh) resample() { r.next = time.Time{} }

// statusImage selects the brand master. Template images follow macOS tinting;
// needs-you uses separate artwork so its orange badge keeps its color.
func statusImage(state string, dark bool) (name string, template bool) {
	name = "menubar-" + state
	if state == "needs-you" && dark {
		name += "-dark"
	}
	return name, state != "needs-you"
}
