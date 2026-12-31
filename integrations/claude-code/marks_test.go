package claudecode

import (
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// TestMarksHaveABrandStar: each mark of the Mod, picture and Svg, is the
// card mark: a white card, its star in the theme's brand, an edge on light.
func TestMarksHaveABrandStar(t *testing.T) {
	js, err := Files.ReadFile("plugin/hooks/marks.js")
	if err != nil {
		t.Fatal(err)
	}
	_, object, _ := strings.Cut(string(js), "export const MARKS = ")
	var marks map[string]string
	if err := json.Unmarshal([]byte(object), &marks); err != nil {
		t.Fatal(err)
	}
	pictures, err := Files.ReadDir("plugin/assets")
	if err != nil || len(pictures) != 4 || len(marks) != 4 {
		t.Fatalf("%d pictures, %d marks, %v; want 4 of each", len(pictures), len(marks), err)
	}
	for name, svg := range marks {
		brand, edge := "#ad3c19", ` stroke="#74807a" stroke-width="1"`
		if strings.HasSuffix(name, "-dark") {
			brand, edge = "#ec6e4e", ""
		}
		if !strings.Contains(svg, `<path fill="#ffffff"`+edge+` d="M3.528 `) || !strings.Contains(svg, `<path fill="`+brand+`" d="M10.33 `) {
			t.Errorf("%s: no white card with a %s star: %s", name, brand, svg)
		}
		f, err := Files.Open("plugin/assets/" + name + ".png")
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(name, err)
		}
		// The star's centre and the card above it, in the 36 px picture.
		for _, p := range []struct {
			x, y int
			want string
		}{{17, 17, brand}, {16, 7, "#ffffff"}} {
			c := color.NRGBAModel.Convert(img.At(p.x, p.y)).(color.NRGBA)
			if got := fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B); got != p.want || c.A != 255 {
				t.Errorf("%s.png at %d,%d is %s (alpha %d), want %s", name, p.x, p.y, got, c.A, p.want)
			}
		}
	}
}
