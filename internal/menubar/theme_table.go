package menubar

// The colours of the owner's screens: the one
// place that has their values, but for the terminal's cards, which have a
// fixed set of their own (shared/look.jsx). The popover's CSS, the phone's
// Themes.swift and the design document's tables are generated from it
// (theme_gen_test.go), the island, the menu bar icon and the cards read it,
// and theme_test.go measures it. A new dark theme is one entry of Themes.

// CardPaper and CardInk are a card's own in every theme and appearance.
const CardPaper, CardInk = "#edebe4", "#14171c"

// Colors are the values that differ between themes, one per role; the css
// tag is the role's name.
type Colors struct {
	Bg        string `css:"bg"`
	Well      string `css:"well"`
	Chip      string `css:"chip"`
	Raised    string `css:"raised"`
	Sep       string `css:"sep"`
	Border    string `css:"border"`
	Text      string `css:"text"`
	Text2     string `css:"text2"`
	Text3     string `css:"text3"`
	BrandSoft string `css:"brand-soft"`
	OnBrand   string `css:"on-brand"`
	Live      string `css:"live"`
	Needs     string `css:"needs"`
	NeedsBg   string `css:"needs-bg"`
	OnNeeds   string `css:"on-needs"`
	Caution   string `css:"caution"`
	Fail      string `css:"fail"`
	Info      string `css:"info"`
	// CardWork is the face of a card at work.
	CardWork string `css:"card-work"`
}

// Theme is a dark theme. ID is what a device keeps of the choice.
type Theme struct {
	ID, Name string
	Colors
}

// Themes are the dark themes in the picker's order; the first is the
// default.
var Themes = []Theme{
	{"graphite", "Graphite", Colors{
		Bg: "#141517", Well: "#1d1f21", Chip: "#2a2d30", Raised: "#33363a", Sep: "#282b2d", Border: "#7c8187",
		Text: "#e6e7e4", Text2: "#b8bbb8", Text3: "#929593",
		BrandSoft: "#ac563f", OnBrand: "#141517",
		Live: "#8abeb7", Needs: "#f0c674", NeedsBg: "#29241a", OnNeeds: "#141517", Caution: "#de935f", Fail: "#e0717a", Info: "#81a2be",
		CardWork: "#284144",
	}},
	{"slate", "Slate", Colors{
		Bg: "#1d1f21", Well: "#242628", Chip: "#2a2d30", Raised: "#33363a", Sep: "#313437", Border: "#7f848a",
		Text: "#e6e7e4", Text2: "#bdc0bd", Text3: "#999c9a",
		BrandSoft: "#b15b44", OnBrand: "#1d1f21",
		Live: "#8abeb7", Needs: "#f0c674", NeedsBg: "#302b20", OnNeeds: "#1d1f21", Caution: "#de935f", Fail: "#e0717a", Info: "#81a2be",
		CardWork: "#2b4649",
	}},
	{"umber", "Umber", Colors{
		Bg: "#191817", Well: "#23211f", Chip: "#2f2c29", Raised: "#383430", Sep: "#2e2b28", Border: "#857e75",
		Text: "#ebe7df", Text2: "#c0b9ae", Text3: "#9b948a",
		BrandSoft: "#ae5841", OnBrand: "#191817",
		Live: "#8abeb7", Needs: "#f0c674", NeedsBg: "#2d2718", OnNeeds: "#191817", Caution: "#de935f", Fail: "#e0717a", Info: "#81a2be",
		CardWork: "#2b413d",
	}},
	{"felt", "Felt", Colors{
		Bg: "#111614", Well: "#171e1b", Chip: "#242f2a", Raised: "#2c3732", Sep: "#26312c", Border: "#70827a",
		Text: "#edebe4", Text2: "#b6c0ba", Text3: "#8c9a93",
		BrandSoft: "#ac563f", OnBrand: "#111614",
		Live: "#7fb8a8", Needs: "#e8c35a", NeedsBg: "#25200f", OnNeeds: "#111614", Caution: "#c98a3e", Fail: "#de5d7a", Info: "#8fb3c7",
		CardWork: "#24423b",
	}},
}

// Light is the light appearance. No theme changes it.
var Light = Colors{
	Bg: "#f2f1eb", Well: "#faf9f5", Chip: "#e6e6de", Raised: "#fdfcf9", Sep: "#d8dad2", Border: "#74807a",
	Text: "#141b18", Text2: "#4b5751", Text3: "#5b6861",
	BrandSoft: "#c4755b", OnBrand: "#ffffff",
	Live: "#2b725f", Needs: "#856000", NeedsBg: "#fbf3da", OnNeeds: "#ffffff", Caution: "#945414", Fail: "#b8325a", Info: "#2c6086",
	CardWork: "#d3e3dc",
}

// FixedColors are the values that every dark theme has alike.
type FixedColors struct {
	Brand string `css:"brand"`
	// Glow is drawn at GlowAlpha.
	Glow      string `css:"glow"`
	Ember     string `css:"ember"`
	EmberGlow string `css:"ember-glow"`
	Char      string `css:"char"`
	KindIn    string `css:"kind-in"`
	KindOut   string `css:"kind-out"`
	KindCw    string `css:"kind-cw"`
	KindCr    string `css:"kind-cr"`
}

// GlowAlpha is the alpha of Glow.
const GlowAlpha = .7

// FixedDark and FixedLight are the fixed values by appearance.
var (
	FixedDark = FixedColors{
		Brand: "#ec6e4e", Glow: "#6ec8e6", Ember: "#ffe2b8", EmberGlow: "#ff8a4c", Char: "#3b2a20",
		KindIn: "#4a90d9", KindOut: "#d472a8", KindCw: "#9d7fe6", KindCr: "#2fa585",
	}
	FixedLight = FixedColors{
		Brand: "#ad3c19", Glow: "#6ec8e6", Ember: "#ffd59a", EmberGlow: "#f07a3a", Char: "#5a3a26",
		KindIn: "#2a6fbd", KindOut: "#a83876", KindCw: "#7453c4", KindCr: "#16896a",
	}
)
