package executor

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cuejack/cuejack/internal/harness"
)

// leaveOut is the owner's leave-out list now for a provider
// (hostedLeaveOut). It is nil for a provider whose plugin cannot leave
// anything out, and an empty list when the owner named nothing, so a
// removed list applies too. A stored list this build cannot read is not
// sent.
func (d *driver) leaveOut(ctx context.Context, provider string) (*harness.LeaveOut, error) {
	plugin, ok := d.opt.Plugins.LeavesOutFor(provider)
	if !ok {
		return nil, nil
	}
	settings, err := d.store.Settings(ctx)
	if err != nil {
		return nil, err
	}
	var l harness.LeaveOut
	if raw := settings.HostedLeaveOut[provider]; len(raw) > 0 {
		err := json.Unmarshal(raw, &l)
		if err == nil {
			err = l.Check()
		}
		if err == nil {
			err = plugin.CheckLeaveOut(l)
		}
		if err != nil {
			d.report("leave-out "+provider, fmt.Errorf("the owner's hostedLeaveOut list for %s is not applied: %v", provider, err))
			return nil, nil
		}
	}
	d.report("leave-out "+provider, nil)
	l = l.Sorted()
	return &l, nil
}
