package capability

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/owntest"
)

// attachment is a synthetic attached plugin: a pull binding with the
// surfaces it is given.
type attachment struct {
	surfaces []harness.Surface
}

func (attachment) Name() string                                       { return "synthetic" }
func (attachment) Kind() harness.Kind                                 { return harness.Pull }
func (attachment) CheckAddress(json.RawMessage) error                 { return nil }
func (attachment) Binder(harness.BindOptions) (harness.Binder, error) { return nil, nil }
func (attachment) TakesHome() bool                                    { return false }

// surfaced is an attachment that declares its surfaces.
type surfaced struct{ attachment }

func (surfaced) Title() string                 { return "Synthetic" }
func (s surfaced) Surfaces() []harness.Surface { return s.surfaces }

// usageReading is a surfaced attachment with an account usage reader and
// no session token reports.
type usageReading struct{ surfaced }

func (usageReading) UsageAccount(json.RawMessage) (string, bool) { return "", false }
func (usageReading) ReadUsage(context.Context, string) (harness.Usage, error) {
	return harness.Usage{}, nil
}
func (usageReading) WatchUsage(func(string, harness.Usage)) {}

func integrationsOf(t *testing.T, p harness.Plugin) ([]Integration, error) {
	t.Helper()
	r, err := harness.NewRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	return Integrations(r)
}

// recorded and the surfaces below have no kind (no CLI command, not a
// desktop app), so the synthetic plugin needs no kind's core.
var recorded = harness.Surface{Name: "cli", Title: "Synthetic CLI", CheckedWith: "1.0.0"}

func TestDeclarationsAreRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		p    harness.Plugin
		want string
	}{
		{"no Surfaced", attachment{}, "declares no surface"},
		{"nil surfaces", surfaced{}, "declares no surface"},
		{"a bad version", surfaced{attachment{[]harness.Surface{{Name: "cli", Title: "T", CheckedWith: "invalid-version"}}}}, "is not a version"},
		{"an unknown claim", surfaced{attachment{[]harness.Surface{{Name: "cli", Title: "T", Claims: []harness.Claim{{ID: "A1", Level: harness.Unknown, Note: "why"}}}}}}, "unknown by itself"},
		{"a CLI without its kind's core", surfaced{attachment{[]harness.Surface{{Name: "cli", Title: "T", Command: "t"}}}}, "core of a CLI integration"},
		{"a desktop app without its kind's core", surfaced{attachment{[]harness.Surface{{Name: "app", Title: "T", Desktop: true}}}}, "core of a desktop integration"},
	} {
		if _, err := integrationsOf(t, c.p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestUsageIsTheTokenReportPath(t *testing.T) {
	ints, err := integrationsOf(t, usageReading{surfaced{attachment{[]harness.Surface{recorded}}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := ints[0].Declared["A14"]; d.Declares() {
		t.Errorf("A14 declared by an account usage reader: %+v", d)
	}
	if d := ints[0].Declared["A13"]; d.Level != harness.Supported {
		t.Errorf("A13 = %+v", d)
	}
}

func writeRecord(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// RecordLine is the line by which a record names an integration and the
// cells its run showed.
func RecordLine(id string, cells ...harness.CapabilityID) string {
	s := make([]string, len(cells))
	for i, c := range cells {
		s[i] = string(c)
	}
	return recordPrefix + id + "` " + strings.Join(s, " ")
}

func TestRecordLinesConfirmCells(t *testing.T) {
	root := t.TempDir()
	writeRecord(t, root, "docs/acceptance/2026-11-01-old.md", "# old\n\n"+RecordLine("synthetic/cli", "A1", "A2")+"\n")
	writeRecord(t, root, "docs/research/new-2026-11-19.md", "# new\n\n"+RecordLine("synthetic/cli", "A2")+"\n\nIt ran. Capability map: `synthetic/cli` A4 in prose is no line.\n")
	writeRecord(t, root, "docs/plans/2026-11-20-plan.md", RecordLine("synthetic/cli", "A9")+"\n") // not a record directory
	ints, err := integrationsOf(t, surfaced{attachment{[]harness.Surface{recorded, {Name: "desktop", Title: "Synthetic Desktop"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if ints[0].Declared["A1"].Level != harness.Supported || ints[0].Declared["A1"].Date != "" {
		t.Fatalf("run time: %+v", ints[0].Declared["A1"])
	}
	claims, err := ScanRecords(root)
	if err != nil || len(claims) != 2 {
		t.Fatalf("scan = %+v %v", claims, err)
	}
	got, err := Confirm(ints, claims)
	if err != nil {
		t.Fatal(err)
	}
	cli, desktop := got[0], got[1]
	if d := cli.Declared["A1"]; d.Level != harness.Supported || d.Date != "2026-11-01" || d.Record != "docs/acceptance/2026-11-01-old.md" {
		t.Errorf("A1 = %+v", d)
	}
	if d := cli.Declared["A2"]; d.Level != harness.Supported || d.Date != "2026-11-19" {
		t.Errorf("A2 = %+v, want the newest record", d)
	}
	if d := cli.Declared["A3"]; !d.Declares() || d.Level != harness.Unknown {
		t.Errorf("A3 = %+v, want unknown", d)
	}
	if d := desktop.Declared["A1"]; d.Level != harness.Unknown {
		t.Errorf("a surface no record names: %+v", d)
	}
	if ints[0].Declared["A3"].Level != harness.Supported {
		t.Error("Confirm changed its input")
	}
	md := Markdown(got)
	if !strings.Contains(md, "✓ 2026-11-19") || !strings.Contains(md, "[2026-11-19](../docs/research/new-2026-11-19.md), [2026-11-01](../docs/acceptance/2026-11-01-old.md)") || !strings.Contains(md, "none: no record lists its cells") {
		t.Fatalf("map:\n%s", md)
	}
}

func TestRecordLinesRefused(t *testing.T) {
	ints, err := integrationsOf(t, surfaced{attachment{[]harness.Surface{recorded}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ file, body, want string }{
		"no cells":       {"2026-11-01-a.md", "Capability map: `synthetic/cli`\n", "lists no cell"},
		"not a cell":     {"2026-11-01-a.md", "Capability map: `synthetic/cli` A1 ok\n", "not a capability id"},
		"repeated cell":  {"2026-11-01-a.md", "Capability map: `synthetic/cli` A1 A1\n", "listed twice"},
		"named twice":    {"2026-11-01-a.md", "Capability map: `synthetic/cli` A1\nCapability map: `synthetic/cli` A2\n", "named twice"},
		"no date":        {"undated.md", "Capability map: `synthetic/cli` A1\n", "has no date"},
		"no integration": {"2026-11-01-a.md", "Capability map: `ghost/cli` A1\n", "no integration"},
		"other side":     {"2026-11-01-a.md", "Capability map: `synthetic/cli` H1\n", "no attached capability"},
		"undeclared":     {"2026-11-01-a.md", "Capability map: `synthetic/cli` A15\n", "does not declare"},
		"unknown id":     {"2026-11-01-a.md", "Capability map: `synthetic/cli` A99\n", "no attached capability"},
	} {
		root := t.TempDir()
		writeRecord(t, root, "docs/acceptance/"+c.file, c.body)
		claims, err := ScanRecords(root)
		if err == nil {
			_, err = Confirm(ints, claims)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if _, err := Confirm(ints, nil); err == nil || !strings.Contains(err.Error(), "no record lists its cells") {
		t.Errorf("checkedWith without a record: %v", err)
	}
}

func TestOwnAdapterIntegration(t *testing.T) {
	hosted := func(is []Integration) Integration {
		for _, i := range is {
			if i.ID == owntest.Name+"/hosted" {
				return i
			}
		}
		t.Fatalf("no hosted column: %+v", is)
		return Integration{}
	}
	is, err := integrationsOf(t, owntest.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	i := hosted(is)
	if !i.Own || i.Command != owntest.Name || i.CheckedWith != "" {
		t.Fatalf("own column = %+v", i)
	}
	if d := i.Declared["H8"]; d.Via != "Seed, then the last session" {
		t.Fatalf("H8 = %+v", d)
	}
	confirmed, err := Confirm(is, nil)
	if err != nil {
		t.Fatal(err)
	}
	if hosted(confirmed).Declared["H1"].Level != harness.Unknown {
		t.Fatal("a column no record lists is not unknown")
	}
	if !strings.Contains(Markdown(confirmed), "| `"+owntest.Name+"/hosted` | Own adapter stub (hosted) | hosted | `"+owntest.Name+" --version` | never | none: ") {
		t.Fatalf("map row:\n%s", Markdown(confirmed))
	}
	is, err = integrationsOf(t, owntest.Plugin{Version: harness.Anchor{Command: "ownstub", CheckedWith: "1.2.3"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Confirm(is, nil); err == nil {
		t.Fatal("a version without a record passed")
	}
	confirmed, err = Confirm(is, []RecordClaim{{Path: "docs/acceptance/2026-11-19-x.md", Date: "2026-11-19", ID: owntest.Name + "/hosted", Cells: []harness.CapabilityID{"H1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if i = hosted(confirmed); i.CheckedWith != "1.2.3" || i.Declared["H1"].Level != harness.Supported || i.Declared["H2"].Level != harness.Unknown {
		t.Fatalf("recorded = %+v", i)
	}
	if _, err := integrationsOf(t, owntest.Plugin{Version: harness.Anchor{Command: "ownstub", CheckedWith: "not-a-version"}}); err == nil {
		t.Fatal("a bad version passed")
	}
}
