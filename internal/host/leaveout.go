package host

import "github.com/cuejack/cuejack/internal/harness"

// The owner's leave-out list (harness.LeavesOut;
// docs/modules/harness-leave-out.md). The daemon sends the provider's list with
// each prompt and pre-wake; the host gives the newest one it has to the
// provider's plugin at each adapter start, which resolves what that start
// applies, never to a running adapter. The session record journals the list and
// the result. A host that starts an adapter with no list sent (recovery at
// start) uses the list journaled last. The host does not interpret the list.

// offerLeaveOutLocked keeps a list the daemon sent for the next adapter
// start; nil (a daemon that sends none) keeps the one before.
func (h *Host) offerLeaveOutLocked(l *harness.LeaveOut) {
	if l != nil {
		v := l.Sorted()
		h.leaveOut = &v
	}
}

// nextLeaveOutLocked is the list the next adapter start resolves: the
// newest one sent, else the one journaled last; empty for a provider
// whose plugin cannot leave anything out.
func (h *Host) nextLeaveOutLocked() harness.LeaveOut {
	if _, ok := h.plugins.LeavesOutFor(h.prof.Provider); !ok {
		return harness.LeaveOut{}
	}
	if h.leaveOut != nil {
		return *h.leaveOut
	}
	if h.st.LeaveOut != nil {
		return *h.st.LeaveOut
	}
	return harness.LeaveOut{}
}

// leaveOutRecord is what adapter p's session record journals: the list
// it started with and what its plugin applied; both nil for a provider
// that takes none.
func leaveOutRecord(p *adapterProc) (*harness.LeaveOut, *harness.LeftOut) {
	if p.leftOut == nil {
		return nil, nil
	}
	wish := p.wish
	return &wish, p.leftOut
}

// leaveOutNoteLocked is the line the adapter's first prompt carries when it
// applied entries; "" after that, so each adapter start tells the agent once.
func (h *Host) leaveOutNoteLocked(p *adapterProc) string {
	if p.toldLeaveOut || p.leftOut == nil {
		return ""
	}
	return p.leftOut.Applied.Line()
}
