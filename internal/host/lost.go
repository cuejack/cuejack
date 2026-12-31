package host

import (
	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// An adapter can live on after its agent process ended. Then it serves the
// session no more, and the host treats it as lost (host-stop.md).

// agentLostLocked reports whether a prompt's error says that the adapter lost
// the session: ACP's own answer for a session it does not hold, or the text
// the session's plugin knows. A generic profile asks the plugin that
// recognizes its agent.
func (h *Host) agentLostLocked(e *acp.RPCError) bool {
	if e.SessionNotFound(h.st.ACPSessionID) {
		return true
	}
	for _, name := range h.plugins.HostedNames() {
		p, _ := h.plugins.Hosted(name)
		if name != h.prof.Provider {
			r, ok := p.(harness.AgentRecognizer)
			if h.prof.Provider != "" || !ok || h.st.AgentInfo == nil || !r.RecognizesAgent(h.st.AgentInfo.Name) {
				continue
			}
		}
		if r, ok := p.(harness.LossReader); ok && r.AgentLost(e.Code, e.Message, e.Data) {
			return true
		}
	}
	return false
}

// stopLost stops adapter p, whose agent was gone when it answered turn n's
// prompt, by the one stop. Without that stop's evidence the turn is uncertain
// as after any other, and the answer is "". Else it is the turn's harness
// error: what the originator can know and do.
func (h *Host) stopLost(p *adapterProc, n int) string {
	h.admit.Lock()
	defer h.admit.Unlock()
	stopped := h.stopAdapter(p)
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.st.Turn(n)
	if h.stopping || t.Verdict != "" {
		return "" // the next host's recovery, or one that ran first
	}
	if !stopped {
		_ = h.adapterLostLocked(t, false)
		return ""
	}
	line := "Its agent process had ended, so this message did not get a normal answer. "
	if h.flushActivityLocked() == nil && len(t.Activity) > 0 || t.ReportSeq > 0 {
		line += "Look at what it did before you send it again: "
	} else {
		line += "Cuejack recorded no text, tool call or report for it, but cannot rule work out: "
	}
	return line + "the next message starts it with its memory."
}
