// Package usagetest is the conformance table of harness.UsageProjector,
// for tests only. Every plugin that reports executor token usage runs the
// same cases through it, fed from its own fixture files. A fixture is one
// prompt result as the adapter sent it in a live probe: its key names,
// value types and numbers, and no text of a session. When an adapter
// update moves a field, a fixture recorded from it fails here.
//
// Only recorded payloads are fixtures. The cases a probe cannot give for
// every harness (zeros, an unreadable kind, an older projection, an
// unknown shape) are made here from the recorded normal result by one
// rule for all harnesses, so no payload is invented per harness.
package usagetest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

// The fixture files of a plugin, in its fixture directory.
const (
	// Normal is a turn that spent tokens.
	Normal = "normal.json"
	// NoUsage is a result that carries no usage (an early cancel).
	NoUsage = "no-usage.json"
	// Fallback is a result with a count and no model row. Only a plugin
	// that declares a fallback has it.
	Fallback = "fallback.json"
)

// unknownShape is usage under names no adapter uses: the same for every
// harness.
const unknownShape = `{"stopReason":"end_turn","tokenUsage":{"input":120,"output":450},"_meta":{"billing":{"models":[{"name":"a-model","tokens":{"input":120,"output":450}}]}}}`

// Want is what a plugin expects of its Normal fixture: the rows, exactly.
type Want struct {
	Normal []harness.ModelUsage
}

// Reported is a reported count.
func Reported(n int64) harness.TokenCount {
	return harness.TokenCount{State: harness.TokensReported, Value: n}
}

// NotGiven is a kind the source never gives.
var NotGiven = harness.TokenCount{State: harness.TokensNotGiven}

const limit = 256

// Keep reads a fixture and keeps its values under p's projection.
func Keep(t *testing.T, p harness.UsageProjector, dir, name string) []harness.UsageValue {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	kept, _, cut := p.UsageProjection().Keep(b, limit)
	if cut {
		t.Fatalf("%s: cut", name)
	}
	return kept
}

// Run runs the conformance cases for p with the fixtures in dir.
func Run(t *testing.T, p harness.UsageProjector, dir string, want Want) {
	projection, declared := p.UsageProjection(), p.UsageReports()
	if err := projection.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, k := range declared.Kinds {
		if !slices.Contains(harness.TokenKinds[:], k) {
			t.Fatalf("declared kind %q is not a token kind", k)
		}
	}
	if len(declared.Adapters) == 0 || declared.Projection != projection.ID {
		t.Fatalf("the declaration names no adapter for projection %s: %+v", projection.ID, declared)
	}
	if err := Declared(declared); err != nil {
		t.Fatal(err)
	}
	env := harness.TurnEnvelope{Adapter: declared.Adapters[0], Projection: projection.ID, Model: "envelope-model"}
	normal := Keep(t, p, dir, Normal)
	// Every kind's state follows the declaration, and no kind without a
	// report holds a number.
	checkKinds := func(t *testing.T, u harness.TurnUsage) {
		t.Helper()
		for _, m := range u.Models {
			for i, k := range m.Kinds() {
				state := harness.TokensNotGiven
				if slices.Contains(declared.Kinds, harness.TokenKinds[i]) {
					state = harness.TokensReported
				}
				if k.State != state || (k.State != harness.TokensReported && k.Value != 0) {
					t.Fatalf("model %q, %s = %+v, want state %s", m.Model, harness.TokenKinds[i], k, state)
				}
			}
		}
	}
	// with returns the normal values with every number replaced.
	with := func(number string) []harness.UsageValue {
		out := slices.Clone(normal)
		for i := range out {
			if out[i].Number != nil {
				n := json.Number(number)
				out[i].Number = &n
			}
		}
		return out
	}

	t.Run("normal", func(t *testing.T) {
		u := p.DecodeTurnUsage(env, normal)
		if !u.Usable() || u.Decoder != projection.ID {
			t.Fatalf("usage = %+v", u)
		}
		if !slices.Equal(u.Models, want.Normal) {
			t.Fatalf("rows\n %+v\nwant\n %+v", u.Models, want.Normal)
		}
		from := harness.ModelFromTurnEnd
		if declared.PerModel {
			from = harness.ModelFromAdapter
		}
		for _, m := range u.Models {
			if m.ModelFrom != from {
				t.Fatalf("model %q is from %s; the declaration gives %s", m.Model, m.ModelFrom, from)
			}
		}
	})
	t.Run("a kind the source does not give", func(t *testing.T) {
		checkKinds(t, p.DecodeTurnUsage(env, normal))
	})
	t.Run("zeros", func(t *testing.T) {
		u := p.DecodeTurnUsage(env, with("0"))
		if !u.Usable() {
			t.Fatalf("a turn of zeros is not usable: %+v", u)
		}
		checkKinds(t, u)
		for _, m := range u.Models {
			for _, k := range m.Kinds() {
				if k.Value != 0 {
					t.Fatalf("zeros: %+v", m)
				}
			}
		}
	})
	t.Run("an unreadable kind", func(t *testing.T) {
		// A count that is negative or a fraction is not a token count.
		for _, bad := range []string{"-1", "1.5", "1e400"} {
			u := p.DecodeTurnUsage(env, with(bad))
			if u.Usable() {
				t.Fatalf("counts of %s are usable: %+v", bad, u)
			}
			for _, m := range u.Models {
				for _, k := range m.Kinds() {
					if k.State == harness.TokensReported || k.Value != 0 {
						t.Fatalf("counts of %s: %+v", bad, m)
					}
				}
			}
		}
	})
	t.Run("an unknown shape", func(t *testing.T) {
		kept, dropped, _ := projection.Keep(json.RawMessage(unknownShape), limit)
		if u := p.DecodeTurnUsage(env, kept); len(kept) != 0 || dropped == 0 || u.Usable() {
			t.Fatalf("kept %v, dropped %d, usage %+v", kept, dropped, u)
		}
	})
	t.Run("an older projection", func(t *testing.T) {
		// A projection that no decoder knows.
		older := env
		older.Projection += ".older"
		if u := p.DecodeTurnUsage(older, normal); u.Check() != harness.ReasonUnknownProjection || u.Decoder != "" || len(u.Models) != 0 {
			t.Fatalf("an unknown projection is read: %+v", u)
		}
		// A projection that did not keep one of the counts yet: each kind
		// read from it is unreadable, never 0, and no other kind changes.
		full := p.DecodeTurnUsage(env, normal)
		paths, total := map[string]bool{}, 0
		for _, v := range normal {
			if v.Number != nil {
				paths[v.Path] = true
			}
		}
		for path := range paths {
			var without []harness.UsageValue
			for _, v := range normal {
				if v.Path != path {
					without = append(without, v)
				}
			}
			u := p.DecodeTurnUsage(env, without)
			if len(u.Models) != len(full.Models) {
				t.Fatalf("without %s: %d rows, want %d", path, len(u.Models), len(full.Models))
			}
			for i, m := range u.Models {
				was := full.Models[i].Kinds()
				for j, k := range m.Kinds() {
					if k == was[j] {
						continue
					}
					total++
					if k != (harness.TokenCount{State: harness.TokensUnreadable}) {
						t.Fatalf("without %s: model %q, %s = %+v", path, m.Model, harness.TokenKinds[j], k)
					}
				}
			}
		}
		// A path of the source that this turn did not use changes nothing;
		// the paths it used each change a kind.
		if total == 0 {
			t.Fatal("no left-out path made a kind unreadable")
		}
	})
	t.Run("no usage", func(t *testing.T) {
		kept := Keep(t, p, dir, NoUsage)
		if u := p.DecodeTurnUsage(env, kept); len(kept) != 0 || u.Usable() {
			t.Fatalf("kept %v, usage %+v", kept, u)
		}
	})
	t.Run("the model fallback", func(t *testing.T) {
		if !declared.Fallback {
			// Without a declared fallback a result has rows or nothing:
			// the "no usage" case is all there is.
			if _, err := os.Stat(filepath.Join(dir, Fallback)); err == nil {
				t.Fatalf("%s exists and no fallback is declared", Fallback)
			}
			return
		}
		// A source that names no model has only the count: every result is
		// read as the fallback, so the recorded normal result is its fixture.
		name := Fallback
		if !hasModelSlot(projection) {
			if _, err := os.Stat(filepath.Join(dir, Fallback)); err == nil {
				t.Fatalf("%s exists and the source names no model: %s is its fallback", Fallback, Normal)
			}
			name = Normal
		}
		kept := Keep(t, p, dir, name)
		u := p.DecodeTurnUsage(env, kept)
		if !u.Usable() || len(u.Models) != 1 || u.Models[0].Model != "envelope-model" || u.Models[0].ModelFrom != harness.ModelFromTurnEnd || u.Source != harness.SourceUsage {
			t.Fatalf("usage = %+v", u)
		}
		checkKinds(t, u)
		noModel := env
		noModel.Model = ""
		u = p.DecodeTurnUsage(noModel, kept)
		if !u.Usable() || u.Models[0].Model != "" || u.Models[0].ModelFrom != harness.ModelFromUnknown || u.Models[0].Use == "" {
			t.Fatalf("without a model in the envelope: %+v", u)
		}
	})
	t.Run("a recognized adapter", func(t *testing.T) {
		// Every declared adapter name reads the recorded result alike,
		// whatever its version.
		for _, name := range declared.Adapters {
			as := env
			as.Adapter, as.AdapterVersion = name, "999.0.0"
			if u := p.DecodeTurnUsage(as, normal); !u.Usable() || !slices.Equal(u.Models, want.Normal) {
				t.Fatalf("adapter %s: %+v", name, u)
			}
		}
	})
	t.Run("a mismatched adapter", func(t *testing.T) {
		// The same values under the same projection id from an adapter of
		// another name, or of no name, are not read: nothing is guessed.
		for _, name := range []string{"", "unrelated-acp", declared.Adapters[0] + "-fork", "cuejack-fake-agent"} {
			as := env
			as.Adapter = name
			if u := p.DecodeTurnUsage(as, normal); u.Check() != harness.ReasonAdapterMismatch || u.Decoder != "" || len(u.Models) != 0 {
				t.Fatalf("adapter %q is read: %+v", name, u)
			}
		}
	})
	t.Run("a model that was not captured", func(t *testing.T) {
		if !hasModelSlot(projection) {
			// No model is kept: the envelope's model is the one, which
			// "the model fallback" checks with and without it.
			return
		}
		// The recorded result with its model slot missing, empty, of
		// another type and over the slot's bound. The tokens stay under
		// their use. The model is the one form of unknown, or, for a
		// count without rows, the envelope's model. The record passes the
		// validation the ledger uses.
		full := p.DecodeTurnUsage(env, normal)
		var doc any
		raw, err := os.ReadFile(filepath.Join(dir, Normal))
		if err != nil {
			t.Fatal(err)
		}
		for name, change := range map[string]func(parent map[string]any, key string){
			"missing":    func(parent map[string]any, key string) { delete(parent, key) },
			"empty":      func(parent map[string]any, key string) { parent[key] = "" },
			"wrong type": func(parent map[string]any, key string) { parent[key] = []any{"a-model"} },
			"over limit": func(parent map[string]any, key string) { parent[key] = strings.Repeat("m", harness.MaxUsageString+1) },
		} {
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			changed := 0
			for _, path := range projection.Paths {
				if path.Type == harness.SlotString {
					changed += changeAt(doc, strings.Split(path.Path, "."), change)
				}
			}
			if changed == 0 {
				t.Fatal("the recorded result has no model slot")
			}
			b, _ := json.Marshal(doc)
			kept, _, _ := projection.Keep(b, limit)
			u := p.DecodeTurnUsage(env, kept)
			if reason := u.Check(); reason != "" || len(u.Models) != len(full.Models) {
				t.Fatalf("%s model: %s, %+v", name, reason, u)
			}
			for i, m := range u.Models {
				if m.Use != full.Models[i].Use || m.Use == "" || m.Kinds() != full.Models[i].Kinds() {
					t.Fatalf("%s model: the tokens changed: %+v", name, m)
				}
				unknown := m.Model == "" && m.ModelFrom == harness.ModelFromUnknown
				fromEnvelope := u.Source == harness.SourceUsage && m.Model == "envelope-model" && m.ModelFrom == harness.ModelFromTurnEnd
				if !unknown && !fromEnvelope {
					t.Fatalf("%s model: row model %q from %q", name, m.Model, m.ModelFrom)
				}
			}
		}
	})
}

// hasModelSlot reports whether the projection keeps a model name: a source
// that names no model keeps none.
func hasModelSlot(p harness.UsageProjection) bool {
	return slices.ContainsFunc(p.Paths, func(u harness.UsagePath) bool { return u.Type == harness.SlotString })
}

// changeAt applies change to every member of doc that path names ("*" is
// every index of an array) and returns how many it found.
func changeAt(doc any, path []string, change func(parent map[string]any, key string)) int {
	switch x := doc.(type) {
	case map[string]any:
		if len(path) == 1 {
			if _, ok := x[path[0]]; !ok {
				return 0
			}
			change(x, path[0])
			return 1
		}
		return changeAt(x[path[0]], path[1:], change)
	case []any:
		n := 0
		if path[0] == "*" {
			for _, member := range x {
				n += changeAt(member, path[1:], change)
			}
		}
		return n
	}
	return 0
}
