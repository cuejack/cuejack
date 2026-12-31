package capability

import (
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// MapPath is the generated map in the repository.
const MapPath = "docs/capabilities.md"

var testMark = map[Test]string{Conformance: "Tx", Core: "Ts", Plugin: "Tp"}

// Markdown renders the static map of confirmed integrations (Confirm):
// what each declares (D), how each capability is tested (T) and the
// newest dated record that lists each cell (C). It holds no run-time
// observation; the same integrations and records give the same text.
func Markdown(integrations []Integration) string {
	var b strings.Builder
	b.WriteString(`# Capability map

Generated from the capability table (` + "`internal/harness/capability`" + `) and
the integrations the plugins declare, and from dated records of runs with
the real harnesses. Do not edit. The public source does not have the
records, so the map cannot be made there (harness.R85).

It shows three of the four sources of evidence: D, what each integration
declares, T, how each capability is tested, and C, the dated records
that confirmed it. Observations at run time are not in this file.

Cells: ✓ declared and confirmed, ◐ declared in part (see the notes) and
confirmed, each with the date of the newest record that lists the cell;
? declared but no record lists it (tested, not confirmed); ✗ not
declared (the owner and the agent see the unsupported state below). Core: "core" is required of
every integration of the side and enforced; "CLI", "desktop" is the
core of an attached plugin's CLI or desktop integration,
also enforced (harness.R92). T: Tx
` + "`TestCapabilityConformance`" + ` runs the capability's case for every integration
that declares it; Ts one harness-neutral core path, tested once with
synthetic agents; Tp only the plugin's own tests.
`)
	b.WriteString("\n## Integrations\n\nThis is the one inventory of integrations (harness.R84). A ✓ rests on\na dated record that lists the cells its run showed (harness.R88).\nAn integration may have several records; each cell shows the newest that\nlists it. Confirmed by: the records that are the newest for a cell.\n\n| Id | Integration | Side | Version read with | Checked with | Confirmed by |\n|---|---|---|---|---|---|\n")
	for _, i := range integrations {
		cmd, checked := "—", "—"
		if i.Side == Hosted && !i.Own {
			cmd, checked = "adapter status", "harnesses.json"
			if i.Plugin == "" {
				cmd, checked = "—", "—"
			}
		} else {
			if i.Command != "" {
				cmd = "`" + i.Command + " --version`"
			}
			if i.CheckedWith != "" {
				checked = i.CheckedWith
			} else if i.Command != "" || i.Desktop {
				checked = "never"
			}
		}
		why := confirmedBy(i)
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n", i.ID, i.Title, i.Side, cmd, checked, why)
	}
	for _, side := range []Side{Attached, Hosted} {
		var cols []Integration
		for _, i := range integrations {
			if i.Side == side {
				cols = append(cols, i)
			}
		}
		fmt.Fprintf(&b, "\n## %s side\n\n| Capability | Core | T |", strings.ToUpper(string(side[:1]))+string(side[1:]))
		for _, i := range cols {
			fmt.Fprintf(&b, " `%s` |", i.ID)
		}
		b.WriteString("\n|---|---|---|" + strings.Repeat("---|", len(cols)) + "\n")
		var notes []string
		for _, c := range Table {
			if c.Side != side {
				continue
			}
			core := coreText(c)
			fmt.Fprintf(&b, "| %s %s | %s | %s |", c.ID, c.Name, core, testMark[c.Test])
			for _, i := range cols {
				d := i.Declared[c.ID]
				fmt.Fprintf(&b, " %s |", mark(d))
				if d.Note != "" {
					notes = append(notes, fmt.Sprintf("- %s, `%s`: %s %s.", c.ID, i.ID, mark(d), strings.TrimSuffix(d.Note, ".")))
				}
			}
			b.WriteString("\n")
		}
		if len(notes) > 0 {
			b.WriteString("\nNotes:\n\n" + strings.Join(notes, "\n") + "\n")
		}
	}
	b.WriteString("\n## Capabilities\n\n| Id | Shows | Declared by | Observed at run time |\n|---|---|---|---|\n")
	for _, c := range Table {
		obs := c.Observed
		if obs == "" {
			obs = "—"
		}
		fmt.Fprintf(&b, "| %s %s | %s | %s | %s |\n", c.ID, c.Name, cellText(c.Shows), cellText(c.Declares), cellText(obs))
	}
	b.WriteString("\n## Unsupported states\n\nOne text per capability, reason and place (harness.R87). \"not declared\": the\nintegration lacks it; \"joined\": an MCP connected agent; \"out of reach\": the\nintegration declares it, but the session runs where Cuejack cannot reach\nits turns.\n\n| Id | Reason | Place | Owner sees | Agent sees |\n|---|---|---|---|---|\n")
	for _, c := range Table {
		for _, t := range c.Unsupported {
			place := string(t.Place)
			if place == "" {
				place = "any"
			}
			fmt.Fprintf(&b, "| %s %s | %s | %s | %s | %s |\n", c.ID, c.Name, t.Reason, place, quoteOr(t.Owner), quoteOr(t.Agent))
		}
	}
	return b.String()
}

func mark(d Declaration) string {
	switch d.Level {
	case harness.Supported:
		return dated("✓", d)
	case harness.Partial:
		return dated("◐", d)
	case harness.Unknown:
		return "?"
	}
	return "✗"
}

func dated(m string, d Declaration) string {
	if d.Date == "" {
		return m
	}
	return m + " " + d.Date
}

// confirmedBy lists the records that are the newest for at least one of
// the integration's cells, newest first, by date: the public tree, which has no
// records, keeps the date of each. Or it says that none is.
func confirmedBy(i Integration) string {
	used := map[string]bool{}
	for _, d := range i.Declared {
		if d.Record != "" {
			used[d.Record] = true
		}
	}
	var out []string
	for _, r := range i.Records {
		if used[r.Path] {
			out = append(out, "["+r.Date+"](../"+r.Path+")")
		}
	}
	if len(out) == 0 {
		return "none: no record lists its cells"
	}
	return strings.Join(out, ", ")
}

func coreText(c Capability) string {
	switch {
	case c.Core:
		return "core"
	case c.CLI && c.Desktop:
		return "CLI, desktop"
	case c.CLI:
		return "CLI"
	}
	return ""
}

func cellText(s string) string { return strings.ReplaceAll(s, "|", `\|`) }

func quoteOr(s string) string {
	if s == "" {
		return "nothing"
	}
	return "“" + cellText(s) + "”"
}
