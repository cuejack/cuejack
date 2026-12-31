// Package seedtest checks a provider plugin's seed catalog against the
// adapter's own lists, recorded by the phase-c-probes discovery run in testdata/providers.json.
package seedtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// Probe is the probe's record, relative to a test of internal/cli or of
// another package one level below internal (Go tests run in their package
// directory; compiled source paths are module-relative under -trimpath).
var Probe = filepath.Join("..", "harness", "seedtest", "testdata", "providers.json")

// CheckRecord compares seed with the non-bare run of provider in the probe
// record at path (Probe, or in Probe's form: a plugin without a discovery run
// keeps the record of its own probe): the same model ids with the same
// efforts, the same mode ids, a description on each, and highPermission on
// exactly the modes named. The capability conformance test runs it for every
// hosted plugin. A launch mode of the seed is in no adapter's list, so the
// mode list compares without it; its marks count.
func CheckRecord(t *testing.T, seed harness.Catalog, provider, path string, highPermission ...string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	type value struct {
		Value string `json:"value"`
	}
	var probe struct {
		Adapters []struct {
			Adapter string `json:"adapter"`
			Bare    bool   `json:"bare"`
			Session struct {
				Options map[string]struct {
					Values []value `json:"values"`
				} `json:"options"`
			} `json:"session"`
			PerModel map[string]struct {
				Effort *struct {
					Values []value `json:"values"`
				} `json:"effort"`
			} `json:"perModel"`
		} `json:"adapters"`
	}
	if err := json.Unmarshal(b, &probe); err != nil {
		t.Fatal(err)
	}
	ids := func(vs []value) []string {
		var out []string
		for _, v := range vs {
			out = append(out, v.Value)
		}
		return out
	}
	for _, a := range probe.Adapters {
		if a.Adapter != provider || a.Bare {
			continue
		}
		want := map[string][]string{}
		for id, m := range a.PerModel {
			if id == "fixture" { // the probe's own configured model
				continue
			}
			want[id] = []string{}
			if m.Effort != nil {
				want[id] = ids(m.Effort.Values)
			}
		}
		got := map[string][]string{}
		for _, m := range seed.Models {
			got[m.ID] = m.Efforts
			if m.Description == "" || strings.Contains(m.Description, "\n") {
				t.Errorf("model %s: a one-line description is required", m.ID)
			}
		}
		if len(got) != len(want) {
			t.Errorf("models: seed %v, probe %v", got, want)
		}
		for id, efforts := range want {
			if !slices.Equal(got[id], efforts) {
				t.Errorf("model %s efforts: seed %v, probe %v", id, got[id], efforts)
			}
		}
		var modes, flagged []string
		for _, m := range seed.Modes {
			if m.ACPMode == "" {
				modes = append(modes, m.ID)
			}
			if m.HighPermission {
				flagged = append(flagged, m.ID)
			}
			if m.Description == "" || strings.Contains(m.Description, "\n") {
				t.Errorf("mode %s: a one-line description is required", m.ID)
			}
		}
		if probeModes := ids(a.Session.Options["mode"].Values); !slices.Equal(modes, probeModes) {
			t.Errorf("modes: seed %v, probe %v", modes, probeModes)
		}
		if _, launch := seed.LaunchMode(seed.CuejackDefaultMode); !launch && !slices.Contains(modes, seed.CuejackDefaultMode) {
			t.Errorf("Cuejack default mode %q is not a listed mode", seed.CuejackDefaultMode)
		}
		if !slices.Contains(modes, seed.LimitedDefaultMode) || slices.Contains(flagged, seed.LimitedDefaultMode) {
			t.Errorf("limited default mode %q is not a listed mode without high permission", seed.LimitedDefaultMode)
		}
		if !slices.Equal(flagged, highPermission) {
			t.Errorf("high-permission modes: %v, want %v", flagged, highPermission)
		}
		return
	}
	t.Fatalf("the probe has no %s run", provider)
}
