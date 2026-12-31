package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

const groupsText = `# test groups
layers:
  - top
  - mid
  - low
components:
  front:
    label: Front
    layer: top
    kind: frontend
    about: The front.
    packages:
      - cmd/app
  core:
    label: Core
    layer: mid
    about: The core.
    packages:
      - internal/core
      - internal/core/sub
  store:
    label: Store
    layer: low
    kind: database
    about: The store.
    packages:
      - internal/store
`

const modulesText = `# test map
modules:
  app:
    doc: docs/modules/app.md
    files:
      - cmd/app/main.go
    tests:
      - cmd/app/main_test.go
  core:
    doc: docs/modules/core.md
    files:
      - internal/core/a.go
      - internal/core/sub/b.go
      - internal/store/c.go
  core-split:
    prefix: core
    doc: docs/modules/core-split.md
    tests:
      - internal/core/a_test.go
  lonely:
    doc: docs/modules/lonely.md
`

func testGraph() map[string][]string {
	return map[string][]string{
		"cmd/app":           {"fmt", "internal/core", "internal/core/sub", "internal/store"},
		"internal/core":     {"internal/core/sub", "internal/store", "os"},
		"internal/core/sub": {"internal/store"},
		"internal/store":    nil,
	}
}

func build(t *testing.T, groups string, graph map[string][]string) (*Map, error) {
	t.Helper()
	g, err := ParseGroups(groups)
	if err != nil {
		t.Fatal(err)
	}
	mods, err := ParseModules(modulesText)
	if err != nil {
		t.Fatal(err)
	}
	return Build(g, mods, graph)
}

func TestArchitectureMapFromGroupsModulesAndImports(t *testing.T) {
	m, err := build(t, groupsText, testGraph())
	if err != nil {
		t.Fatal(err)
	}
	wantEdges := []Edge{{"front", "core", 2, Down}, {"front", "store", 1, Down}, {"core", "store", 2, Down}}
	if len(m.Edges) != len(wantEdges) {
		t.Fatalf("edges %+v, want %+v", m.Edges, wantEdges)
	}
	for i, e := range wantEdges {
		if m.Edges[i] != e {
			t.Fatalf("edge %d = %+v, want %+v", i, m.Edges[i], e)
		}
	}
	// A module is under every component that holds one of its files; a
	// module without files takes its prefix module's components.
	if got := strings.Join(m.Modules["core"], ","); got != "core,core-split" {
		t.Errorf("core modules %q", got)
	}
	if got := strings.Join(m.Modules["store"], ","); got != "core,core-split" {
		t.Errorf("store modules %q", got)
	}
	if got := strings.Join(m.Unplaced, ","); got != "lonely" {
		t.Errorf("unplaced %q", got)
	}
	text := m.Text()
	for _, want := range []string{"### Core (core)", "- Packages: internal/core, internal/core/sub", "| front | core | 2 |", "Modules in no component", "lonely"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	// The same inputs give the same bytes.
	for range 5 {
		again, err := build(t, groupsText, testGraph())
		if err != nil {
			t.Fatal(err)
		}
		if again.Text() != text {
			t.Fatal("the text map differs between runs")
		}
	}
}

func TestArchitectureMapRefusesUngroupedPackages(t *testing.T) {
	graph := testGraph()
	graph["internal/extra"] = nil
	if _, err := build(t, groupsText, graph); err == nil || !strings.Contains(err.Error(), "package internal/extra is in no component") {
		t.Fatalf("an ungrouped package: %v", err)
	}
	gone := testGraph()
	delete(gone, "internal/core/sub")
	if _, err := build(t, groupsText, gone); err == nil || !strings.Contains(err.Error(), "names internal/core/sub, which is no package") {
		t.Fatalf("a grouped package that is gone: %v", err)
	}
	twice := strings.Replace(groupsText, "      - internal/store\n", "      - internal/store\n      - internal/core\n", 1)
	if _, err := build(t, twice, testGraph()); err == nil || !strings.Contains(err.Error(), "package internal/core is in core and store") {
		t.Fatalf("a package in two components: %v", err)
	}
	if _, err := ParseGroups("layers:\n  - a\ncomponents:\n  x:\n    label: X\n    layer: b\n    packages:\n      - p\n"); err == nil {
		t.Fatal("a layer not in layers: was accepted")
	}
	if _, err := ParseGroups("layers:\n  - a\ncomponents:\n  x:\n    label: X\n    packages:\n      - p\n"); err == nil {
		t.Fatal("a component without a layer was accepted")
	}
	if _, err := ParseGroups("components:\n  x:\n    label: X\n    colour: red\n"); err == nil {
		t.Fatal("an unknown line was accepted")
	}
	if _, err := ParseGroups("layers:\n  - a\ncomponents:\n  x:\n    label: X\n    layer: a\n    kind: castle\n    packages:\n      - a\n"); err == nil {
		t.Fatal("an unknown kind was accepted")
	}
}

func TestArchifyCandidates(t *testing.T) {
	m, err := build(t, groupsText, testGraph())
	if err != nil {
		t.Fatal(err)
	}
	repo := &Repository{URL: "https://example.invalid/r.git", LinkMode: "local-only", Revision: strings.Repeat("a", 40),
		Dirs: map[string]bool{"cmd/app": true, "internal/core": true, "internal/store": true}}
	files := m.Archify(repo)
	if len(files) != 4 {
		t.Fatalf("candidates %d, want the overview and 3 drill-downs", len(files))
	}
	id := regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)
	for name, data := range files {
		var c candidate
		if err := json.Unmarshal(data, &c); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.Meta.Output != name+".html" || c.Meta.Repository == nil || c.Meta.Repository.Revision != repo.Revision {
			t.Errorf("%s: meta %+v", name, c.Meta)
		}
		ids := map[string]bool{}
		for _, n := range c.Components {
			if !id.MatchString(n.ID) || ids[n.ID] {
				t.Errorf("%s: bad or repeated id %q", name, n.ID)
			}
			ids[n.ID] = true
			if len(n.Explanation) > maxExplanation || len(n.Sources) > maxSources {
				t.Errorf("%s: %s over the viewer's limits", name, n.ID)
			}
			for _, s := range n.Sources {
				if !repo.Dirs[s.Path] {
					t.Errorf("%s: %s links %s, which is not at the revision", name, n.ID, s.Path)
				}
			}
		}
		for _, e := range c.Connections {
			if !ids[e.From] || !ids[e.To] {
				t.Errorf("%s: edge %+v names a missing node", name, e)
			}
		}
		if name != "index" && c.Meta.ParentHref != "index.html" {
			t.Errorf("%s: no way back to the overview", name)
		}
	}
	var overview candidate
	_ = json.Unmarshal(files["index"], &overview)
	if len(overview.Components) != 3 || overview.Components[1].Href != "core.html" {
		t.Errorf("overview %+v", overview)
	}
	// Each layer is a row, top to bottom, centred; the last layer's
	// edges are not drawn, so front draws its edge to core and core none.
	for i, n := range overview.Components {
		if want := []int{overviewMargin, overviewMargin + i*(overviewHeight+overviewGapY)}; fmt.Sprint(n.Pos) != fmt.Sprint(want) {
			t.Errorf("%s at %v, want %v", n.ID, n.Pos, want)
		}
	}
	if len(overview.Connections) != 1 || overview.Connections[0] != (connection{From: "front", To: "core", Width: 1.5}) {
		t.Errorf("overview edges %+v", overview.Connections)
	}
	if !strings.Contains(overview.Components[0].Explanation, "Imports: core 2, store 1") {
		t.Errorf("the overview node does not name its imports: %q", overview.Components[0].Explanation)
	}
	var core candidate
	_ = json.Unmarshal(files["core"], &core)
	text := string(files["core"])
	for _, want := range []string{`"from": "p-internal-core",`, `"to": "c-store"`, `"front 2"`} {
		if !strings.Contains(text, want) {
			t.Errorf("core drill-down lacks %s:\n%s", want, text)
		}
	}
}

func TestExplanationCutKeepsItsBound(t *testing.T) {
	var items []string
	for range 300 {
		items = append(items, "a-module-name")
	}
	got := explain("About.", "Modules", items)
	if len(got) > maxExplanation || !strings.Contains(got, "more") {
		t.Fatalf("cut %d bytes: %q", len(got), got[len(got)-40:])
	}
}

func TestOverviewDrawsTheMainEdgesAndMarksUpwardOnes(t *testing.T) {
	graph := testGraph()
	graph["cmd/app2"] = []string{"internal/core", "internal/store"}
	graph["internal/store"] = []string{"cmd/app"}
	groups := strings.Replace(groupsText, "      - cmd/app\n", "      - cmd/app\n      - cmd/app2\n", 1)
	m, err := build(t, groups, graph)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range m.Edges {
		dirs = append(dirs, fmt.Sprintf("%s>%s:%d:%s", e.From, e.To, e.Count, e.Dir))
	}
	if got := strings.Join(dirs, " "); got != "front>core:3:down front>store:2:down core>store:2:down store>front:1:up" {
		t.Fatalf("edges %s", got)
	}
	var main []string
	for _, e := range m.MainEdges() {
		main = append(main, e.From+">"+e.To)
	}
	// front's heaviest downward edge not into the last layer, core has
	// only an edge into the last layer, and the upward edge.
	if got := strings.Join(main, " "); got != "front>core store>front" {
		t.Fatalf("main edges %s", got)
	}
	text := m.Text()
	for _, want := range []string{"1. top: front", "- Layer: mid", "| store | front | 1 | up | drawn |", "| front | store | 2 | down |  |"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	var overview candidate
	if err := json.Unmarshal(m.Archify(nil)["index"], &overview); err != nil {
		t.Fatal(err)
	}
	want := []connection{{From: "front", To: "core", Width: 2}, {From: "store", To: "front", Variant: "dashed", Width: 1}}
	if len(overview.Connections) != 2 || overview.Connections[0] != want[0] || overview.Connections[1] != want[1] {
		t.Fatalf("overview edges %+v, want %+v", overview.Connections, want)
	}
}

// A row of one component beside rows of two and three is centred on the
// same vertical line, to the half column.
func TestOverviewRowsShareTheirCentre(t *testing.T) {
	groups := `layers:
  - one
  - two
  - three
components:
  a:
    label: A
    layer: one
    about: A.
    packages:
      - p/a
  b:
    label: B
    layer: two
    about: B.
    packages:
      - p/b
  c:
    label: C
    layer: two
    about: C.
    packages:
      - p/c
  d:
    label: D
    layer: three
    about: D.
    packages:
      - p/d
  e:
    label: E
    layer: three
    about: E.
    packages:
      - p/e
  f:
    label: F
    layer: three
    about: F.
    packages:
      - p/f
`
	g, err := ParseGroups(groups)
	if err != nil {
		t.Fatal(err)
	}
	graph := map[string][]string{"p/a": nil, "p/b": nil, "p/c": nil, "p/d": nil, "p/e": nil, "p/f": nil}
	m, err := Build(g, nil, graph)
	if err != nil {
		t.Fatal(err)
	}
	var overview candidate
	if err := json.Unmarshal(m.Archify(nil)["index"], &overview); err != nil {
		t.Fatal(err)
	}
	if overview.Layout != nil {
		t.Fatalf("the overview has a layout %v; it is placed by coordinates", overview.Layout)
	}
	rows := map[int][]int{}
	for _, n := range overview.Components {
		rows[n.Pos[1]] = append(rows[n.Pos[1]], n.Pos[0])
	}
	if len(rows) != 3 {
		t.Fatalf("rows %v", rows)
	}
	step := overviewWidth + overviewGapX
	var centres []int
	for _, xs := range rows {
		for i := 1; i < len(xs); i++ {
			if xs[i]-xs[i-1] != step {
				t.Fatalf("a row's nodes are %v apart, want %d", xs, step)
			}
		}
		centres = append(centres, (xs[0]+xs[len(xs)-1]+overviewWidth)/2)
	}
	for _, c := range centres[1:] {
		if c != centres[0] {
			t.Fatalf("row centres %v differ", centres)
		}
	}
}

// A barrier fails on a direct import, one through another package and one of
// a package below, with the chain; also when it names no package.
func TestBarrierNamesTheChainThatBreaksIt(t *testing.T) {
	bar := []barrier{{"rc", "menubar"}}
	for name, c := range map[string]struct {
		graph map[string][]string
		want  string
	}{
		"clean":    {map[string][]string{"rc": {"view"}, "view": {"rc"}, "menubar": {"view"}, "menubarx": nil}, ""},
		"direct":   {map[string][]string{"rc": {"menubar", "view"}, "view": {"menubar"}, "menubar": nil}, "rc must not reach menubar: rc -> menubar"},
		"indirect": {map[string][]string{"rc": {"view"}, "view": {"menubar"}, "menubar": nil}, "rc must not reach menubar: rc -> view -> menubar"},
		"below":    {map[string][]string{"rc": {"menubar/appkit"}, "menubar": nil, "menubar/appkit": nil}, "rc must not reach menubar: rc -> menubar/appkit"},
		"renamed":  {map[string][]string{"rc": nil}, "mustNotReach names menubar, which is no package"},
	} {
		got := ""
		if err := checkReach(c.graph, bar); err != nil {
			got = err.Error()
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
