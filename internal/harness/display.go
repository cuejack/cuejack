package harness

import (
	"cmp"
	"regexp"
	"strings"
)

// Display is how the owner's screens show a harness: its one source.
type Display struct {
	// Name is the harness's name in a list, such as "Claude Code".
	Name string
	// Short names it in front of a word of its own ("Claude session") and on
	// its account's limits; "" when Name does it.
	Short string
	// Logo is its mark; without one the screens draw its initial.
	Logo Logo
	// ShortModel is a model's name in a narrow place; nil: as it is.
	ShortModel func(model string) string
	// UsageFrom names where a usage reading came from, by its Usage.Source;
	// a source that is not here has the short name.
	UsageFrom map[string]string
}

// Logo is a harness's mark: a path in a 24×24 box, filled by the even-odd
// rule with Fill, "#rrggbb" or "currentColor", the text's color. The menu bar
// draws it from here; the page's and the phone's tables are generated from it
// (TestHarnessLogosAreThePlugins).
type Logo struct {
	Fill, D string
}

// A Displayed plugin gives its harness's words and mark for the owner's
// screens. Every hosted and every attached plugin is one; a harness without
// one shows by its plugin's name.
type Displayed interface {
	Plugin
	Display() Display
}

func (r *Registry) display(name string) Display {
	if r == nil {
		return Display{}
	}
	if p, ok := r.plugins[name].(Displayed); ok {
		return p.Display()
	}
	return Display{}
}

// DisplayName is the harness's name for the owner's screens; the plugin's
// name itself when no plugin of that name gives one.
func (r *Registry) DisplayName(name string) string {
	return cmp.Or(r.display(name).Name, name)
}

// ShortName is the harness's short name (Display.Short), else DisplayName.
func (r *Registry) ShortName(name string) string {
	return cmp.Or(r.display(name).Short, r.DisplayName(name))
}

// UsageFrom names where a provider's usage reading of that source came from;
// "" when no plugin says.
func (r *Registry) UsageFrom(provider, source string) string {
	d := r.display(provider)
	return cmp.Or(d.UsageFrom[source], d.Short, d.Name)
}

// ShortModel is a model's name in a narrow place, as the harness that runs it
// shortens it; the name as it is when its plugin does not or would leave none.
func (r *Registry) ShortModel(name, model string) string {
	if short := r.display(name).ShortModel; short != nil {
		return cmp.Or(short(model), model)
	}
	return model
}

// Logo is the harness's mark; false when no plugin gives one.
func (r *Registry) Logo(name string) (Logo, bool) {
	l := r.display(name).Logo
	return l, l.D != ""
}

// Logos are the marks of every plugin that has one, by the plugin's name.
func (r *Registry) Logos() map[string]Logo {
	out := map[string]Logo{}
	for name := range r.plugins {
		if l, ok := r.Logo(name); ok {
			out[name] = l
		}
	}
	return out
}

var modelVersion = regexp.MustCompile(`\d+(?:[.-]\d+)?`)

// ModelFamilies is a Display.ShortModel for a vendor whose model ids hold a
// family and a version: "claude-opus-5-5" with the family "opus" is
// "opus 5.5". An id of no family here only loses the vendor's prefix, so it
// stays readable.
func ModelFamilies(prefix string, families ...string) func(string) string {
	return func(model string) string {
		lower := strings.ToLower(model)
		for _, family := range families {
			if strings.Contains(lower, family) {
				version := strings.ReplaceAll(modelVersion.FindString(lower), "-", ".")
				return strings.TrimSpace(family + " " + version)
			}
		}
		return strings.TrimPrefix(model, prefix)
	}
}
