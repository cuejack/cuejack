package menubar

import (
	_ "embed"
	"encoding/base64"
	"strings"
)

// HTML is the popover's page as its file has it; Page is the page to show.
//
//go:embed web/index.html
var HTML string

// headingFont is the font of the wordmark and of the Latin letters of a
// project's name, unchanged, weights 100 to 900 (SIL OFL 1.1, web/OFL-GrenzeGotisch.txt). Headings have
// a character of their own; the lists under them stay in the system's font.
//
//go:embed web/GrenzeGotisch\[wght\].ttf
var headingFont []byte

// songFont has the Chinese characters of a project's name: Noto Serif SC at
// weight 900, cut and renamed (SIL OFL 1.1, web/OFL-NotoSerifSC.txt).
//
//go:embed web/CuejackSongSC-Black.ttf
var songFont []byte

// SongScript gives the page songFont. The page asks for it (action "song")
// when a name needs it: most pages never hold its bytes.
func SongScript() string {
	return `window.cuejackSong("` + base64.StdEncoding.EncodeToString(songFont) + `")`
}

// fontFile is where the page's file names the headings' font.
const fontFile = `url("GrenzeGotisch[wght].ttf")`

// withFont is page with the font's bytes in place of its file: the page loads
// nothing (its Content Security Policy allows a data: font only). web/page.cjs
// does the same for the browser checks.
func withFont(page string) string {
	return strings.Replace(page, fontFile, `url("data:font/ttf;base64,`+base64.StdEncoding.EncodeToString(headingFont)+`")`, 1)
}
