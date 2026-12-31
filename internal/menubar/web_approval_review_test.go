package menubar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/service"
)

// The menu bar page's approval review, with the real embedded script on a
// synthetic DOM.
func TestWebApprovalReview(t *testing.T) {
	node := webNode(t)
	now := time.Now()
	s := homeCanvas(now)
	approval := service.StatusApproval{ID: "apr_g", TaskID: "task_m5", Summary: "Bash", Detail: "command: make race", AgentAnswers: true,
		Options: []service.StatusOption{{ID: "always", Name: "Always allow make", Kind: "allow_always"}, {ID: "yes", Name: "Yes", Kind: "allow_once"}, {ID: "no", Name: "No", Kind: "reject_once"}}}
	s.Approvals = []service.StatusApproval{approval}
	for i, w := range s.Repositories[0].Workspaces {
		if w.ID != "wsp_mod" {
			continue
		}
		s.Repositories[0].Workspaces[i].Agents[0].Tasks[0].State = "input-required"
		s.Repositories[0].Workspaces[i].Agents[0].Tasks[0].Reason = "approval"
	}
	write := func(name string, m Model) string {
		t.Helper()
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	empty := write("empty.json", shapeAt(plugins, s, now))
	s.Repositories = append(s.Repositories, service.StatusRepository{Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceLocal, Lobby: true, Path: "/Users/owner/.claude",
		Agents: []service.StatusAgent{{Handle: "claude-cli-1d1d1d", Kind: "session", Harness: "claude", Status: "idle"}}}}})
	lobby := write("lobby.json", shapeAt(plugins, s, now))
	if out, err := nodeCommand(node, "web/review-regressions.cjs", empty, "gui-review", lobby).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
