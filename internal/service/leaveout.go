package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// The owner's leave-out list (hostedLeaveOut; docs/modules/harness-leave-out.md):
// the plugins and MCP servers of the owner's harness configuration that
// hosted sessions of one provider do not load. Only the owner changes it
// (UpdateSettings); the agents' views show it on a context's options.

// leaveOutPatch checks each provider's new list and gives it as the
// ledger stores it: the provider's plugin must take a list
// (harness.LeavesOut), and checks its entries; a name the owner's harness
// does not have is no error. An empty list removes the provider's entry.
func leaveOutPatch(plugins *harness.Registry, in map[string]harness.LeaveOut) (map[string]json.RawMessage, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := map[string]json.RawMessage{}
	for provider, l := range in {
		plugin, ok := plugins.LeavesOutFor(provider)
		if !ok {
			return nil, fail(InvalidArgument, "provider "+quote(provider)+" cannot leave out plugins or MCP servers: its plugin does not apply such a list. A generic ACP profile has no provider, so the list has no effect on it.")
		}
		if err := l.Check(); err != nil {
			return nil, fail(InvalidArgument, "hostedLeaveOut "+provider+": "+err.Error())
		}
		if err := plugin.CheckLeaveOut(l); err != nil {
			return nil, fail(InvalidArgument, "hostedLeaveOut "+provider+": "+err.Error())
		}
		if l.Empty() {
			out[provider] = json.RawMessage(`""`)
			continue
		}
		b, err := json.Marshal(l.Sorted())
		if err != nil {
			return nil, translate(err, messages{})
		}
		out[provider] = b
	}
	return out, nil
}

// leftOut is what a session's last adapter start did with the list, as a
// context's options show it: nil before any start of a capable provider,
// when it named nothing, or when this build cannot read it.
func leftOut(raw json.RawMessage) *harness.LeftOut {
	var l harness.LeftOut
	if len(raw) == 0 || json.Unmarshal(raw, &l) != nil || (l.Applied.Empty() && len(l.NotApplied) == 0) {
		return nil
	}
	return &l
}

// leaveOutNotApplied gathers, per provider, the entries that the last
// adapter start of an open session did not apply, each entry and reason
// once.
func (s *Service) leaveOutNotApplied(ctx context.Context) (map[string][]harness.NotApplied, error) {
	rows, err := s.store.OpenLeftOut(ctx)
	if err != nil {
		return nil, translate(err, messages{})
	}
	out := map[string][]harness.NotApplied{}
	for _, r := range rows {
		l := leftOut(r.LeftOut)
		if l == nil {
			continue
		}
		for _, n := range l.NotApplied {
			if !slices.Contains(out[r.Provider], n) {
				out[r.Provider] = append(out[r.Provider], n)
			}
		}
	}
	for p := range out {
		slices.SortFunc(out[p], func(a, b harness.NotApplied) int {
			return strings.Compare(a.Kind+"\x00"+a.Name+"\x00"+a.Reason, b.Kind+"\x00"+b.Name+"\x00"+b.Reason)
		})
	}
	return out, nil
}
