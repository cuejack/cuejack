package host

import (
	"encoding/json"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// tierReader is the provider's plugin when it reads its adapter's account
// notice, else nil: a generic ACP agent has none.
func tierReader(plugins *harness.Registry, provider string) harness.TierReader {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil
	}
	r, _ := h.(harness.TierReader)
	return r
}

// tierLocked offers an extension notification of the adapter p (its method
// begins with "_", as ACP names extensions) to the session's plugin. The
// plugin's account notice sets the host's tier and counts it, for hello; any
// other notification changes nothing. Nothing of it is journaled: the tier is
// live state, which a journal replay or a late import would bring back out of
// order.
func (h *Host) tierLocked(p *adapterProc, method string, params json.RawMessage) {
	if p.tierOf == nil || !strings.HasPrefix(method, "_") {
		return
	}
	if tier, ok := p.tierOf.Tier(method, params); ok {
		h.tier, h.tierSeq = tier, h.tierSeq+1
	}
}
