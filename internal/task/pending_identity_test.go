package task

import (
	"fmt"
	"testing"
)

// More than a page of later ones that ended and a long activity history.
func TestOldPendingRequestsOutliveLaterOnes(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tk := f.delegate("k1", "work")
	ses := f.session(tk)
	a := f.start(ses)
	approval := func(hostID string) Observation {
		return Observation{Kind: ObsApproval, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: hostID,
			ToolCall: raw(map[string]string{"toolCallId": "c-" + hostID, "name": "Bash"}),
			Options:  raw([]map[string]string{{"optionId": "allow", "kind": "allow_once"}}), Request: raw(map[string]any{})}}
	}
	f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: "que_old", Mode: "form", Message: "Old?"})
	f.observe(ses, approval("apr_old"))
	for i := range pageSize + 20 {
		q, p := fmt.Sprintf("que_%d", i), fmt.Sprintf("apr_%d", i)
		f.ask(ses, a, ObsQuestion, ObservedQuestion{HostID: q, Mode: "form", Message: "Later?"})
		f.ask(ses, a, ObsQuestionWithdrawn, ObservedQuestion{HostID: q, By: "adapter"})
		f.observe(ses, approval(p), Observation{Kind: ObsApprovalWithdrawn, Turn: f.turnOf(a), Approval: &ObservedApproval{HostID: p}},
			Observation{Kind: ObsActivity, Turn: f.turnOf(a), Line: "output " + q})
	}
	qs, more, err := f.s.Questions(f.ctx, "orig", 0, false)
	if err != nil || more || len(qs) != 1 || qs[0].Message != "Old?" {
		t.Fatalf("questions = %d %+v, more %v, %v", len(qs), qs, more, err)
	}
	as, more, err := f.s.Approvals(f.ctx, "", 0, false)
	if err != nil || more || len(as) != 1 {
		t.Fatalf("approvals = %d, more %v, %v", len(as), more, err)
	}
	f.state(tk.ID, InputRequired+"/"+ReasonApproval)
	if w, err := f.s.WaitingQuestions(f.ctx, "orig", []string{tk.ID}); err != nil || w[tk.ID].First() != qs[0].ID {
		t.Fatalf("waiting = %v %v", w, err)
	}
}
