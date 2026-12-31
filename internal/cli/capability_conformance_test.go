package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/adapters"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/harness/seedtest"
	"github.com/cuejack/cuejack/internal/harness/usagetest"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/task"
)

// oracle is a plugin's conformance oracle, testdata/conformance.json in
// its package: what its fixtures must give. A plugin that
// declares a capability whose case needs it and has none fails.
type oracle struct {
	Catalog *struct {
		// Probe is the plugin's own probe record, relative to its
		// testdata, for a plugin without a discovery run; else the
		// discovery probe's record (seedtest.Probe).
		Probe          string   `json:"probe"`
		HighPermission []string `json:"highPermission"`
	} `json:"catalog"`
	TurnUsage *struct {
		Dir    string    `json:"dir"`
		Normal []rowSpec `json:"normal"`
	} `json:"turnUsage"`
	Reports *struct {
		// Dir holds the items as the integration forwards them; Hook,
		// for a UsageHook, holds hook events that a run forwards with
		// Nonce at At.
		Dir     string              `json:"dir"`
		Hook    string              `json:"hook"`
		Nonce   string              `json:"nonce"`
		At      time.Time           `json:"at"`
		Depends map[string][]string `json:"depends"`
		Items   map[string]struct {
			Key   string    `json:"key"`
			Agent string    `json:"agent"`
			Turn  string    `json:"turn"`
			At    time.Time `json:"at"`
			Row   rowSpec   `json:"row"`
		} `json:"items"`
	} `json:"reports"`
	// Steps: the harness's tools by their actual names and the step kind the
	// plugin must give, on an attached call (A20), or, with its ACP kind, on
	// a hosted line (H22).
	Steps []struct {
		Tool string           `json:"tool"`
		ACP  string           `json:"acp"`
		Kind harness.StepKind `json:"kind"`
	} `json:"steps"`
	// Roles (A15): files laid out under a temporary root ({root} in a
	// file's text is that root), the child session whose continuation
	// they record and its parent, and two driver reports: one that shows
	// a turn and one of a start only.
	Roles *struct {
		StateDir string            `json:"stateDir"`
		Files    map[string]string `json:"files"`
		Child    struct {
			Native string `json:"native"`
			Cwd    string `json:"cwd"`
		} `json:"child"`
		Parent      string          `json:"parent"`
		TurnReport  json.RawMessage `json:"turnReport"`
		StartReport json.RawMessage `json:"startReport"`
	} `json:"roles"`
}

// rowSpec is one token row: the kinds it reports and the kinds its source
// never gives.
type rowSpec struct {
	Model    string           `json:"model"`
	From     string           `json:"from"`
	Use      string           `json:"use"`
	Counts   map[string]int64 `json:"counts"`
	NotGiven []string         `json:"notGiven"`
}

func (r rowSpec) usage(t *testing.T) harness.ModelUsage {
	t.Helper()
	m := harness.ModelUsage{Model: r.Model, ModelFrom: r.From, Use: r.Use}
	kinds := map[string]*harness.TokenCount{"input": &m.Input, "output": &m.Output, "cache_read": &m.CacheRead, "cache_write": &m.CacheWrite, "reasoning": &m.Reasoning}
	for k, n := range r.Counts {
		if kinds[k] == nil {
			t.Fatalf("oracle: unknown kind %q", k)
		}
		*kinds[k] = usagetest.Reported(n)
	}
	for _, k := range r.NotGiven {
		if kinds[k] == nil {
			t.Fatalf("oracle: unknown kind %q", k)
		}
		*kinds[k] = usagetest.NotGiven
	}
	return m
}

func pluginTestdata(name string) string { return filepath.Join("..", "harness", name, "testdata") }

func loadOracle(t *testing.T, name string) oracle {
	t.Helper()
	var o oracle
	b, err := os.ReadFile(filepath.Join(pluginTestdata(name), "conformance.json"))
	if err != nil {
		t.Fatalf("%s has no conformance oracle: %v", name, err)
	}
	if err := json.Unmarshal(b, &o); err != nil {
		t.Fatalf("%s: conformance oracle: %v", name, err)
	}
	return o
}

// capabilityCase is a capability's conformance case: it runs for every
// plugin integration that declares the capability. A standard door has no
// plugin; the core tests named in the table's Test kind cover it.
type capabilityCase func(t *testing.T, p harness.Plugin, o func() oracle)

var capabilityCases = map[harness.CapabilityID]capabilityCase{
	"A4": func(t *testing.T, p harness.Plugin, _ func() oracle) {
		m := p.(harness.Moder)
		for _, mode := range m.Modes() {
			if mode != task.DeliverySteer && mode != task.DeliveryInterrupt {
				t.Errorf("mode %q is not a delivery mode beyond queue", mode)
			}
		}
		if _, ok := p.(harness.Attached); !ok {
			t.Error("a Moder that is not attached")
		}
	},
	"A14": func(t *testing.T, p harness.Plugin, o func() oracle) {
		r := p.(harness.UsageReporter) // A14 is declared from it alone
		rep := o().Reports
		if rep == nil || len(rep.Items) == 0 {
			t.Fatal("a usage reporter without reports in its conformance oracle")
		}
		dir := filepath.Join(pluginTestdata(p.Name()), rep.Dir)
		if rep.Hook != "" {
			hook, ok := p.(harness.UsageHook)
			if !ok {
				t.Fatal("the oracle names hook events, but the plugin is no UsageHook")
			}
			dir = t.TempDir()
			for name := range rep.Items {
				raw, err := os.ReadFile(filepath.Join(pluginTestdata(p.Name()), rep.Hook, name))
				if err != nil {
					t.Fatal(err)
				}
				fr, ok := hook.ReadUsageHook(raw, false, rep.Nonce, rep.At)
				if !ok {
					t.Fatalf("%s: nothing to publish", name)
				}
				if err := os.WriteFile(filepath.Join(dir, name), fr.Item, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		want := map[string]usagetest.ReporterFixture{}
		for name, it := range rep.Items {
			want[name] = usagetest.ReporterFixture{Depends: rep.Depends, Item: harness.UsageItem{Key: it.Key, Agent: it.Agent, Turn: it.Turn, At: it.At,
				Usage: harness.TurnUsage{Models: []harness.ModelUsage{it.Row.usage(t)}}}}
		}
		usagetest.RunReporter(t, r, dir, want)
	},
	// A15: the plugin finds the parent of its oracle's continuation (so the
	// service binds the role) and none without a session to read; with a
	// TurnGate, its oracle's turn report shows a turn and a start report
	// does not. A plugin that drops either fails here.
	"A15": func(t *testing.T, p harness.Plugin, o func() oracle) {
		c := p.(harness.Continuations) // A15 is declared from it
		r := o().Roles
		if r == nil || r.Parent == "" || r.Child.Native == "" {
			t.Fatal("a Continuations plugin without roles in its conformance oracle")
		}
		root := t.TempDir()
		for rel, text := range r.Files {
			path := filepath.Join(root, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(strings.ReplaceAll(text, "{root}", root)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		child := harness.Target{Originator: p.Name() + ":" + r.Child.Native, Native: r.Child.Native, Cwd: r.Child.Cwd, StateDir: filepath.Join(root, r.StateDir)}
		if parent, found, err := c.ContinuedFrom(t.Context(), child); err != nil || !found || parent != r.Parent {
			t.Errorf("ContinuedFrom(the oracle's child) = %q %v %v, want %q", parent, found, err, r.Parent)
		}
		if parent, found, err := c.ContinuedFrom(t.Context(), harness.Target{}); err != nil || found || parent != "" {
			t.Errorf("ContinuedFrom(no session) = %q %v %v", parent, found, err)
		}
		if g, gated := p.(harness.TurnGate); gated {
			turn, _ := g.Turned(r.TurnReport)
			start, _ := g.Turned(r.StartReport)
			if bad, _ := g.Turned(json.RawMessage(`not json`)); !turn || start || bad {
				t.Errorf("Turned: turn report %v, start report %v, not json %v", turn, start, bad)
			}
		}
	},
	"A20": func(t *testing.T, p harness.Plugin, o func() oracle) { stepKindsCase(t, p, o, false) },
	"H22": func(t *testing.T, p harness.Plugin, o func() oracle) { stepKindsCase(t, p, o, true) },
	"A16": func(t *testing.T, p harness.Plugin, _ func() oracle) { integratorCase(t, p) },
	"A17": func(t *testing.T, p harness.Plugin, _ func() oracle) {
		n := p.(harness.ToolNamer)
		if got := n.ToolName("task_done"); got == "task_done" || !strings.HasSuffix(got, "task_done") {
			t.Errorf("ToolName(task_done) = %q, not a namespaced name", got)
		}
	},
	"A18": func(t *testing.T, p harness.Plugin, _ func() oracle) {
		h, ok := p.(harness.HomeFlagger)
		if !ok {
			t.Fatal("takes a home but names no flag for it")
		}
		if hf := h.HomeFlag(); hf.Flag == "" || hf.Usage == "" || hf.Noun == "" {
			t.Errorf("incomplete home flag %+v", hf)
		}
	},
	"H1": func(t *testing.T, p harness.Plugin, _ func() oracle) {
		h := p.(harness.Hosted)
		bin := filepath.Join(t.TempDir(), "harness")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		l, err := h.Check(harness.Launch{Profile: "conformance", Path: bin}, nil)
		if err != nil {
			t.Fatalf("a profile with only a binary: %v", err)
		}
		env, err := h.LaunchEnv(t.TempDir(), l, nil)
		if err != nil {
			t.Fatalf("LaunchEnv: %v", err)
		}
		names := h.LaunchEnvNames()
		for _, kv := range env {
			if k, _, _ := strings.Cut(kv, "="); !slices.Contains(names, k) {
				t.Errorf("LaunchEnv sets %s, which LaunchEnvNames does not list", k)
			}
		}
	},
	"H8": func(t *testing.T, p harness.Plugin, o func() oracle) {
		c := o().Catalog
		if c == nil {
			t.Fatal("no catalog in the conformance oracle")
		}
		probe := seedtest.Probe
		if c.Probe != "" {
			probe = filepath.Join(pluginTestdata(p.Name()), c.Probe)
		}
		seedtest.CheckRecord(t, p.(harness.Hosted).Seed(), p.Name(), probe, c.HighPermission...)
	},
	"H10": func(t *testing.T, p harness.Plugin, _ func() oracle) {
		s := p.(harness.Hosted).Speed()
		if s.ConfigID == "" || s.Values[harness.SpeedNormal] == "" || s.Values[harness.SpeedFast] == "" {
			t.Fatalf("incomplete speed option %+v", s)
		}
		for tier, v := range s.Values {
			if s.Tier(v) != tier {
				t.Errorf("tier %s: value %q reads back as %q", tier, v, s.Tier(v))
			}
		}
	},
	"H13": func(t *testing.T, p harness.Plugin, o func() oracle) {
		u := o().TurnUsage
		if u == nil || len(u.Normal) == 0 {
			t.Fatal("no turnUsage in the conformance oracle")
		}
		var rows []harness.ModelUsage
		for _, r := range u.Normal {
			rows = append(rows, r.usage(t))
		}
		usagetest.Run(t, p.(harness.UsageProjector), filepath.Join(pluginTestdata(p.Name()), u.Dir), usagetest.Want{Normal: rows})
	},
}

// stepKindsCase: the plugin gives each tool of its oracle on that side the
// oracle's kind, and no kind to a tool it does not know, whose name only looks
// like one it does.
func stepKindsCase(t *testing.T, p harness.Plugin, o func() oracle, hosted bool) {
	k := p.(harness.StepKinder)
	seen := map[harness.StepKind]bool{}
	for _, s := range o().Steps {
		if (s.ACP != "") != hosted {
			continue
		}
		seen[s.Kind] = true
		if got := k.StepKind(s.Tool, s.ACP); got != s.Kind || !slices.Contains(harness.StepKinds, got) {
			t.Errorf("StepKind(%q, %q) = %q, want %q", s.Tool, s.ACP, got, s.Kind)
		}
	}
	for _, want := range []harness.StepKind{harness.StepEdit, harness.StepRun, harness.StepOther} {
		if !seen[want] {
			t.Errorf("no %s tool in the conformance oracle", want)
		}
	}
	for _, tool := range []string{"", "EditorOpen", "read_everything", "mcp__server__run_command", "run"} {
		if got := k.StepKind(tool, map[bool]string{true: "other"}[hosted]); got != harness.StepOther {
			t.Errorf("unknown tool %q is %q, a guess", tool, got)
		}
	}
}

// doorCases assert the shared core path of a standard door that declares
// a conformance capability: it has no plugin to run a case on.
var doorCases = map[string]func(t *testing.T){
	// The generic ACP agent launches by its adapter command alone: path,
	// config and speed are refused (docs/generic-acp.md).
	capability.GenericACP + "/H1": func(t *testing.T) {
		for _, field := range []string{`"path":"/bin/sh"`, `"config":{"a":1}`, `"speed":"fast"`} {
			file := `{"profiles":[{"name":"g","purpose":"generic","adapter":{"command":["/bin/sh"]},` + field + `}]}`
			if _, err := host.ParseConfig(harnesses, []byte(file), filepath.Join(t.TempDir(), "profiles.json")); err == nil {
				t.Errorf("a generic profile with %s loaded", field)
			}
		}
	},
	// The generic ACP agent's catalog is what its last session offered:
	// no seed, so no Cuejack default mode.
	capability.GenericACP + "/H8": func(t *testing.T) {
		cfg, err := host.ParseConfig(harnesses, []byte(`{"profiles":[{"name":"g","purpose":"generic","adapter":{"command":["/bin/sh"]}}]}`), filepath.Join(t.TempDir(), "profiles.json"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Seeds = harnesses.Seeds()
		if _, seeded := cfg.Seeds[""]; seeded {
			t.Fatal("a seed for no provider")
		}
		if p, err := cfg.Resolve(harnesses, "g", "", host.Options{}, nil); err != nil || p.Mode != "" {
			t.Fatalf("the generic agent got a default mode: %+v %v", p, err)
		}
	},
}

func TestCapabilityConformance(t *testing.T) {
	seen := map[harness.CapabilityID]bool{}
	for _, c := range capability.Table {
		if seen[c.ID] {
			t.Errorf("%s is repeated", c.ID)
		}
		seen[c.ID] = true
		if prefix := map[capability.Side]string{capability.Attached: "A", capability.Hosted: "H"}[c.Side]; !strings.HasPrefix(string(c.ID), prefix) {
			t.Errorf("%s is on the %s side", c.ID, c.Side)
		}
		if c.Name == "" || c.Shows == "" || c.Declares == "" {
			t.Errorf("%s: incomplete row", c.ID)
		}
		if _, has := capabilityCases[c.ID]; has != (c.Test == capability.Conformance) {
			t.Errorf("%s: test kind %s, conformance case %v", c.ID, c.Test, has)
		}
		if c.Core && len(c.Unsupported) > 0 {
			t.Errorf("%s is core and has unsupported texts", c.ID)
		}
		for _, u := range c.Unsupported {
			if u.Owner == "" && u.Agent == "" {
				t.Errorf("%s %s: shows nothing", c.ID, u.Reason)
			}
		}
	}
	integrations, err := capability.Integrations(harnesses)
	if err != nil {
		t.Fatal(err)
	}
	// The repository's record lines resolve against this
	// build's integrations; the public source tree has no records.
	t.Run("records", func(t *testing.T) {
		root := filepath.Join("..", "..")
		if !slices.ContainsFunc(capability.RecordDirs, func(dir string) bool {
			_, err := os.Stat(filepath.Join(root, dir))
			return !errors.Is(err, fs.ErrNotExist)
		}) {
			t.Skip("this source tree has no acceptance records")
		}
		if _, err := CapabilityMap(root); err != nil {
			t.Error(err)
		}
	})
	plugins := map[string]harness.Plugin{}
	for _, p := range harnesses.Plugins() {
		plugins[p.Name()] = p
		checkDisplay(t, p)
	}
	for _, i := range integrations {
		p := plugins[i.Plugin]
		var o *oracle
		load := func() oracle {
			if o == nil {
				v := loadOracle(t, i.Plugin)
				o = &v
			}
			return *o
		}
		for _, c := range capability.Table {
			if c.Side != i.Side {
				continue
			}
			d := i.Declared[c.ID]
			if !d.Declares() {
				if c.Core {
					t.Errorf("%s lacks core capability %s", i.ID, c.ID)
					continue
				}
				if u := capability.Unsupported(c.ID, capability.NotDeclared, capability.PlaceOf(i.Desktop)); u.Owner == "" && u.Agent == "" {
					t.Errorf("%s %s: the unsupported state shows nothing", i.ID, c.ID)
				}
				continue
			}
			if c.Test != capability.Conformance {
				continue
			}
			name := i.ID + "/" + string(c.ID)
			if p == nil {
				door, ok := doorCases[name]
				if !ok {
					t.Errorf("%s declares %s and has no shared-path assertion", i.ID, c.ID)
					continue
				}
				t.Run(name, door)
				continue
			}
			run := capabilityCases[c.ID]
			t.Run(name, func(t *testing.T) { run(t, p, load) })
		}
	}
}

// checkDisplay: a hosted or attached plugin names its harness for the
// owner's screens, and where a usage reading of any source came from when it
// has readings.
func checkDisplay(t *testing.T, p harness.Plugin) {
	t.Helper()
	_, hosted := p.(harness.Hosted)
	_, attached := p.(harness.Attached)
	if !hosted && !attached {
		return
	}
	d, ok := p.(harness.Displayed)
	if !ok || d.Display().Name == "" {
		t.Errorf("%s gives no display name", p.Name())
		return
	}
	if l := d.Display().Logo; l != (harness.Logo{}) && (!logoFill.MatchString(l.Fill) || !logoPath.MatchString(l.D)) {
		t.Errorf("%s: its logo is not a fill and a path", p.Name())
	}
}

// A logo goes into the page and into SVG files as it is.
var (
	logoFill = regexp.MustCompile(`^(currentColor|#[0-9a-f]{6})$`)
	logoPath = regexp.MustCompile(`^[Mm][-MmLlHhVvCcSsQqTtAaZz0-9., ]+$`)
)

// badSurface is a registered attached plugin whose declaration the table
// refuses: a version that is not one.
type badSurface struct{}

func (badSurface) Name() string                                       { return "bad" }
func (badSurface) Kind() harness.Kind                                 { return harness.Pull }
func (badSurface) CheckAddress(json.RawMessage) error                 { return nil }
func (badSurface) Binder(harness.BindOptions) (harness.Binder, error) { return nil, nil }
func (badSurface) TakesHome() bool                                    { return false }
func (badSurface) Title() string                                      { return "Bad" }
func (badSurface) Surfaces() []harness.Surface {
	return []harness.Surface{{Name: "cli", Title: "Bad CLI", CheckedWith: "invalid-version"}}
}

func TestRefusedDeclarationIsAStatusError(t *testing.T) {
	r, err := harness.NewRegistry(badSurface{})
	if err != nil {
		t.Fatal(err)
	}
	_, refused := capability.Integrations(r)
	if refused == nil {
		t.Fatal("an invalid version was accepted")
	}
	if st, err := readAdapterStatus(t.Context(), r); err != nil || st.AttachedError != refused.Error() {
		t.Fatalf("status = %+v, %v", st, err)
	}
	st := withAttachedError(adapters.Status{Line: "set-1 (a@1)"}, refused)
	if st.AttachedError != refused.Error() || st.Line != "set-1 (a@1); attached integrations not read: "+refused.Error() {
		t.Fatalf("status = %+v", st)
	}
	if text, err := capabilityMap(r, filepath.Join("..", "..")); err == nil || err.Error() != refused.Error() || text != "" {
		t.Fatalf("map = %q, %v", text, err)
	}
}

func TestBackAfterBackgroundDeclarations(t *testing.T) {
	list, err := capability.Integrations(harnesses)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"antigravity/hosted": "ComesBack: yes; open tool calls",
		"claude/hosted":      "ComesBack: yes; Waker",
		"codex/hosted":       "ComesBack: no",
		"acp":                "",
	}
	for _, i := range list {
		via, ok := want[i.ID]
		if !ok {
			continue
		}
		delete(want, i.ID)
		d := i.Declared["H21"]
		if d.Via != via || d.Declares() != (via != "" && via != "ComesBack: no") || (via != "" && d.Note == "") {
			t.Errorf("%s: H21 %+v, want via %q with evidence", i.ID, d, via)
		}
	}
	if len(want) != 0 {
		t.Errorf("integrations not listed: %v", want)
	}
}
