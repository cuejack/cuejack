package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/harness/codex"
)

// Sessions in Codex homes that the roster cannot list, for one reason.
// Five homes cross the three named places.
func TestGapsKeepThePairedViewWithinItsBound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root, err := os.MkdirTemp("/tmp", "cj-size-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	svc, _ := openRoster(t, codex.Plugin{})
	svc.SetSetup(SetupOptions{StateDir: "/state", Binary: "/opt/cuejack"})
	for i := 0; i < 5; i++ {
		home := filepath.Join(root, fmt.Sprintf("%03d", i))
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := codex.Install(codex.Entry{Command: "/opt/old-cuejack", StateDir: "/old-state", CodexHome: home, TokenHook: true}); err != nil {
			t.Fatal(err)
		}
		a, _ := json.Marshal(codex.Address{CodexHome: home})
		if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: fmt.Sprintf("codex:t%03d", i), Address: a}); err != nil {
			t.Fatal(err)
		}
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{forMachine: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("status bytes=%d notCovered=%d unlisted=%d", encodedSize(st), len(st.NotCovered), len(st.Unlisted))
	// One reason gives one line with three places named, the rest counted.
	if len(st.NotCovered) != 1 || !strings.Contains(st.NotCovered[0], " and 2 more places. The Cuejack entry in its config.toml is not current") ||
		len(st.Unlisted) != 1 || len(st.Unlisted[0].Places) != 3 || st.Unlisted[0].MorePlaces != 2 || st.Unlisted[0].Reason != "the Cuejack entry is not current" {
		t.Fatalf("%q %+v", st.NotCovered, st.Unlisted)
	}
}

func TestGapLinesAreBounded(t *testing.T) {
	t.Parallel()
	var gaps []gapHome
	for i := 0; i < 6; i++ {
		for j := 0; j < 5; j++ {
			gaps = append(gaps, newGapHome(fmt.Sprintf(`{"home":"%d-%d"}`, i, j), fmt.Sprintf("/h/%d-%d", i, j), fmt.Errorf("reason %d", i)))
		}
	}
	gaps = append(gaps, newGapHome(`{"home":"long"}`, "/"+strings.Repeat("x", 3000), errors.New("reason long")))
	lines, units := gapLines("codex", gaps, []string{"before"})
	if len(lines) != 5 || len(units) != 4 || units[0].line != 1 || units[3].line != 4 {
		t.Fatalf("%q %+v", lines, units)
	}
	if lines[1] != "Cuejack cannot list the codex sessions in /h/0-0, /h/0-1, /h/0-2 and 2 more places. reason 0" || len(units[0].homes) != 5 {
		t.Fatalf("%q", lines[1])
	}
	if lines[4] != "Cuejack cannot list the codex sessions in /h/3-0, /h/3-1, /h/3-2 and 13 more places. There are 4 other reasons." ||
		units[3].reason != "other reasons" || units[3].more != 13 || len(units[3].homes) != 16 {
		t.Fatalf("%q %+v", lines[4], units[3])
	}
	// One place over the line's bound: the line names none.
	lines, units = gapLines("codex", gaps[len(gaps)-1:], nil)
	if lines[0] != "Cuejack cannot list the codex sessions in 1 place. reason long" || len(units[0].places) != 0 || units[0].more != 1 {
		t.Fatalf("%q %+v", lines, units)
	}
	for _, l := range lines {
		if encodedSize(l) > maxGapLine {
			t.Fatal(len(l))
		}
	}
}

// A reason that JSON escapes (quotes, backslashes, control characters,
// the encoder's <, >, &, U+2028) or that holds multi-byte runes.
func TestGapLinesFitTheEncodedLine(t *testing.T) {
	t.Parallel()
	for name, unit := range map[string]string{"quote": `"`, "backslash": `\`, "control": "\x01", "html": "<&>", "separator": "\u2028", "rune": "𝄞"} {
		reason := strings.Repeat(unit, 3000)
		gaps := []gapHome{newGapHome(`{"home":"a"}`, "/"+strings.Repeat(unit, 100), errors.New(reason))}
		lines, units := gapLines("codex", gaps, nil)
		n := encodedSize(lines[0])
		if n > maxGapLine || !utf8.ValidString(lines[0]) || !strings.HasSuffix(lines[0], gapCut) || units[0].more+len(units[0].places) != 1 {
			t.Fatalf("%s: %d bytes, %q", name, n, lines[0][len(lines[0])-20:])
		}
		short := newGapHome(`{"home":"a"}`, "/a", shortGap{reason}).short
		if encodedSize(short) > maxGapShort || !utf8.ValidString(short) {
			t.Fatalf("%s: short %d bytes", name, encodedSize(short))
		}
	}
}

// shortGap is a harness.Gap with a long short reason.
type shortGap struct{ s string }

func (g shortGap) Error() string { return g.s }
func (g shortGap) Short() string { return g.s }

// A real Codex gap whose reason holds a path that JSON escapes.
func TestCodexGapLineFitsItsEncodedBound(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp("/tmp", "cj-gap-line-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	// All components are legal and shorter than NAME_MAX. The path is clean and absolute.
	home := filepath.Join(root, strings.Repeat("\x01", 200), strings.Repeat("\x01", 200), strings.Repeat("\x01", 200))
	sock := codex.SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(sock), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sock, []byte("not a socket"), 0600); err != nil {
		t.Fatal(err)
	}
	svc, _ := openRoster(t, codex.Plugin{})
	svc.SetSetup(SetupOptions{Binary: "/opt/cuejack", StateDir: "/state"})
	addr, _ := json.Marshal(codex.Address{CodexHome: home})
	if _, err := svc.RegisterAgent(context.Background(), Agent, RegisterAgentRequest{Originator: "codex:bound", Address: addr}); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(context.Background(), Owner, StatusRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.NotCovered) != 1 || len(st.Unlisted) != 1 {
		t.Fatalf("missing diagnostic: %d %d", len(st.NotCovered), len(st.Unlisted))
	}
	n := encodedSize(st.NotCovered[0])
	t.Logf("real Codex gap encoded line %d bytes; places=%d more=%d", n, len(st.Unlisted[0].Places), st.Unlisted[0].MorePlaces)
	if n > maxGapLine {
		t.Fatalf("Codex gap line %d exceeds its %d-byte limit after all places were removed", n, maxGapLine)
	}
}
