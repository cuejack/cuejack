package menubar

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// What is generated from theme_table.go: the page's CSS and its list of
// themes, the phone's Themes.swift and the design document's tables. A change of the
// table fails TestThemeFilesAreTheTables until they are generated again
// (CUEJACK_UPDATE_THEMES=1).

type role struct{ field, css, value string }

// rolesOf are the fields of Colors or FixedColors, in order.
func rolesOf(c any) (out []role) {
	v := reflect.ValueOf(c)
	for i := range v.NumField() {
		f := v.Type().Field(i)
		out = append(out, role{f.Name, f.Tag.Get("css"), v.Field(i).String()})
	}
	return out
}

func css(c any) string {
	var out []string
	for _, r := range rolesOf(c) {
		if r.css == "glow" {
			v := swiftNumber(r.value)
			var n uint32
			_, _ = fmt.Sscanf(v, "0x%X", &n)
			r.value = strings.Replace(fmt.Sprintf("rgba(%d,%d,%d,%g)", n>>16, n>>8&255, n&255, GlowAlpha), "0.", ".", 1)
		}
		out = append(out, "--"+r.css+":"+r.value)
	}
	return strings.Join(out, ";")
}

// pageColors: data-theme stands on the root and on a picker's preview, which
// is dark on a light page too; the light appearance is the root's alone.
func pageColors() string {
	var b strings.Builder
	fmt.Fprintf(&b, ":root,[data-theme]{%s}\n", css(FixedDark))
	for i, t := range Themes {
		at := fmt.Sprintf("[data-theme=%q]", t.ID)
		if i == 0 {
			at = ":root," + at
		}
		fmt.Fprintf(&b, "%s{%s}\n", at, css(t.Colors))
	}
	fmt.Fprintf(&b, "@media(prefers-color-scheme:light){:root:root{%s;%s}}\n", css(Light), css(FixedLight))
	return b.String()
}

func pageThemes() string {
	var list [][2]string
	for _, t := range Themes {
		list = append(list, [2]string{t.ID, t.Name})
	}
	b, _ := json.Marshal(list)
	return "const themes=" + string(b) + ";\n"
}

func swiftNumber(hex string) string { return "0x" + strings.ToUpper(hex[1:]) }

func lowerFirst(s string) string { return strings.ToLower(s[:1]) + s[1:] }

func swiftColors(c Colors) string {
	var out []string
	for _, r := range rolesOf(c) {
		out = append(out, lowerFirst(r.field)+": "+swiftNumber(r.value))
	}
	return "ThemeColors(" + strings.Join(out, ", ") + ")"
}

func swiftThemes() string {
	var b strings.Builder
	b.WriteString(`// Generated from internal/menubar/theme_table.go; do not edit.
// CUEJACK_UPDATE_THEMES=1 make test PKGS=./internal/menubar RUN=TestThemeFilesAreTheTables

/// The values that differ between the dark themes, one per role.
struct ThemeColors: Sendable, Equatable {
`)
	for _, r := range rolesOf(Light) {
		fmt.Fprintf(&b, "    let %s: UInt32\n", lowerFirst(r.field))
	}
	fmt.Fprintf(&b, `
    /// The light appearance. No theme changes it.
    static let light = %s
}

/// A dark theme.
struct DarkTheme: Sendable, Identifiable, Equatable {
    let id, name: String
    let colors: ThemeColors

    /// In the picker's order; the first is the default.
    static let all: [DarkTheme] = [
`, swiftColors(Light))
	for _, t := range Themes {
		fmt.Fprintf(&b, "        DarkTheme(id: %q, name: %q, colors: %s),\n", t.ID, t.Name, swiftColors(t.Colors))
	}
	b.WriteString("    ]\n}\n\n/// The dark values that every theme has alike.\nenum FixedColors {\n")
	for _, r := range rolesOf(FixedDark) {
		fmt.Fprintf(&b, "    static let %s: UInt32 = %s\n", lowerFirst(r.field), swiftNumber(r.value))
	}
	fmt.Fprintf(&b, "    /// The alpha that glow is drawn at.\n    static let glowAlpha = %g\n}\n", GlowAlpha)
	return b.String()
}

func row(cells ...string) string { return "| " + strings.Join(cells, " | ") + " |\n" }

// designTables are the design document's values and measures.
func designTables() string {
	var b strings.Builder
	head := []string{"Name"}
	for _, p := range palettes() {
		head = append(head, p.name)
	}
	line := strings.Repeat("|---", len(head)) + "|\n"
	b.WriteString(row(head...) + line)
	for i, r := range rolesOf(Light) {
		cells := []string{r.css}
		for _, p := range palettes() {
			cells = append(cells, rolesOf(p.Colors)[i].value)
		}
		b.WriteString(row(cells...))
	}
	b.WriteString("\nThe same in every dark theme:\n\n" + row("Name", "Dark", "Light") + "|---|---|---|\n")
	for i, r := range rolesOf(FixedDark) {
		b.WriteString(row(r.css, r.value, rolesOf(FixedLight)[i].value))
	}
	b.WriteString("\nMeasured (WCAG 2 contrast, the lowest of each line's pairs; OKLCH hue):\n\n" + row(append([]string{"What", "On", "At least"}, head[1:]...)...) + "|---|---|---" + strings.Repeat("|---", len(head)-1) + "|\n")
	for _, m := range measures {
		cells := []string{m.what, m.on, fmt.Sprintf("%g", m.least)}
		for i, p := range palettes() {
			if m.dark && i == len(Themes) {
				cells = append(cells, "—")
			} else {
				cells = append(cells, fmt.Sprintf("%.2f", m.lowest(p)))
			}
		}
		b.WriteString(row(cells...))
	}
	near := []string{"closest hues", "", "15°"}
	for _, p := range palettes() {
		pair, d := p.closest()
		near = append(near, fmt.Sprintf("%s %.0f°", pair, d))
	}
	b.WriteString(row(near...))
	return b.String()
}

func TestThemeFilesAreTheTables(t *testing.T) {
	update := testenv.FixtureOption(t, "CUEJACK_UPDATE_THEMES") != ""
	for _, f := range []struct {
		path, open, shut string
		want             string
	}{
		{"web/index.html", "/* colours: generated from theme_table.go */\n", "/* colours end */", pageColors()},
		{"web/index.html", "// themes: generated from theme_table.go\n", "// themes end", pageThemes()},
	} {
		got, err := os.ReadFile(f.path)
		if err != nil && (f.open != "" || !os.IsNotExist(err)) {
			t.Fatal(err)
		}
		next := []byte(f.want)
		if f.open != "" {
			i, j := bytes.Index(got, []byte(f.open)), bytes.Index(got, []byte(f.shut))
			if i < 0 || j < i {
				t.Fatalf("%s has no mark %q", f.path, f.open)
			}
			next = []byte(string(got[:i+len(f.open)]) + f.want + string(got[j:]))
		}
		if bytes.Equal(got, next) {
			continue
		}
		if !update {
			t.Errorf("%s is not the table's; generate it: CUEJACK_UPDATE_THEMES=1 make test PKGS=./internal/menubar RUN=TestThemeFilesAreTheTables", f.path)
			continue
		}
		if err := os.WriteFile(f.path, next, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The menu bar's badge is needs with its mark in on-needs, in each file that
// assets/brand/build.py writes from the design document's table: the exact values, not
// near ones.
func TestBadgeIsTheTables(t *testing.T) {
	for name, c := range map[string]Colors{"menubar-needs-you-dark": DefaultTheme().Colors, "menubar-needs-you": Light} {
		svg := string(read(t, "../../assets/brand/"+name+".svg"))
		pdf := string(read(t, "../../assets/brand/"+name+".pdf"))
		pixels := map[string]int{}
		img, err := png.Decode(bytes.NewReader(read(t, "../../assets/brand/"+name+"@2x.png")))
		if err != nil {
			t.Fatal(err)
		}
		for y := range img.Bounds().Dy() {
			for x := range img.Bounds().Dx() {
				p := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				pixels[fmt.Sprintf("#%02x%02x%02x", p.R, p.G, p.B)]++
			}
		}
		for role, hex := range map[string]string{"needs": c.Needs, "on-needs": c.OnNeeds} {
			var n [3]string
			for i := range n {
				v, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
				n[i] = strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.3f", float64(v)/255), "0"), ".")
			}
			if !strings.Contains(svg, `fill="`+hex+`"`) || !strings.Contains(pdf, strings.Join(n[:], " ")+" rg\n") || pixels[hex] == 0 {
				t.Errorf("%s has not %s, %s; write it again (assets/brand/README.md): svg %v, pdf %v, png %d pixels", name, role, hex,
					strings.Contains(svg, `fill="`+hex+`"`), strings.Contains(pdf, strings.Join(n[:], " ")+" rg\n"), pixels[hex])
			}
		}
	}
}
