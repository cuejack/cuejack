package task

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// FNV-1a is fixed and nothing is stored, so these pins hold everywhere.
func TestNicknameIsStableAcrossCallsAndMachines(t *testing.T) {
	t.Parallel()
	for handle, want := range map[string]string{
		"claude-impl-000048":  "Calypso",
		"claude-cli-000474":   "Palaven",
		"claude-cli-000156":   "Pollux",
		"codex-review-1a2b3c": "Bajor",
	} {
		for range 3 {
			if got := Nickname(handle); got != want {
				t.Fatalf("Nickname(%q) = %q, want %q", handle, got, want)
			}
		}
	}
}

// The whole file is pinned by its digest, and its first names by value.
func TestNicknameListIsFixed(t *testing.T) {
	t.Parallel()
	if len(nicknames) != 484 {
		t.Fatalf("the list has %d names, not 484: a change renames agents", len(nicknames))
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(nicknameData))); got != "de1f083d12aa55028a0901c2c7af09f5a679b3b705755079ef582eff5a3c2ada" {
		t.Fatalf("nicknames.txt changed (digest %s): a change renames agents and needs the owner's decision and a release note", got)
	}
	if first := strings.Join(nicknames[:5], ","); first != "Acamar,Achird,Acrux,Adhara,Adhil" {
		t.Fatal(first)
	}
	seen := map[string]bool{}
	for _, n := range nicknames {
		if seen[n] || len(n) > 9 || strings.ToUpper(n[:1]) != n[:1] {
			t.Fatalf("name %q: a duplicate, over 9 letters or not capitalized", n)
		}
		for _, r := range n {
			if r < 'A' || r > 'z' || (r > 'Z' && r < 'a') {
				t.Fatalf("name %q is not ASCII letters", n)
			}
		}
		seen[n] = true
	}
}

func TestShownNameBySource(t *testing.T) {
	t.Parallel()
	h := "claude-impl-000048"
	for _, c := range []struct{ name, source, want, wantSource string }{
		{"cuejack-orchestrator", NameUser, "cuejack-orchestrator", NameUser},
		{"Owner title", NameOwner, "Owner title", NameOwner},
		{"Fix the flakes", NameTask, "Calypso · Fix the flakes", NameTask},
		{"Claude title", NameAuto, "Claude title", NameAuto},
		{"first prompt", NamePreview, "first prompt", NamePreview},
		{h, NameUser, h, NameUser}, // a real name equal to the handle stays
		{"", "", "Calypso", NameNickname},
	} {
		if got, source := Shown(RecordedName{Name: c.name, Source: c.source}, h); string(got) != c.want || source != c.wantSource {
			t.Fatalf("Shown(%q, %q) = %q, %q", c.name, c.source, got, source)
		}
	}
	if Nickname(h+"@mini") != "Calypso" || Nickname(h+"#tbl123") != "Calypso" {
		t.Fatal("a qualified handle has its handle's nickname")
	}

	f := fixtureAt(t, freshPath(t))
	tk := f.delegate("first", "brief", func(d *Delegate) { d.Title = "Task title" })
	ses := f.session(tk)
	handle := f.executor(tk.ContextID)
	f.start(ses)
	a, err := f.s.AgentByHandle(f.ctx, handle)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != (RecordedName{Name: "Task title", Source: NameTask}) {
		t.Fatalf("recorded: %+v", a.Name)
	}
	if shown, source := a.Shown(); string(shown) != Nickname(handle)+" · Task title" || source != NameTask {
		t.Fatalf("task name: %q %q", shown, source)
	}
}

func TestShownNameCutsTheTitle(t *testing.T) {
	t.Parallel()
	h := "claude-impl-000048"
	title := AgentName(strings.Repeat("long title ", 20))
	shown, _ := Shown(RecordedName{Name: title, Source: NameTask}, h)
	got := string(shown)
	if utf8.RuneCountInString(got) != 128 || !strings.HasPrefix(got, "Calypso · long title") || !strings.HasSuffix(got, "…") {
		t.Fatalf("%d %q", utf8.RuneCountInString(got), got)
	}
	if got, _ := Shown(RecordedName{Name: "Fix it", Source: NameTask}, h); got != "Calypso · Fix it" {
		t.Fatal(got)
	}
}
