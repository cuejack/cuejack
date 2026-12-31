package cli

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestHelpForEveryCommand(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	call := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if err := Run(context.Background(), append([]string{"--state-dir", dir}, args...), &out, &stderr, "test-version"); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, stderr.String())
		}
		if out.Len() == 0 {
			t.Fatalf("%v printed nothing", args)
		}
		return out.String()
	}
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		if out := call(args...); !strings.Contains(out, "cuejack NOUN VERB --help") || !strings.Contains(out, "profile") {
			t.Fatalf("%v: %s", args, out)
		}
	}
	for _, c := range commands {
		name := strings.TrimSpace(c.noun + " " + c.verb)
		for _, args := range [][]string{append(strings.Fields(name), "--help"), append(strings.Fields(name), "-h"), append([]string{"help"}, strings.Fields(name)...)} {
			if out := call(args...); !strings.Contains(out, "Usage: cuejack "+name) || !strings.Contains(out, "Flags:") || !strings.Contains(out, c.summary) {
				t.Fatalf("%v: %s", args, out)
			}
		}
		if c.verb == "" {
			continue
		}
		for _, args := range [][]string{{c.noun, "--help"}, {c.noun, "-h"}, {c.noun, "help"}, {"help", c.noun}} {
			if out := call(args...); !strings.Contains(out, c.noun+" "+c.verb+"\n  "+c.summary) {
				t.Fatalf("%v lacks %s: %s", args, c.verb, out)
			}
		}
	}
	for _, args := range [][]string{{"mcp", "--help"}, {"help", "mcp"}} {
		if out := call(args...); !strings.Contains(out, "-executor") {
			t.Fatalf("%v: %s", args, out)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("help wrote state: %v", entries)
	}
}

func TestHelpExamplesParse(t *testing.T) {
	t.Parallel()
	need := map[string]bool{"profile": true, "provider": true, "task": true, "session": true, "workspace": true, "adapter": true, "setup": true, "integrate": true}
	for _, c := range commands {
		if name := strings.TrimSpace(c.noun + " " + c.verb); need[c.noun] && len(examples[name]) == 0 {
			t.Errorf("%s has no example", name)
		}
	}
	dir := t.TempDir()
	for name, list := range examples {
		for _, ex := range list {
			args := shellWords(strings.ReplaceAll(ex, "$PWD", dir))
			if !strings.HasPrefix(ex, name) {
				t.Errorf("example %q is not of %s", ex, name)
			}
			var out, stderr bytes.Buffer
			if err := Run(context.Background(), append(append([]string{"--state-dir", dir}, args...), "--help"), &out, &stderr, "v"); err != nil || !strings.Contains(out.String(), "Usage: cuejack "+name) {
				t.Errorf("example %q: %v\n%s", ex, err, stderr.String())
			}
		}
	}
}

// shellWords splits on spaces outside double quotes.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	quoted, started := false, false
	for _, r := range s {
		switch {
		case r == '"':
			quoted, started = !quoted, true
		case r == ' ' && !quoted:
			if started {
				out = append(out, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteRune(r)
			started = true
		}
	}
	if started {
		out = append(out, cur.String())
	}
	return out
}

// One verb word in a description is prose; two are a verb list.
func TestNounSummariesNameNoVerbs(t *testing.T) {
	t.Parallel()
	for _, n := range nouns {
		var named []string
		for _, c := range commands {
			if c.noun == n.name && c.verb != "" && regexp.MustCompile(`\b`+regexp.QuoteMeta(c.verb)+`\b`).MatchString(strings.ToLower(n.summary)) {
				named = append(named, c.verb)
			}
		}
		if len(named) > 1 {
			t.Errorf("%s summary %q names its verbs %v", n.name, n.summary, named)
		}
	}
}
