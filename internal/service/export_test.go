package service

// What the review probes of the usage view need from this package
// (usage_view_probe_test.go, package service_test): the real size fit of
// the federation document and the real merge. They are in an external
// test package because the view's package imports this one.

// FitLinkUsageForTest is the usage route's fit: it bounds the answer and
// gives the document as it is sent.
var FitLinkUsageForTest = fitLinkUsage

// FillSumForTest gives a sum every member at a large value.
var FillSumForTest = fillSum

// BoundDaysForTest cuts an answer's day series to its newest n days, as
// the size fit does.
func BoundDaysForTest(a *UsageAnswer, n int) {
	for _, g := range a.groupings() {
		if g.groups == &a.Days.Groups {
			g.order()
			g.cutTo(n, "size")
			slicesReverse(*g.groups)
		}
	}
}

func slicesReverse(g []UsageGroup) {
	for i, j := 0, len(g)-1; i < j; i, j = i+1, j-1 {
		g[i], g[j] = g[j], g[i]
	}
}

// MergeForTest is the owner's merge of the machines' own answers, with
// the merged answer's bound, in the named zone.
func MergeForTest(by, zone string, answers ...UsageAnswer) UsageAnswer {
	out := UsageAnswer{By: by, Zone: zone, Coverage: UsageCoverageComplete}
	var parts []peerUsage
	for i := range answers {
		parts = append(parts, peerUsage{machine: answers[i].Machines[0], answer: &answers[i]})
		if answers[i].Delegation != nil {
			out.Delegation = &UsageDelegation{}
		}
	}
	mergeBounded(&out, parts, 0)
	return out
}

// SetActivityBudgetForTest sets the limit of kept activity bytes.
func (s *Service) SetActivityBudgetForTest(n int64) { s.activityBudget = n }
