package menubar

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
)

// The contrast measures of the design, from theme_table.go alone: a theme that
// breaks one fails here, and the table of theme_gen_test.go shows them.

// linear are a #rrggbb colour's sRGB channels, linear.
func linear(hex string) (c [3]float64) {
	for i := range c {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			panic("not a colour: " + hex)
		}
		x := float64(v) / 255
		if x <= .04045 {
			c[i] = x / 12.92
		} else {
			c[i] = math.Pow((x+.055)/1.055, 2.4)
		}
	}
	return c
}

func luminance(hex string) float64 {
	c := linear(hex)
	return .2126*c[0] + .7152*c[1] + .0722*c[2]
}

// contrast is WCAG 2's.
func contrast(a, b string) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + .05) / (min(x, y) + .05)
}

// hue is OKLCH's, in degrees.
func hue(hex string) float64 {
	c := linear(hex)
	l := math.Cbrt(.4122214708*c[0] + .5363325363*c[1] + .0514459088*c[2])
	m := math.Cbrt(.2119034982*c[0] + .6806995451*c[1] + .1073969566*c[2])
	s := math.Cbrt(.0883024619*c[0] + .2817188376*c[1] + .6299787005*c[2])
	a := 1.9779984951*l - 2.4285922050*m + .4505937099*s
	b := .0259040371*l + .7827717662*m - .8086757660*s
	return math.Mod(math.Atan2(b, a)*180/math.Pi+360, 360)
}

func apart(a, b string) float64 {
	d := math.Abs(hue(a) - hue(b))
	return min(d, 360-d)
}

// palettes are the dark themes and, last, the light appearance.
type palette struct {
	name string
	Colors
	FixedColors
}

func palettes() (out []palette) {
	for _, t := range Themes {
		out = append(out, palette{t.Name, t.Colors, FixedDark})
	}
	return append(out, palette{"Light", Light, FixedLight})
}

// measure is a contrast that every theme keeps: what lies on what, at least
// how much. dark leaves the light appearance out.
type measure struct {
	what, on string
	least    float64
	dark     bool
	pairs    func(palette) [][2]string
}

func each(fg, bg []string) (out [][2]string) {
	for _, f := range fg {
		for _, b := range bg {
			out = append(out, [2]string{f, b})
		}
	}
	return out
}

var measures = []measure{
	{"`text`, `text2`, `live`, `needs`, `info`", "every surface", 4.5, false, func(p palette) [][2]string {
		return each([]string{p.Text, p.Text2, p.Live, p.Needs, p.Info}, []string{p.Bg, p.Well, p.Chip, p.Raised, p.NeedsBg})
	}},
	{"`text3`, `brand`, `caution`", "`bg` `well` `chip` `needs-bg`", 4.5, false, func(p palette) [][2]string {
		return each([]string{p.Text3, p.Brand, p.Caution}, []string{p.Bg, p.Well, p.Chip, p.NeedsBg})
	}},
	{"`fail`", "`bg` `well` `needs-bg`", 4.5, false, func(p palette) [][2]string {
		return each([]string{p.Fail}, []string{p.Bg, p.Well, p.NeedsBg})
	}},
	{"marks: `text3`, `brand`, `caution`, `fail`", "`raised` (and `fail` on `chip`)", 3, false, func(p palette) [][2]string {
		return append(each([]string{p.Text3, p.Brand, p.Caution, p.Fail}, []string{p.Raised}), [2]string{p.Fail, p.Chip})
	}},
	{"`border`", "every surface", 3, false, func(p palette) [][2]string {
		return each([]string{p.Border}, []string{p.Bg, p.Well, p.Chip, p.Raised, p.NeedsBg})
	}},
	{"`on-brand`", "`brand` `fail`", 4.5, false, func(p palette) [][2]string {
		return each([]string{p.OnBrand}, []string{p.Brand, p.Fail})
	}},
	{"`on-needs`", "`needs`", 4.5, false, func(p palette) [][2]string { return [][2]string{{p.OnNeeds, p.Needs}} }},
	{"`brand-soft` bars", "`well`", 3, false, func(p palette) [][2]string { return [][2]string{{p.BrandSoft, p.Well}} }},
	{"a logo's paper", "`card-work` `chip`", 4.5, true, func(p palette) [][2]string { return each([]string{CardPaper}, []string{p.CardWork, p.Chip}) }},
	{"a card's edge: `live`, `caution`; `text3`", "`card-work`; `chip`", 3, true, func(p palette) [][2]string {
		return append(each([]string{p.Live, p.Caution}, []string{p.CardWork}), [2]string{p.Text3, p.Chip})
	}},
	{"a card's ink", "`needs` `info` `fail` `live`", 4.5, true, func(p palette) [][2]string {
		return each([]string{CardInk}, []string{p.Needs, p.Info, p.Fail, p.Live})
	}},
}

func (m measure) lowest(p palette) float64 {
	low := math.Inf(1)
	for _, x := range m.pairs(p) {
		low = min(low, contrast(x[0], x[1]))
	}
	return low
}

// hues are the colours that carry a meaning, by name.
func (p palette) hues() []struct{ name, hex string } {
	return []struct{ name, hex string }{{"fail", p.Fail}, {"brand", p.Brand}, {"caution", p.Caution}, {"needs", p.Needs}, {"live", p.Live}, {"info", p.Info}}
}

// closest are the two hues that are nearest each other.
func (p palette) closest() (pair string, degrees float64) {
	h := p.hues()
	degrees = 360
	for i, a := range h {
		for _, b := range h[i+1:] {
			if d := apart(a.hex, b.hex); d < degrees {
				pair, degrees = a.name+"/"+b.name, d
			}
		}
	}
	return pair, degrees
}

// The measures in every theme and in the light appearance.
func TestThemeMeasures(t *testing.T) {
	seen := map[string]bool{}
	for i, p := range palettes() {
		light := i == len(Themes)
		for _, m := range measures {
			if m.dark && light {
				continue
			}
			for _, x := range m.pairs(p) {
				if c := contrast(x[0], x[1]); c < m.least {
					t.Errorf("%s: %s on %s: %s on %s is %.2f:1, want %g", p.name, m.what, m.on, x[0], x[1], c, m.least)
				}
			}
		}
		if pair, d := p.closest(); d < 15 {
			t.Errorf("%s: %s are %.1f degrees apart, want 15", p.name, pair, d)
		}
		if light {
			continue
		}
		// Each level a little lighter, no black; a neutral's tint is
		// seen only at a glance.
		levels := []string{"#000000", p.Bg, p.Well, p.Chip, p.Raised}
		for i, hex := range levels[1:] {
			if luminance(hex) <= luminance(levels[i]) {
				t.Errorf("%s: level %d, %s, is not lighter than the one below", p.name, i, hex)
			}
			var lo, hi uint64 = 255, 0
			for c := range 3 {
				v, _ := strconv.ParseUint(hex[1+2*c:3+2*c], 16, 8)
				lo, hi = min(lo, v), max(hi, v)
			}
			if hi-lo > maxTint {
				t.Errorf("%s: %s has %d levels between its channels, want at most %d", p.name, hex, hi-lo, maxTint)
			}
		}
		if seen[p.name] || !regexp.MustCompile(`^[a-z]+$`).MatchString(Themes[i].ID) {
			t.Errorf("%s: a theme needs a name and an id of its own", p.name)
		}
		seen[p.name] = true
	}
}

// A field's hint is text and reads on each ground that has a field: the role
// that .hint and ::placeholder really have, measured on the phone's rows
// (well), boxes (chip) and composer (raised), and on the Mac's fields (bg).
func TestFieldHints(t *testing.T) {
	role := func(file, pattern string) string {
		m := regexp.MustCompile(pattern).FindSubmatch(read(t, file))
		if m == nil {
			t.Fatalf("%s: no hint like %s", file, pattern)
		}
		return strings.ToLower(string(m[1]))
	}
	hints := func(t *testing.T, hint string, all []palette, grounds ...string) {
		for _, p := range all {
			value := map[string]string{}
			for _, r := range rolesOf(p.Colors) {
				value[r.css] = r.value
			}
			for _, ground := range grounds {
				if c := contrast(value[hint], value[ground]); c < 4.5 {
					t.Errorf("%s: a hint, %s on %s, is %.2f:1, want 4.5", p.name, hint, ground, c)
				}
			}
		}
	}
	hints(t, role("web/index.html", `::placeholder\{color:var\(--([\w-]+)\)`), palettes(), "bg")
	const phone = "../../apps/ios/App/Sources/Theme.swift"
	testenv.PhoneApp(t, phone)
	// The phone is dark only.
	hints(t, role(phone, `func hint\(.*foregroundStyle\(Ink\.(\w+)\)`), palettes()[:len(Themes)], "well", "chip", "raised")
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// maxTint is the bound, in levels of 255 between a surface's channels.
const maxTint = 12

// No colour is written outside the table. What may be is named here: a
// mask's black, a QR code, a maker's logo, the mark's white card, and the
// colours of a table's people with the ink of their initials.
func TestNoColourOutsideTheTable(t *testing.T) {
	page := HTML
	cut := func(open, shut string) {
		i := strings.Index(page, open)
		j := strings.Index(page, shut)
		if i < 0 || j < i {
			t.Fatalf("the page has no %q", open)
		}
		page = page[:i] + page[j:]
	}
	cut("/* colours: generated", "/* colours end */")
	cut("/* cards: generated", "/* cards end */")
	cut("// cards: generated", "// cards end")
	cut("const logos=", "\nfunction avatar(")
	cut("const personColors=", "\nfunction personColor(")
	for _, ok := range []string{`linear-gradient(#000 `, `,#000 `, `class="mark-card" fill="#ffffff"`, "color:#14171c;border:2px solid var(--well)", `bg.setAttribute('fill','#ffffff')`, `p.setAttribute('fill','#000000')`, "rgba(0,0,0,"} {
		page = strings.ReplaceAll(page, ok, "")
	}
	hex := regexp.MustCompile(`#[0-9a-fA-F]{6}\b|#[0-9a-fA-F]{3}\b|rgba?\(\d`)
	for _, at := range hex.FindAllStringIndex(page, -1) {
		t.Errorf("a colour outside the table in the page: %s", page[max(0, at[0]-60):min(len(page), at[1]+20)])
	}
	// The phone: its generated files have the values.
	root := "../../apps/ios/App"
	testenv.PhoneApp(t, root)
	number := regexp.MustCompile(`(hex|rgb): 0x[0-9a-fA-F]{6}\b|\bUIColor\.(system|label|secondary|tertiary|separator)|Color\.(red|green|blue|orange|yellow|gray|accentColor)\b`)
	field := regexp.MustCompile(`\b(TextField|SecureField)\("|\b(TextField|SecureField)\(hint`)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".swift" || strings.Contains(path, "/DerivedData/") {
			return err
		}
		switch d.Name() {
		case "Themes.swift", "CardArt.swift":
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if code, _, _ := strings.Cut(line, "//"); number.MatchString(code) {
				t.Errorf("a colour outside the table: %s:%d: %s", path, i+1, strings.TrimSpace(line))
			} else if field.MatchString(code) && !strings.Contains(code, "prompt: .hint(") {
				t.Errorf("a field with the system's hint colour: %s:%d: %s", path, i+1, strings.TrimSpace(line))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The file keeps the choice; a missing, broken or foreign one is the default.
func TestThemeStore(t *testing.T) {
	s := ThemeStore{Dir: t.TempDir()}
	if id, err := s.Load(); id != "graphite" || err != nil {
		t.Fatalf("a first start: %q, %v", id, err)
	}
	for _, theme := range Themes {
		if err := s.Save(theme.ID); err != nil {
			t.Fatal(err)
		}
		if id, err := s.Load(); id != theme.ID || err != nil {
			t.Fatalf("saved %q, read %q, %v", theme.ID, id, err)
		}
	}
	if err := s.Save("neon"); err == nil {
		t.Fatal("an unknown theme was saved")
	}
	if err := os.WriteFile(s.path(), []byte(strings.Repeat("x", 1<<16)), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Load(); id != "graphite" || err == nil {
		t.Fatalf("a broken file: %q, %v", id, err)
	}
	if err := (ThemeStore{Dir: filepath.Join(s.Dir, "gone")}).Save("felt"); err == nil {
		t.Fatal("a failed write said nothing")
	}
}

// The page has the theme before a script runs, and nothing else changes.
func TestPageHasTheTheme(t *testing.T) {
	for _, theme := range Themes {
		page := Page(theme.ID)
		if !strings.HasPrefix(page, fmt.Sprintf(`<!doctype html><html lang="en" data-theme=%q>`, theme.ID)) {
			t.Errorf("%s: the page starts with %.80s", theme.ID, page)
		}
		if strings.Replace(page, `data-theme="`+theme.ID, `data-theme="graphite`, 1) != withFont(HTML) {
			t.Errorf("%s: more than the theme changed", theme.ID)
		}
	}
	if Page("neon") != withFont(HTML) {
		t.Error("an unknown theme is not the default")
	}
	for raw, ok := range map[string]bool{`{"action":"theme","text":"umber"}`: true, `{"action":"theme","text":"neon"}`: false, `{"action":"theme"}`: false, `{"action":"theme","text":"umber","revision":1}`: false} {
		if _, err := DecodeAction([]byte(raw)); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}
