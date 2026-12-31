package rc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestNotCoveredOnlyWhenItMatters(t *testing.T) {
	t.Parallel()
	down := `Cuejack cannot list the codex sessions in /h. The shared Codex app-server did not answer.`
	cut := "More approvals wait. This snapshot shows the first 100."
	st := service.Status{NotCovered: []string{down, cut}, Unlisted: []service.StatusUnlisted{{Line: 0, Handles: []string{}, Harness: "codex", Places: []string{"/h"}}}}
	if got := shownNotCovered(ownerview.Shape(plugins, st).Presentation); len(got) != 1 || got[0] != cut {
		t.Fatalf("%q", got)
	}
	st.Unlisted[0].Handles = []string{"codex-1"}
	if got := shownNotCovered(ownerview.Shape(plugins, st).Presentation); len(got) != 2 || got[0] != down {
		t.Fatalf("%q", got)
	}
	if got := shownNotCovered(ownerview.Shape(plugins, service.Status{}).Presentation); got == nil || len(got) != 0 {
		t.Fatalf("an empty list, never null: %#v", got)
	}
}

// The view's needs are attention.Needs of its records, for every kind:
// the phone's Need you reads them and the face of each one's card, never its
// own copy of the rule. An
// approval a live agent answers, a form question and a task without a
// report are records of the view but no needs.
func TestViewNeedsAreTheSharedSelection(t *testing.T) {
	t.Parallel()
	st := service.Status{
		Approvals: []service.StatusApproval{
			{ID: "apr_agent", AgentAnswers: true},
			{ID: "apr_owner", OwnerOnly: true, AgentAnswers: true},
			{ID: "apr_lost"},
		},
		Questions: []service.StatusQuestion{
			{ID: "q_form", Mode: "form"},
			{ID: "q_url", Mode: "url"},
			{ID: "q_escalated", Mode: "form", Escalated: true},
		},
		Repositories: []service.StatusRepository{{Workspaces: []service.StatusWorkspace{{Agents: []service.StatusAgent{
			{Handle: "ex-1", Tasks: []service.StatusTask{
				{TaskID: "t_noreport", State: task.InputRequired, Reason: task.ReasonNoReport},
				{TaskID: "t_uncertain", State: task.InputRequired, Reason: task.ReasonOwnerResolution, Unresolved: true},
			}},
			{Handle: "ses-1", Prompts: []harness.Prompt{{ID: "p1", Kind: harness.PermissionPrompt}, {ID: "p2", Kind: harness.QuestionPrompt}}},
		}}}}},
		Connections: []service.Connection{{Code: "K7Q-49M"}},
	}
	var got []string
	for _, n := range needs(st) {
		got = append(got, n.Kind+":"+n.ID+":"+n.Handle+"="+n.Face)
	}
	want := "approval:apr_owner:=approval approval:apr_lost:=approval question:q_url:=question question:q_escalated:=question resolve:t_uncertain:=uncertain " +
		"prompt:p1:ses-1=approval prompt:p2:ses-1=question connection:K7Q-49M:=approval"
	if strings.Join(got, " ") != want {
		t.Fatalf("needs:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	// The same selection as attention.Needs, item by item.
	all := attention.Needs(st)
	if len(all) != len(got) {
		t.Fatalf("%d needs, attention.Needs has %d", len(got), len(all))
	}
	// None waits: a list, never null.
	if b, _ := json.Marshal(needs(service.Status{})); string(b) != "[]" {
		t.Fatalf("empty = %s", b)
	}
}
