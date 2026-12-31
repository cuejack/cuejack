package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/testenv"
)

// The harness logos of the menu bar's page and of the phone are generated
// from the plugins (Display.Logo): the phone has no reader of SVG
// paths, so they are assets of the app. Every build knows every plugin, so a phone shows a harness that only one of its
// Macs has.
const (
	logoPage   = "../menubar/web/index.html"
	logoOpen   = "// harness logos: generated from the plugins (internal/cli/logos_test.go)\n"
	logoShut   = "// harness logos end\n"
	phoneLogos = "../../apps/ios/App/Activity/HarnessLogos.swift"
	logoAssets = "../../apps/ios/App/Sources/Assets.xcassets"
	logoUpdate = "CUEJACK_UPDATE_LOGOS=1 make test PKGS=./internal/cli RUN=TestHarnessLogosAreThePlugins"
)

// pageWithLogos is page with its table of plugins.
func pageWithLogos(page []byte, plugins *harness.Registry) ([]byte, error) {
	i, j := bytes.Index(page, []byte(logoOpen)), bytes.Index(page, []byte(logoShut))
	if i < 0 || j < i {
		return nil, fmt.Errorf("the page has no marks for the harness logos")
	}
	type logo struct {
		Label string `json:"label"`
		Fill  string `json:"fill"`
		D     string `json:"d"`
	}
	table := map[string]logo{}
	for key, l := range plugins.Logos() {
		table[key] = logo{plugins.DisplayName(key), l.Fill, l.D}
	}
	b, err := json.Marshal(table)
	if err != nil {
		return nil, err
	}
	return slices.Concat(page[:i], []byte(logoOpen), []byte("const logos="), b, []byte(";\n"), page[j:]), nil
}

// phoneLogoFiles are the phone's generated files by path. A logo in the text's
// color is a template: the view that draws it gives the color.
func phoneLogoFiles(plugins *harness.Registry) map[string][]byte {
	files := map[string][]byte{}
	var b strings.Builder
	b.WriteString("// Generated from the harness plugins; do not edit.\n// " + logoUpdate + "\n\nextension HarnessLogo {\n    static let all: [String: HarnessLogo] = [\n")
	logos := plugins.Logos()
	for _, key := range slices.Sorted(maps.Keys(logos)) {
		fill, intent := logos[key].Fill, "original"
		if fill == "currentColor" {
			fill, intent = "#000000", "template"
		}
		fmt.Fprintf(&b, "        %q: HarnessLogo(asset: %q, label: %q, template: %t),\n", key, "harness-"+key, plugins.DisplayName(key), intent == "template")
		set := filepath.Join(logoAssets, "harness-"+key+".imageset")
		files[filepath.Join(set, key+".svg")] = fmt.Appendf(nil, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"24\" height=\"24\" viewBox=\"0 0 24 24\"><path fill=\"%s\" fill-rule=\"evenodd\" d=\"%s\"/></svg>\n", fill, logos[key].D)
		files[filepath.Join(set, "Contents.json")] = fmt.Appendf(nil, `{
  "images": [
    {
      "filename": "%s.svg",
      "idiom": "universal"
    }
  ],
  "info": {
    "author": "xcode",
    "version": 1
  },
  "properties": {
    "preserves-vector-representation": true,
    "template-rendering-intent": "%s"
  }
}
`, key, intent)
	}
	b.WriteString("    ]\n}\n")
	files[phoneLogos] = []byte(b.String())
	return files
}

// The page's table, the phone's table and its assets are the plugins', byte
// for byte, and no other logo stands beside them.
func TestHarnessLogosAreThePlugins(t *testing.T) {
	check := func(t *testing.T, path string, want []byte) {
		got, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Equal(got, want) {
			return
		}
		if testenv.FixtureOption(t, "CUEJACK_UPDATE_LOGOS") == "" {
			t.Errorf("%s is not the plugins'; generate it: %s", path, logoUpdate)
			return
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	page, err := os.ReadFile(logoPage)
	if err != nil {
		t.Fatal(err)
	}
	next, err := pageWithLogos(page, harnesses)
	if err != nil {
		t.Fatal(err)
	}
	check(t, logoPage, next)
	t.Run("phone", func(t *testing.T) {
		testenv.PhoneApp(t, filepath.Dir(phoneLogos))
		files := phoneLogoFiles(harnesses)
		for _, path := range slices.Sorted(maps.Keys(files)) {
			check(t, path, files[path])
		}
		sets, err := filepath.Glob(filepath.Join(logoAssets, "harness-*.imageset", "*"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range sets {
			if files[path] == nil {
				t.Errorf("%s is no plugin's logo: remove it", path)
			}
		}
	})
}
