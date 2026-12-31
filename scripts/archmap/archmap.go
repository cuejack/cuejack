package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// MapPath is the generated text map; GroupsPath and ModulesPath are its
// hand-written inputs.
const (
	MapPath     = "docs/architecture-map.md"
	GroupsPath  = "docs/architecture-groups.yml"
	ModulesPath = "docs/map.yml"
)

// Component is one group of Go packages.
type Component struct {
	ID       string
	Label    string
	Kind     string
	About    string
	Layer    string
	Packages []string
}

// Groups is the grouping file: the layers from top to bottom and the
// components in their order.
type Groups struct {
	Layers     []string
	Components []Component
}

// Module is one docs/map.yml entry: its production files and the module
// whose rule prefix it shares.
type Module struct {
	Name   string
	Prefix string
	Files  []string
}

// Edge counts the package imports from one component to another. Dir
// says where the importer's layer is against the imported one's: down
// (the importer is above), same, or up (against the layer order).
type Edge struct {
	From, To string
	Count    int
	Dir      string
}

// The directions of an edge.
const (
	Down = "down"
	Same = "same"
	Up   = "up"
)

// Map is the architecture map built from its three inputs.
type Map struct {
	Layers     []string
	Components []Component
	// Modules lists each component's modules by name.
	Modules map[string][]string
	// Unplaced lists the modules with no files and no prefix module
	// with files.
	Unplaced []string
	Edges    []Edge
	// Imports holds each package's imports of packages of the module.
	Imports map[string][]string
	// PackageModules lists the modules with a file in each package.
	PackageModules map[string][]string
	owner          map[string]string
}

var kinds = map[string]bool{
	"frontend": true, "backend": true, "database": true, "cloud": true,
	"security": true, "messagebus": true, "external": true,
}

var groupLine = []struct {
	re   *regexp.Regexp
	kind string
}{
	{regexp.MustCompile(`^layers:$`), "layers"},
	{regexp.MustCompile(`^  - ([a-z][a-z0-9]*)$`), "layerName"},
	{regexp.MustCompile(`^components:$`), "components"},
	{regexp.MustCompile(`^    layer: ([a-z][a-z0-9]*)$`), "layer"},
	{regexp.MustCompile(`^  ([a-z][a-z0-9]*):$`), "component"},
	{regexp.MustCompile(`^    label: (.+)$`), "label"},
	{regexp.MustCompile(`^    kind: ([a-z]+)$`), "kind"},
	{regexp.MustCompile(`^    about: (.+)$`), "about"},
	{regexp.MustCompile(`^    packages:$`), "packages"},
	{regexp.MustCompile(`^      - (\S+)$`), "package"},
}

// ParseGroups reads the grouping file.
func ParseGroups(text string) (Groups, error) {
	var g Groups
	var out []Component
	seen := map[string]bool{}
	layers := map[string]bool{}
	inPackages, inLayers := false, false
	for n, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, value := "", ""
		for _, l := range groupLine {
			if m := l.re.FindStringSubmatch(line); m != nil {
				kind = l.kind
				if len(m) > 1 {
					value = m[1]
				}
				break
			}
		}
		if kind == "" {
			return g, fmt.Errorf("%s:%d: unsupported line: %s", GroupsPath, n+1, line)
		}
		switch kind {
		case "layers":
			inLayers = true
			continue
		case "layerName":
			if !inLayers || len(out) > 0 || layers[value] {
				return g, fmt.Errorf("%s:%d: a layer outside layers: or twice", GroupsPath, n+1)
			}
			layers[value] = true
			g.Layers = append(g.Layers, value)
			continue
		case "components":
			inLayers = false
			continue
		}
		if kind != "component" && len(out) == 0 {
			return g, fmt.Errorf("%s:%d: no component before this line", GroupsPath, n+1)
		}
		var c *Component
		if len(out) > 0 {
			c = &out[len(out)-1]
		}
		switch kind {
		case "component":
			if seen[value] {
				return g, fmt.Errorf("%s:%d: component %s twice", GroupsPath, n+1, value)
			}
			seen[value] = true
			out = append(out, Component{ID: value, Kind: "backend"})
			inPackages = false
		case "label":
			c.Label = value
		case "layer":
			if !layers[value] {
				return g, fmt.Errorf("%s:%d: layer %s is not in layers:", GroupsPath, n+1, value)
			}
			c.Layer = value
		case "kind":
			if !kinds[value] {
				return g, fmt.Errorf("%s:%d: unknown kind %s", GroupsPath, n+1, value)
			}
			c.Kind = value
		case "about":
			c.About = value
		case "packages":
			inPackages = true
		case "package":
			if !inPackages {
				return g, fmt.Errorf("%s:%d: a package outside packages:", GroupsPath, n+1)
			}
			c.Packages = append(c.Packages, value)
		}
	}
	for _, c := range out {
		if c.Label == "" || c.Layer == "" || len(c.Packages) == 0 {
			return g, fmt.Errorf("%s: component %s needs a label, a layer and packages", GroupsPath, c.ID)
		}
	}
	g.Components = out
	return g, nil
}

var moduleLine = []struct {
	re   *regexp.Regexp
	kind string
}{
	{regexp.MustCompile(`^  ([a-z-]+):$`), "module"},
	{regexp.MustCompile(`^    prefix: ([a-z]+)$`), "prefix"},
	{regexp.MustCompile(`^    (files|tests):$`), "section"},
	{regexp.MustCompile(`^    doc: \S+$`), "doc"},
	{regexp.MustCompile(`^      - (\S+)$`), "path"},
}

// ParseModules reads docs/map.yml (the subset scripts/check-docs.py
// accepts) for each module's files and prefix.
func ParseModules(text string) ([]Module, error) {
	var out []Module
	section := ""
	for n, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") || line == "modules:" {
			continue
		}
		kind, value := "", ""
		for _, l := range moduleLine {
			if m := l.re.FindStringSubmatch(line); m != nil {
				kind = l.kind
				if len(m) > 1 {
					value = m[1]
				}
				break
			}
		}
		if kind == "" {
			return nil, fmt.Errorf("%s:%d: unsupported line: %s", ModulesPath, n+1, line)
		}
		if kind != "module" && len(out) == 0 {
			return nil, fmt.Errorf("%s:%d: no module before this line", ModulesPath, n+1)
		}
		switch kind {
		case "module":
			out = append(out, Module{Name: value})
			section = ""
		case "prefix":
			out[len(out)-1].Prefix = value
		case "section":
			section = value
		case "path":
			if section == "files" {
				out[len(out)-1].Files = append(out[len(out)-1].Files, value)
			}
		}
	}
	return out, nil
}

// Build joins the groups, the modules and the import graph (each package
// of the module with its imports, any import path) into the map. It fails
// when a package is in no group, in two, or a group names a package that
// does not exist, and when a module file is in no package.
func Build(g Groups, modules []Module, graph map[string][]string) (*Map, error) {
	groups := g.Components
	m := &Map{
		Layers:         g.Layers,
		Components:     groups,
		Modules:        map[string][]string{},
		Imports:        map[string][]string{},
		PackageModules: map[string][]string{},
		owner:          map[string]string{},
	}
	var problems []string
	for _, c := range groups {
		for _, p := range c.Packages {
			if prev, ok := m.owner[p]; ok {
				problems = append(problems, fmt.Sprintf("package %s is in %s and %s", p, prev, c.ID))
				continue
			}
			m.owner[p] = c.ID
			if _, ok := graph[p]; !ok {
				problems = append(problems, fmt.Sprintf("component %s names %s, which is no package", c.ID, p))
			}
		}
	}
	for _, p := range sortedKeys(graph) {
		if _, ok := m.owner[p]; !ok {
			problems = append(problems, fmt.Sprintf("package %s is in no component of %s", p, GroupsPath))
		}
		var own []string
		for _, imp := range graph[p] {
			if _, ok := graph[imp]; ok {
				own = append(own, imp)
			}
		}
		sort.Strings(own)
		m.Imports[p] = dedupe(own)
	}

	byName := map[string]Module{}
	for _, mod := range modules {
		byName[mod.Name] = mod
	}
	componentsOf := func(mod Module) []string {
		set := map[string]bool{}
		for _, f := range mod.Files {
			p := packageOf(f, graph)
			if p == "" {
				problems = append(problems, fmt.Sprintf("module %s: %s is in no package", mod.Name, f))
				continue
			}
			if c, ok := m.owner[p]; ok {
				set[c] = true
			}
		}
		return sortedKeys(set)
	}
	for _, mod := range modules {
		for _, f := range mod.Files {
			if p := packageOf(f, graph); p != "" {
				m.PackageModules[p] = append(m.PackageModules[p], mod.Name)
			}
		}
		comps := componentsOf(mod)
		if len(comps) == 0 && mod.Prefix != "" {
			if parent, ok := byName[mod.Prefix]; ok {
				comps = componentsOf(parent)
			}
		}
		if len(comps) == 0 {
			m.Unplaced = append(m.Unplaced, mod.Name)
		}
		for _, c := range comps {
			m.Modules[c] = append(m.Modules[c], mod.Name)
		}
	}
	for p, mods := range m.PackageModules {
		sort.Strings(mods)
		m.PackageModules[p] = dedupe(mods)
	}
	for c, mods := range m.Modules {
		sort.Strings(mods)
		m.Modules[c] = mods
	}
	sort.Strings(m.Unplaced)
	if len(problems) > 0 {
		sort.Strings(problems)
		return nil, fmt.Errorf("%s", strings.Join(dedupe(problems), "\n"))
	}

	counts := map[[2]string]int{}
	for p, imps := range m.Imports {
		for _, imp := range imps {
			from, to := m.owner[p], m.owner[imp]
			if from != to {
				counts[[2]string{from, to}]++
			}
		}
	}
	order := map[string]int{}
	level := map[string]int{}
	layerIndex := map[string]int{}
	for i, l := range g.Layers {
		layerIndex[l] = i
	}
	for i, c := range groups {
		order[c.ID] = i
		level[c.ID] = layerIndex[c.Layer]
	}
	for k, n := range counts {
		dir := Same
		switch {
		case level[k[0]] < level[k[1]]:
			dir = Down
		case level[k[0]] > level[k[1]]:
			dir = Up
		}
		m.Edges = append(m.Edges, Edge{From: k[0], To: k[1], Count: n, Dir: dir})
	}
	sort.Slice(m.Edges, func(i, j int) bool {
		a, b := m.Edges[i], m.Edges[j]
		if a.From != b.From {
			return order[a.From] < order[b.From]
		}
		return order[a.To] < order[b.To]
	})
	return m, nil
}

// barrier says that package From must not import To or a package below it,
// also not through another package.
type barrier struct{ From, To string }

// mustNotReach are the module's barriers: the phone's server and the owner's
// view know nothing of the menu bar.
var mustNotReach = []barrier{
	{"internal/ownerview", "internal/menubar"},
	{"internal/rc", "internal/menubar"},
}

// checkReach fails with the shortest chain of imports that breaks each
// barrier. A barrier that names a package that does not exist fails too: a
// rename must not end the check.
func checkReach(graph map[string][]string, barriers []barrier) error {
	var errs []error
	for _, b := range barriers {
		for _, pkg := range []string{b.From, b.To} {
			if _, ok := graph[pkg]; !ok {
				errs = append(errs, fmt.Errorf("mustNotReach names %s, which is no package", pkg))
			}
		}
		seen := map[string]bool{b.From: true}
		for queue := [][]string{{b.From}}; len(queue) > 0; queue = queue[1:] {
			chain := queue[0]
			last := chain[len(chain)-1]
			if last == b.To || strings.HasPrefix(last, b.To+"/") {
				errs = append(errs, fmt.Errorf("%s must not reach %s: %s", b.From, b.To, strings.Join(chain, " -> ")))
				break
			}
			for _, imp := range graph[last] {
				if !seen[imp] {
					seen[imp] = true
					queue = append(queue, append(chain[:len(chain):len(chain)], imp))
				}
			}
		}
	}
	return errors.Join(errs...)
}

// packageOf is the nearest package directory that holds the file.
func packageOf(file string, graph map[string][]string) string {
	for dir := path.Dir(file); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if _, ok := graph[dir]; ok {
			return dir
		}
	}
	return ""
}

// Text is the reviewed text form of the map, in the grouping file's order.
func (m *Map) Text() string {
	var b strings.Builder
	b.WriteString("# Architecture map\n\n")
	b.WriteString("Generated by `go run ./scripts/archmap -write` from " + GroupsPath + " (the layers and\n")
	b.WriteString("components), " + ModulesPath + " (the modules) and the Go import graph (`go list`, darwin\n")
	b.WriteString("and linux, production imports). Do not edit: `make check` fails when it is stale.\n")
	b.WriteString("`make archmap` draws it as HTML pages. It needs Node.js and a copy of\nArchify (https://github.com/tt-a1i/archify): give `ARCHIFY=DIR/bin/archify.mjs`.\n\n")
	b.WriteString("## Layers\n\nFrom top to bottom; a component imports those below it, and an import\nupward (`up` below) goes against the order.\n\n")
	for i, l := range m.Layers {
		var ids []string
		for _, c := range m.Components {
			if c.Layer == l {
				ids = append(ids, c.ID)
			}
		}
		fmt.Fprintf(&b, "%d. %s: %s\n", i+1, l, orNone(strings.Join(ids, ", ")))
	}
	b.WriteString("\n## Components\n")
	for _, c := range m.Components {
		fmt.Fprintf(&b, "\n### %s (%s)\n\n%s\n\n", c.Label, c.ID, c.About)
		fmt.Fprintf(&b, "- Layer: %s\n", c.Layer)
		b.WriteString("- Packages: " + strings.Join(c.Packages, ", ") + "\n")
		mods := m.Modules[c.ID]
		fmt.Fprintf(&b, "- Modules (%d): %s\n", len(mods), orNone(strings.Join(mods, ", ")))
	}
	if len(m.Unplaced) > 0 {
		fmt.Fprintf(&b, "\nModules in no component (no files, no prefix module with files): %s\n", strings.Join(m.Unplaced, ", "))
	}
	b.WriteString("\n## Edges\n\nPackage imports from one component to another. Direction compares the\n")
	b.WriteString("layers; Overview says whether the rendered overview draws the edge (" + mainEdgeRule + ").\n\n")
	b.WriteString("| From | To | Imports | Direction | Overview |\n|---|---|---|---|---|\n")
	main := map[[2]string]bool{}
	for _, e := range m.MainEdges() {
		main[[2]string{e.From, e.To}] = true
	}
	for _, e := range m.Edges {
		drawn := ""
		if main[[2]string{e.From, e.To}] {
			drawn = "drawn"
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s |\n", e.From, e.To, e.Count, e.Dir, drawn)
	}
	return b.String()
}

// mainEdgeRule says which edges MainEdges keeps.
const mainEdgeRule = "each component's heaviest import downward, not counting the last layer, " +
	"which every component uses; and every upward import"

// MainEdges are the edges the overview draws, in the edge order: for each
// component its heaviest downward edge to a component outside the last
// layer (on a tie, the first in the edge order), and every upward edge.
func (m *Map) MainEdges() []Edge {
	last := ""
	if len(m.Layers) > 0 {
		last = m.Layers[len(m.Layers)-1]
	}
	layer := map[string]string{}
	for _, c := range m.Components {
		layer[c.ID] = c.Layer
	}
	heaviest := map[string]Edge{}
	for _, e := range m.Edges {
		if e.Dir != Down || layer[e.To] == last {
			continue
		}
		if h, ok := heaviest[e.From]; !ok || e.Count > h.Count {
			heaviest[e.From] = e
		}
	}
	var out []Edge
	for _, e := range m.Edges {
		if e.Dir == Up || heaviest[e.From] == e {
			out = append(out, e)
		}
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// Repository pins the rendered map's source links. Dirs holds the
// directories at Revision: a package that is not there yet gets no link.
type Repository struct {
	URL      string          `json:"url"`
	LinkMode string          `json:"link_mode"`
	Revision string          `json:"revision"`
	Dirs     map[string]bool `json:"-"`
}

type candidate struct {
	SchemaVersion int            `json:"schema_version"`
	DiagramType   string         `json:"diagram_type"`
	Meta          meta           `json:"meta"`
	Layout        map[string]any `json:"layout,omitempty"`
	Components    []node         `json:"components"`
	Connections   []connection   `json:"connections,omitempty"`
	Cards         []card         `json:"cards,omitempty"`
}

type meta struct {
	Title          string      `json:"title"`
	Locale         string      `json:"locale"`
	Subtitle       string      `json:"subtitle,omitempty"`
	Output         string      `json:"output"`
	QualityProfile string      `json:"quality_profile"`
	ParentHref     string      `json:"parentHref,omitempty"`
	Repository     *Repository `json:"repository,omitempty"`
}

type node struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Label       string   `json:"label"`
	Sublabel    string   `json:"sublabel,omitempty"`
	Explanation string   `json:"explanation,omitempty"`
	Href        string   `json:"href,omitempty"`
	Sources     []source `json:"sources,omitempty"`
	Pos         []int    `json:"pos,omitempty"`
	Size        []int    `json:"size,omitempty"`
}

type source struct {
	Path string `json:"path"`
}

type connection struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Label   string  `json:"label,omitempty"`
	Variant string  `json:"variant,omitempty"`
	Width   float64 `json:"width,omitempty"`
}

type card struct {
	Dot   string   `json:"dot"`
	Title string   `json:"title"`
	Items []string `json:"items"`
}

// The Archify viewer's limits: an explanation's length and a node's
// source references; the size of an overview node and the gaps between
// the overview's rows and columns.
const (
	maxExplanation = 1200
	maxSources     = 3
	overviewWidth  = 220
	overviewHeight = 76
	overviewGapX   = 60
	overviewGapY   = 70
	overviewMargin = 40
)

// Archify returns the Archify architecture candidates: index, the
// overview of the components, and one drill-down per component, each
// keyed by its HTML output name without .html. The overview puts each
// layer on a row, top to bottom, and draws only the main edges
// (MainEdges) without labels, wider for more imports; an upward one is
// dashed. Each node names
// all its edges with their counts, and the text map keeps the table. A
// drill-down draws the component's packages, the
// imports between them and to the other components; the components that
// import it are on a card.
func (m *Map) Archify(repo *Repository) map[string][]byte {
	out := map[string][]byte{}
	overview := candidate{
		SchemaVersion: 1, DiagramType: "architecture",
		Meta: meta{
			Title: "Cuejack architecture", Locale: "en", Output: "index.html", QualityProfile: "standard",
			Subtitle: "Layers top to bottom; main imports drawn, upward ones dashed; open a component for its packages", Repository: repo,
		},
	}
	byID := map[string]Component{}
	imports := map[string][]string{}
	importedBy := map[string][]string{}
	for _, e := range m.Edges {
		imports[e.From] = append(imports[e.From], fmt.Sprintf("%s %d", e.To, e.Count))
		importedBy[e.To] = append(importedBy[e.To], fmt.Sprintf("%s %d", e.From, e.Count))
	}
	rowOf := map[string]int{}
	for i, l := range m.Layers {
		rowOf[l] = i
	}
	// Nodes are placed by coordinates, so a layer's row is centred to the
	// half column: it starts at half the columns it lacks (in half-column
	// steps: half of a column and its gap is the step).
	widest := m.widestLayer()
	halfOf := map[string]int{}
	for _, c := range m.Components {
		halfOf[c.Layer]--
	}
	for l, n := range halfOf {
		halfOf[l] = widest + n
	}
	for _, c := range m.Components {
		byID[c.ID] = c
		x := overviewMargin + halfOf[c.Layer]*(overviewWidth+overviewGapX)/2
		y := overviewMargin + rowOf[c.Layer]*(overviewHeight+overviewGapY)
		halfOf[c.Layer] += 2
		text := c.About + " Imports: " + orNone(strings.Join(imports[c.ID], ", ")) +
			". Imported by: " + orNone(strings.Join(importedBy[c.ID], ", ")) + "."
		overview.Components = append(overview.Components, node{
			ID: c.ID, Type: c.Kind, Label: c.Label,
			Sublabel: fmt.Sprintf("%d packages · imports %d · used by %d",
				len(c.Packages), len(imports[c.ID]), len(importedBy[c.ID])),
			Explanation: explain(text, "Modules", m.Modules[c.ID]),
			Href:        c.ID + ".html",
			Sources:     sources(repo, c.Packages),
			Pos:         []int{x, y},
			Size:        []int{overviewWidth, overviewHeight},
		})
	}
	// Overview edges carry no label: a label on a long route lands on a
	// node. The width grows with the count (1 for one import, up to 4),
	// and the count is in each node's text and the table.
	for _, e := range m.MainEdges() {
		c := connection{From: e.From, To: e.To, Width: min(1+float64(e.Count-1)/2, 4)}
		if e.Dir == Up {
			c.Variant = "dashed"
		}
		overview.Connections = append(overview.Connections, c)
	}
	overview.Cards = []card{{Dot: "slate", Title: "Reading the map", Items: []string{
		"Rows are layers, top to bottom: " + strings.Join(m.Layers, ", ") + ".",
		"Drawn: " + mainEdgeRule + ". A thicker line has more package imports.",
		"A dashed edge goes upward, against the layer order.",
		"Focus a component for all its imports and importers; docs/architecture-map.md has every edge.",
	}}}
	out["index"] = encode(overview)

	for _, c := range m.Components {
		d := candidate{
			SchemaVersion: 1, DiagramType: "architecture", Layout: map[string]any{"mode": "auto"},
			Meta: meta{
				Title: "Cuejack: " + c.Label, Locale: "en", Output: c.ID + ".html", QualityProfile: "standard",
				Subtitle: c.About, ParentHref: "index.html", Repository: repo,
			},
		}
		mine := map[string]bool{}
		for _, p := range c.Packages {
			mine[p] = true
			d.Components = append(d.Components, node{
				ID: nodeID(p), Type: c.Kind, Label: p,
				Explanation: explain("", "Modules", m.PackageModules[p]),
				Sources:     sources(repo, []string{p}),
			})
		}
		neighbors := map[string]bool{}
		external := map[[2]string]int{}
		for _, p := range sortedKeys(m.Imports) {
			if !mine[p] {
				continue
			}
			for _, imp := range m.Imports[p] {
				if mine[imp] {
					d.Connections = append(d.Connections, connection{From: nodeID(p), To: nodeID(imp)})
					continue
				}
				to := m.owner[imp]
				neighbors[to] = true
				external[[2]string{nodeID(p), "c-" + to}]++
			}
		}
		for _, id := range sortedKeys(neighbors) {
			n := byID[id]
			d.Components = append(d.Components, node{
				ID: "c-" + id, Type: "external", Label: n.Label, Sublabel: "component",
				Href: id + ".html", Explanation: n.About,
			})
		}
		keys := make([][2]string, 0, len(external))
		for k := range external {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i][0] != keys[j][0] {
				return keys[i][0] < keys[j][0]
			}
			return keys[i][1] < keys[j][1]
		})
		for _, k := range keys {
			d.Connections = append(d.Connections, connection{From: k[0], To: k[1], Label: fmt.Sprint(external[k]), Variant: "dashed"})
		}
		by := importedBy[c.ID]
		if len(by) == 0 {
			by = []string{"no other component"}
		}
		d.Cards = []card{{Dot: "slate", Title: "Imported by (package imports)", Items: by}}
		out[c.ID] = encode(d)
	}
	return out
}

func (m *Map) widestLayer() int {
	width := map[string]int{}
	widest := 1
	for _, c := range m.Components {
		width[c.Layer]++
		widest = max(widest, width[c.Layer])
	}
	return widest
}

func nodeID(pkg string) string {
	return "p-" + strings.NewReplacer("/", "-", ".", "-").Replace(pkg)
}

// explain joins a sentence and a named list within the viewer's limit; a
// cut keeps the first names and says how many are left out.
func explain(about, name string, items []string) string {
	head := about
	if len(items) > 0 {
		if head != "" {
			head += " "
		}
		head += name + ": "
	}
	text := head + strings.Join(items, ", ")
	for n := len(items); len(text) > maxExplanation && n > 0; n-- {
		text = fmt.Sprintf("%s%s, and %d more", head, strings.Join(items[:n-1], ", "), len(items)-n+1)
	}
	return text
}

func sources(repo *Repository, pkgs []string) []source {
	var out []source
	for _, p := range pkgs {
		if len(out) == maxSources {
			break
		}
		if repo == nil || !repo.Dirs[p] {
			continue
		}
		out = append(out, source{Path: p})
	}
	return out
}

func encode(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func dedupe(sorted []string) []string {
	out := sorted[:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}
	return out
}
