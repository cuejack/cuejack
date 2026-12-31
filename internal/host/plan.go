package host

import (
	"encoding/json"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/plan"
)

// activityPlan also reads pre-typed raw records. A plan lost to the old raw
// limit is unavailable, never an explicitly empty checklist.
func activityPlan(a activity) plan.Snapshot {
	if a.Plan != nil {
		if plan.Validate(*a.Plan) == nil {
			return *a.Plan
		}
		return plan.Invalid()
	}
	items, err := (acp.Update{Kind: "plan", Raw: a.Raw}).Plan()
	if err != nil {
		return plan.Invalid()
	}
	return plan.Bound(items)
}

// ActivityPlan returns the bounded plan of an activity record, including old
// raw journals. Other activity kinds have no observation.
func ActivityPlan(r Record) (*plan.Snapshot, error) {
	if r.Type != RecActivity {
		return nil, nil
	}
	var a activity
	if err := json.Unmarshal(r.Data, &a); err != nil {
		return nil, err
	}
	if a.Kind != "plan" {
		return nil, nil
	}
	p := activityPlan(a)
	return &p, nil
}
