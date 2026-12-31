package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/owntest"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/limitsview/limitstest"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/usageview/viewtest"
)

// fourth is a harness that no core package knows.
type fourth struct{ owntest.Plugin }

func (fourth) Name() string { return "fourth" }
func (fourth) Display() harness.Display {
	return harness.Display{Name: "Fourth Agent", Short: "Fourth", Logo: harness.Logo{Fill: "#123456", D: "M2 2h20v20z"}, ShortModel: harness.ModelFamilies("vendor-", "nova")}
}

// A new harness is a plugin and nothing else: its name, mark and model show on
// the menu bar's page and in the phone's views, tables and assets. A harness
// that no plugin names shows its key and its initial.
func TestNewHarnessNeedsOnlyItsPlugin(t *testing.T) {
	plugins, err := harness.NewRegistry(fourth{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Minute).Format(time.RFC3339Nano)
	model := menubar.Shape(plugins, service.Status{Complete: true, Repositories: []service.StatusRepository{{Repository: "/r/.git", Kind: service.RepositoryGit,
		Workspaces: []service.StatusWorkspace{{Kind: service.WorkspaceWorktree, ID: "w", Name: "w", Path: "/r/w", Branch: "b", Agents: []service.StatusAgent{
			{Handle: "fourth-1", Kind: task.KindSession, Harness: "fourth", Status: "idle"},
			{Handle: "stranger-1", Kind: task.KindSession, Harness: "stranger", Status: "idle"},
			{Handle: "x-1", RecordedName: task.RecordedName{Name: "w"}, Kind: "executor", Harness: "fourth", Model: "vendor-nova-3-1", Status: "working", Originator: "fourth-1",
				Tasks: []service.StatusTask{{TaskID: "t", State: "working", Title: "Fix it", CreatedAt: at, UpdatedAt: at}}},
		}}}}}})
	agents := model.Presentation.Repositories[0].Workspaces[0]
	if a := agents.Agents; a[0].HarnessName != "Fourth Agent" || a[1].HarnessName != "stranger" || a[2].Label != "Fourth Agent · nova 3.1" {
		t.Errorf("agents: %q, %q, %q", a[0].HarnessName, a[1].HarnessName, a[2].Label)
	}
	if agents.Card == nil || len(agents.Card.Rows) != 1 || agents.Card.Rows[0].Model != "nova 3.1" || !strings.HasPrefix(agents.Card.Rows[0].Card.Label, "Fourth Agent task, ") {
		t.Errorf("the task's row: %+v", agents.Card)
	}

	reading := func(provider string) service.Reading {
		return service.Reading{Provider: provider, ObservedAt: at, Windows: []harness.UsageWindow{{ID: "w", Label: "week", UsedPercent: 5}}}
	}
	doc := limitsview.Shape([]service.ReadingsPart{{Machine: service.UsageMachine{ID: "m", Name: "Mac", State: service.UsageAnswered},
		Readings: &service.Readings{Readings: []service.Reading{reading("fourth"), reading("stranger")}}}}, 1, now, &limitstest.Reader{Names: plugins})
	model.Limits = &menubar.LimitsView{Read: true}
	for _, a := range doc.Accounts {
		model.Limits.Cards = append(model.Limits.Cards, menubar.LimitCard{Provider: a.Provider, Name: a.Name, Windows: []menubar.LimitMeter{}, Top: menubar.LimitTop{Window: -1}})
	}
	usage, err := usageview.Read(t.Context(), &viewtest.Reader{Rows: viewtest.Base(), Names: plugins, Edit: func(a *service.UsageAnswer) {
		if len(a.Groups) > 1 {
			a.Groups[0].Key, a.Groups[1].Key = "fourth", "stranger"
		}
	}}, usageview.Selection{Period: usageview.PeriodToday, By: service.UsageByHarness}, 0, viewtest.Now)
	if err != nil || len(usage.Groups) < 2 || usage.Groups[0].Name != "Fourth Agent" || usage.Groups[1].Name != "stranger" {
		t.Errorf("usage: %v %+v", err, usage.Groups)
	}

	page, err := os.ReadFile(logoPage)
	if err != nil {
		t.Fatal(err)
	}
	if page, err = pageWithLogos(page, plugins); err != nil {
		t.Fatal(err)
	}
	t.Run("phone", func(t *testing.T) {
		files := phoneLogoFiles(plugins)
		if s := string(files[phoneLogos]); !strings.Contains(s, `"fourth": HarnessLogo(asset: "harness-fourth", label: "Fourth Agent", template: false),`) {
			t.Error(s)
		}
		if s := string(files[filepath.Join(logoAssets, "harness-fourth.imageset", "fourth.svg")]); !strings.Contains(s, `fill="#123456" fill-rule="evenodd" d="M2 2h20v20z"`) {
			t.Error(s)
		}
	})
	t.Run("page", func(t *testing.T) {
		testenv.ChildInputs(t, "../menubar/web")
		node, err := exec.LookPath("node")
		if err != nil {
			t.Skip("the page scripts need Node.js")
		}
		raw, err := json.Marshal(model)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for name, b := range map[string][]byte{"index.html": page, "model.json": raw} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(node, "../menubar/web/harness.test.cjs", filepath.Join(dir, "index.html"), filepath.Join(dir, "model.json"))
		cmd.Env = testenv.ChildEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	})
}
