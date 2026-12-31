package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDiffLines(t *testing.T) {
	for _, c := range []struct{ from, to, want string }{
		{"", "", ""},
		{"", "a\nb\n", "+a|+b"},
		{"a\nb\n", "", "-a|-b"},
		{"a\nb\nc\n", "a\nx\nc\n", " a|-b|+x| c"},
		{"a\nb\nc\nd\n", "b\nc\nd\ne\n", "-a| b| c| d|+e"},
		{"a\na\n", "a\n", " a|-a"},
		{"a", "a\n", "-a|+a"}, // the line end is a change
	} {
		lines, ok := diffLines(nil, c.from, c.to)
		var parts []string
		for _, l := range lines {
			parts = append(parts, l.sign+strings.TrimSuffix(l.text, "\n"))
		}
		got := strings.Join(parts, "|")
		if !ok || got != c.want {
			t.Errorf("%q to %q: %q %v, want %q", c.from, c.to, got, ok, c.want)
		}
	}
	long := strings.Repeat("a\n", 2000)
	if _, ok := diffLines(nil, long, long); !ok {
		t.Error("the same long text is not known")
	}
	if _, ok := diffLines(nil, long, strings.Repeat("b\n", 2000)); ok {
		t.Error("a table over its bound was made")
	}
}

func shown(e *Edit) string {
	var out []string
	for i, f := range e.Files {
		out = append(out, strings.TrimSuffix(f.Path+"\n"+e.Diffs[i], "\n"))
	}
	return strings.Join(out, "\n")
}

// A change that misses a part makes the whole edit not known.
func TestEditNeedsWholeRecords(t *testing.T) {
	text, empty := "a\n", ""
	whole := FileChange{Kind: "add", Path: "/w/ok", New: &text}
	for name, c := range map[string]FileChange{
		"no path":                  {Kind: "add", New: &text},
		"no kind":                  {Path: "/w", New: &text},
		"added without a text":     {Kind: "add", Path: "/w"},
		"deleted without a text":   {Kind: "delete", Path: "/w", New: &text},
		"updated without the old":  {Kind: "update", Path: "/w", New: &text},
		"updated without the new":  {Kind: "update", Path: "/w", Old: &text},
		"a hunk with a line less":  {Kind: "update", Path: "/w", Patch: []string{"@@ -1,2 +1,2 @@", "-x", "+y"}},
		"a hunk with a line more":  {Kind: "update", Path: "/w", Patch: []string{"@@ -1 +1 @@", "-x", "+y", "+z"}},
		"a hunk cut by the next":   {Kind: "update", Path: "/w", Patch: []string{"@@ -1,2 +1 @@", "-x", "@@ -9 +9 @@", "-x", "+y"}},
		"a head without ranges":    {Kind: "update", Path: "/w", Patch: []string{"@@", "-x", "+y", "@@ -8 +8 @@", "-a", "+b"}},
		"a hunk of nothing":        {Kind: "update", Path: "/w", Patch: []string{"@@ -0,0 +0,0 @@"}},
		"lines without a hunk":     {Kind: "update", Path: "/w", Patch: []string{"+y"}},
		"a line without a sign":    {Kind: "update", Path: "/w", Patch: []string{"@@ -1 +1 @@", "x"}},
		"a hunk without its lines": {Kind: "update", Path: "/w", Patch: []string{"@@ -1 +1 @@"}},
	} {
		if e := NewEdit([]FileChange{whole, c}); e != nil {
			t.Errorf("%s: %+v", name, e)
		}
	}
	if NewEdit(nil) != nil {
		t.Error("no change is an edit")
	}
	e := NewEdit([]FileChange{whole, {Kind: "add", Path: "/w/empty", New: &empty},
		{Kind: "update", Path: "/w/crlf", Patch: []string{"@@ -1,2 +1,2 @@", "-a\r\n", "+b\r\n", "\n", "\\ No newline at end of file"}}})
	if want := "/w/ok\n+a\n/w/empty\n/w/crlf\n@@ -1,2 +1,2 @@\n-a\n+b\n \n\\ No newline at end of file"; e == nil || shown(e) != want || e.Added != 2 || e.Removed != 1 {
		t.Fatalf("edit = %+v", e)
	}
}

// The counts are of every line and each file counts once, also of what the
// bounds leave out; the paths come before the diffs.
func TestEditBounds(t *testing.T) {
	long := strings.Repeat("0123456789\n", 1000)
	line := func(path string) FileChange {
		return FileChange{Kind: "update", Path: path, Patch: []string{"@@ -1 +1 @@", "-x", "+y"}}
	}
	changes := []FileChange{{Kind: "add", Path: "/w/a", New: &long}, line("/w/b"), line("/w/b")}
	for i := range 200 {
		p := fmt.Sprint("/w/", strings.Repeat("d/", 100), i)
		changes = append(changes, line(p), line(p))
	}
	e := NewEdit(changes)
	if e.Added != 1402 || e.Removed != 402 || len(e.Files)+e.More != 202 || e.More == 0 || len(e.Files) != len(e.Diffs) {
		t.Fatalf("+%d -%d, %d files, %d more", e.Added, e.Removed, len(e.Files), e.More)
	}
	a, b := e.Files[0], e.Files[1]
	if n := strings.Count(e.Diffs[0], "\n") + 1; n+a.Cut != 1000 || a.Added != 1000 || b.Added != 2 || b.Cut != 6 || e.Diffs[1] != "" {
		t.Fatalf("%d lines shown, %+v, %+v", n, a, b)
	}
	if raw, _ := json.Marshal(e); len(raw) > editPathBytes+editDiffBytes+100*len(e.Files) {
		t.Fatalf("%d bytes", len(raw))
	}
	changes = nil
	for i := range 1150 {
		changes = append(changes, line(fmt.Sprint(i)))
	}
	if e := NewEdit(changes); len(e.Files) != maxEditFiles || e.More != 1150-maxEditFiles || e.Added != 1150 {
		t.Fatalf("%d files, %d more, +%d", len(e.Files), e.More, e.Added)
	}
}
