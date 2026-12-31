package menubar

import (
	"encoding/binary"
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// The page to show has its font inside and may load nothing.
func TestPageHasItsFont(t *testing.T) {
	page := Page(DefaultTheme().ID)
	if strings.Contains(page, fontFile) || strings.Count(page, `url("data:font/ttf;base64,AAEAAA`) != 1 {
		t.Error("the font is not in the page")
	}
	policy := regexp.MustCompile(`Content-Security-Policy" content="([^"]*)"`).FindStringSubmatch(page)
	want := "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'none'; img-src 'none'; font-src data:; frame-src 'none'; base-uri 'none'; form-action 'none'"
	if policy == nil || policy[1] != want {
		t.Errorf("the page's policy is %q", policy)
	}
}

// A name is in the headings' letters only when the font has each
// of its characters. The page's list is the font's own, without its control
// characters and its private one.
func TestTheLettersAreTheFonts(t *testing.T) {
	list := regexp.MustCompile(`const inLetters=(/.*/);`).FindStringSubmatch(HTML)
	if list == nil {
		t.Fatal("the page has no inLetters")
	}
	node := webNode(t)
	script := `const r=` + list[1] + `;let s='';for(let i=0;i<65536;i++)s+=r.test(String.fromCharCode(i))?'1':'0';process.stdout.write(s)`
	out, err := exec.Command(node, "-e", script).Output()
	if err != nil || len(out) != 65536 {
		t.Fatalf("%d characters: %v", len(out), err)
	}
	has := fontCharacters(t, headingFont)
	for c := range out {
		want := has[uint16(c)] && c >= ' ' && c != 0x7f && c != 0xfeff && (c < 0xe000 || c > 0xf8ff)
		if want != (out[c] == '1') {
			t.Errorf("U+%04X: in the font %t, in the page's list %t", c, want, out[c] == '1')
		}
	}
}

// A name is in the headings' letters, Latin and Chinese, when the two fonts
// have each of its characters. The page asks for the Chinese one once, at the
// first name with a character that it may have, and reads the characters from its file.
func TestANameIsInTwoFontsOrInTheSystems(t *testing.T) {
	code := regexp.MustCompile(`(?s)const inLetters=.*?\nfunction projectSection`).FindString(HTML)
	if code == "" {
		t.Fatal("the page has no hasLetters")
	}
	script := `const asked=[],window={},send=a=>asked.push(a),document={fonts:{add(){}},querySelectorAll:()=>[]};
class FontFace{constructor(name,bytes){this.bytes=bytes;}async load(){return this;}}
` + strings.TrimSuffix(code, "function projectSection") + `
const names=['garden','сад','天气助手','checkout 重构','訂單處理','重构：结账页','结账 🚀','はなの庭','결제','龘'],now=()=>names.map(n=>hasLetters(n)?1:0).join('');
let raw='';process.stdin.on('data',d=>raw+=d).on('end',async()=>{const out=[now(),now()];await eval(raw);out.push(now(),asked.join());
let s='';for(let i=0;i<65536;i++)s+=song.has(i)?'1':'0';process.stdout.write(JSON.stringify([...out,s,song.has(0x20164)]));});`
	cmd := nodeCommand(webNode(t), "-e", script)
	cmd.Stdin = strings.NewReader(SongScript())
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var got [6]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for i, want := range []any{"1000000000", "1000000000", "1011110000", "song"} {
		if got[i] != want {
			t.Errorf("%d: %v, want %v", i, got[i], want)
		}
	}
	has := fontCharacters(t, songFont)
	for c, in := range got[4].(string) {
		if has[uint16(c)] != (in == '1') {
			t.Errorf("U+%04X: in the font %t", c, has[uint16(c)])
		}
	}
	if got[5] != true {
		t.Error("U+20164, a character of the general table past U+FFFF, is missing")
	}
	if _, err := DecodeAction([]byte(`{"action":"song"}`)); err != nil {
		t.Error(err)
	}
}

// fontCharacters reads the font's character map (cmap, format 4).
func fontCharacters(t *testing.T, font []byte) map[uint16]bool {
	t.Helper()
	u16 := func(at int) int { return int(binary.BigEndian.Uint16(font[at:])) }
	u32 := func(at int) int { return int(binary.BigEndian.Uint32(font[at:])) }
	cmap := 0
	for i := range u16(4) {
		if entry := 12 + 16*i; string(font[entry:entry+4]) == "cmap" {
			cmap = u32(entry + 8)
		}
	}
	table := cmap + u32(cmap+8)
	if cmap == 0 || u16(table) != 4 {
		t.Fatal("the font has no character map of format 4")
	}
	segments, has := u16(table+6), map[uint16]bool{} // segments: twice their number, the size of each column
	for i := 0; i < segments; i += 2 {
		end, start := u16(table+14+i), u16(table+16+segments+i)
		delta, at := u16(table+16+2*segments+i), table+16+3*segments+i
		for c := start; c <= end; c++ {
			glyph := c
			if offset := u16(at); offset != 0 {
				glyph = u16(at + offset + 2*(c-start))
				if glyph == 0 {
					continue
				}
			}
			has[uint16(c)] = uint16(glyph+delta) != 0
		}
	}
	return has
}
