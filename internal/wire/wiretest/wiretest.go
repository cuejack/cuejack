// Package wiretest records the shapes of the documents that cross a
// boundary of the wire version, for tests only: a shape that changes fails
// until it is recorded again, at a raised version when the other build
// would misread it.
package wiretest

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
)

// Shape lists t's JSON members as "at name: type [options]", each
// struct type once (seen).
func Shape(at string, t reflect.Type, seen map[reflect.Type]bool) []string {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return nil
	}
	seen[t] = true
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		// An embedded struct gives its exported fields, whatever its own name.
		if !f.IsExported() && !f.Anonymous {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			out = append(out, Shape(at, f.Type, seen)...)
			continue
		}
		if name == "" {
			name = f.Name
		}
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s: %s %s", at, name, f.Type, opts)))
		out = append(out, Shape(at+"."+name, f.Type, seen)...)
	}
	return out
}

// Shapes is Shape of each named value, in the order of names.
func Shapes(values map[string]any) []string {
	names := make([]string, 0, len(values))
	for n := range values {
		names = append(names, n)
	}
	slices.Sort(names)
	seen := map[reflect.Type]bool{}
	var out []string
	for _, n := range names {
		out = append(out, "root "+n)
		out = append(out, Shape(n, reflect.TypeOf(values[n]), seen)...)
	}
	return out
}

// Record compares lines, under this build's version, with the record at
// path, or writes it with CUEJACK_WIRE_SHAPES=write.
func Record(t *testing.T, path string, lines []string) {
	t.Helper()
	got := append([]string{"version " + wire.Text}, lines...)
	text := strings.Join(got, "\n") + "\n"
	if testenv.FixtureOption(t, "CUEJACK_WIRE_SHAPES") == "write" {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if slices.Equal(got, want) {
		return
	}
	var diff []string
	for _, l := range got {
		if !slices.Contains(want, l) {
			diff = append(diff, "+ "+l)
		}
	}
	for _, l := range want {
		if !slices.Contains(got, l) {
			diff = append(diff, "- "+l)
		}
	}
	t.Fatalf("a wire shape changed (federation.R110, %s). Raise wire.Version if a reader of the other build would misread it, "+
		"then record the shapes again with CUEJACK_WIRE_SHAPES=write and this test\n%s", path, strings.Join(diff, "\n"))
}
