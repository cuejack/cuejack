package display

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestPlainLine is the line a list row shows of an agent's Markdown reply.
func TestPlainLine(t *testing.T) {
	for in, want := range map[string]string{
		"The palette page is ready. Pick A, B or C.":     "The palette page is ready. Pick A, B or C.",
		"\n\n  ## Two findings, both small ##\n\nmore":   "Two findings, both small ##",
		"**Done.** The `go test ./...` run passes":       "Done. The go test ./... run passes",
		"- [x] 1. *First* step":                          "First step",
		"> **Note:** see [the plan](docs/plan.md \"x\")": "Note: see the plan",
		"```go\nfunc main() {}\n```\nIt builds now.":     "It builds now.",
		"~~~\n```\nx\n~~~\nAfter":                        "After",
		"---\n***\nAfter the rule":                       "After the rule",
		"| Check | Result |\n|---|---|\n| unit | ok |":   "Check · Result",
		"|---|\n": "",
		"Fixed `**kwargs` and snake_case_name in a_b": "Fixed **kwargs and snake_case_name in a_b",
		"**`rc.go`** has the field":                   "rc.go has the field",
		"2 ** 3 is 8, and 2 * 3 * 4 is 24":            "2 ** 3 is 8, and 2 * 3 * 4 is 24",
		"_Really_ __strong__ words":                   "Really strong words",
		"a ` b":                                       "a ` b",
		"Not \\*bold\\* here":                         "Not *bold* here",
		"See <https://example.com/a>":                 "See https://example.com/a",
		"![shot](a.png)":                              "shot",
		"**改好了。** 你可以在手机上看":                           "改好了。 你可以在手机上看",
		"#hashtag stays":                              "#hashtag stays",
		"```\nonly code\n```":                         "",
		"":                                            "",
	} {
		if got := PlainLine(in, 120); got != want {
			t.Errorf("PlainLine(%q) = %q, want %q", in, got, want)
		}
	}
	for _, s := range []string{strings.Repeat("改", 500), strings.Repeat("word ", 200)} {
		if got := PlainLine(s, 120); utf8.RuneCountInString(got) > 120 || !strings.HasSuffix(got, "…") {
			t.Errorf("cut to %d characters: %q", utf8.RuneCountInString(got), got)
		}
	}
}
