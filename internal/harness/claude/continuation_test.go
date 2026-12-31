package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.Continuations = Plugin{}

// child is the continuing session's target beside e's transcript.
func (e *transcriptEnv) child(native string) harness.Target {
	addr, _ := json.Marshal(Address{TranscriptPath: filepath.Join(filepath.Dir(e.path), native+".jsonl")})
	return harness.Target{Originator: Name + ":" + native, Native: native, Address: addr, StateDir: e.state}
}

// After /bg the parent writes cost-state, last-prompt and file-history-snapshot
// rows after the marker.
func TestClaudeContinuedFrom(t *testing.T) {
	marker := func(from, to string) string {
		return fmt.Sprintf(`{"type":"continued-in","sessionId":%q,"continuedInSessionId":%q}`+"\n", from, to)
	}
	for _, tc := range []struct {
		name, tail string
		want       bool
	}{
		{"agent view", `{"type":"user","sessionId":"%s"}` + "\n" + marker("%s", "child"), true},
		{"/bg rows after", marker("%s", "child") + `{"type":"cost-state","sessionId":"%s"}` + "\n" + `{"type":"last-prompt","sessionId":"%s"}` + "\n" +
			`{"type":"cost-state","sessionId":"%s"}` + "\n" + `{"type":"file-history-snapshot","messageId":"m"}` + "\n", true},
		{"went on here", marker("%s", "child") + `{"type":"user","message":{"content":"again"}}` + "\n", false},
		{"other child", marker("%s", "other"), false},
		{"wrong session", marker("other", "child"), false},
		{"not a path", marker("%s", "../child"), false},
		{"no marker", `{"type":"user","sessionId":"%s"}` + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTranscriptEnv(t)
			e.write(t, strings.Repeat("x", continuationTail*2)+"\n", strings.ReplaceAll(tc.tail, "%s", e.session))
			parent, ok, err := (Plugin{}).ContinuedFrom(context.Background(), e.child("child"))
			if err != nil || ok != tc.want || (ok && parent != e.session) {
				t.Fatal(parent, ok, err)
			}
		})
	}
	// A first registration that names only its cwd: the project directory
	// is the cwd's, as Claude Code names it.
	e := newTranscriptEnv(t)
	e.write(t, marker(e.session, "child"))
	byCwd := harness.Target{Native: "child", Cwd: "/tmp/work", StateDir: e.state}
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), byCwd); !ok || err != nil || parent != e.session {
		t.Fatal(parent, ok, err)
	}
	byCwd.Cwd = "/tmp/other"
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), byCwd); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
	// Two parents naming the child: no parent.
	other := filepath.Join(filepath.Dir(e.path), "0b1c2d3e-0000-4000-8000-000000000002.jsonl")
	if err := os.WriteFile(other, []byte(marker("0b1c2d3e-0000-4000-8000-000000000002", "child")), 0o600); err != nil {
		t.Fatal(err)
	}
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), e.child("child")); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
	// An old parent (changed before the lookup's window): no parent.
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * parentAge)
	if err := os.Chtimes(e.path, old, old); err != nil {
		t.Fatal(err)
	}
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), e.child("child")); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
}

func TestClaudeContinuedFromConfinement(t *testing.T) {
	e := newTranscriptEnv(t)
	marker := fmt.Sprintf(`{"type":"continued-in","sessionId":%q,"continuedInSessionId":"child"}`, e.session)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, e.session+".jsonl"), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	// A child whose transcript is outside: its directory is not read.
	addr, _ := json.Marshal(Address{TranscriptPath: filepath.Join(outside, "child.jsonl")})
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), harness.Target{Native: "child", Address: addr, StateDir: e.state}); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
	// A symlink in the project directory is refused.
	if err := os.Symlink(filepath.Join(outside, e.session+".jsonl"), e.path); err != nil {
		t.Fatal(err)
	}
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), e.child("child")); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
}

func TestClaudeContinuedFromProjectDirectory(t *testing.T) {
	e := newTranscriptEnv(t)
	marker := fmt.Sprintf(`{"type":"continued-in","sessionId":%q,"continuedInSessionId":"child"}`+"\n", e.session)
	e.write(t, marker)
	project := filepath.Dir(e.path)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, e.session+".jsonl"), []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(e.config, "projects", "-tmp-linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(project, "sub")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{project: true, outside: false, link: false, nested: false,
		filepath.Join(e.config, "projects"): false, filepath.Join(e.config, "projects", ".."): false} {
		if got := projectDir(e.config, dir); got != want {
			t.Errorf("%s: %v, want %v", dir, got, want)
		}
	}
	// A child whose cwd names the symlinked directory: no parent.
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), harness.Target{Native: "child", Cwd: "/tmp/linked", StateDir: e.state}); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
	// The bound: within it the parent is found; one entry more, no link.
	entries, err := os.ReadDir(project)
	if err != nil {
		t.Fatal(err)
	}
	defer func(n int) { projectEntries = n }(projectEntries)
	projectEntries = len(entries)
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), e.child("child")); !ok || err != nil || parent != e.session {
		t.Fatal(parent, ok, err)
	}
	projectEntries = len(entries) - 1
	if parent, ok, err := (Plugin{}).ContinuedFrom(t.Context(), e.child("child")); ok || err != nil {
		t.Fatal(parent, ok, err)
	}
}

func TestClaudeOnlyOrdinaryEndIsEndEvidence(t *testing.T) {
	if !recordsOS {
		t.Skip("native process end observations are macOS only")
	}
	for _, kind := range []string{"continuation", "ordinary", "user after marker", "missing", "unknown path", "malformed marker", "metadata only",
		"successor 42", "successor true", "successor []", "successor {}"} {
		t.Run(kind, func(t *testing.T) {
			e := newTranscriptEnv(t)
			marker := fmt.Sprintf(`{"type":"continued-in","sessionId":%q,"continuedInSessionId":"child"}`+"\n", e.session)
			user := fmt.Sprintf(`{"type":"user","sessionId":%q}`+"\n", e.session)
			text := marker
			switch kind {
			case "ordinary":
				text = user
			case "user after marker":
				text = marker + user
			case "malformed marker":
				text = user + fmt.Sprintf(`{"type":"continued-in","sessionId":%q,"continuedInSessionId":"../x"}`+"\n", e.session)
			case "successor 42", "successor true", "successor []", "successor {}":
				// A payload of the wrong type keeps the marker unknown.
				text = user + fmt.Sprintf(`{"type":"continued-in","sessionId":%q,"continuedInSessionId":%s}`+"\n", e.session, strings.TrimPrefix(kind, "successor "))
			case "metadata only":
				text = marker + `{"type":"custom-title","customTitle":"` + strings.Repeat("x", continuationTail) + `"}` + "\n"
			}
			e.write(t, text)
			target := e.target(e.path)
			target.StateDir = e.state
			switch kind {
			case "missing":
				if err := os.Remove(e.path); err != nil {
					t.Fatal(err)
				}
			case "unknown path":
				target.Address = json.RawMessage(`{}`)
			}
			seen := sighting{PID: 12345, ProcStart: "synthetic old process"}
			target.Sighting, _ = json.Marshal(seen)
			pass := harness.NewPass()
			defer pass.Close()
			pass.Get("claude.records:"+e.config, func() any {
				return &recordSet{ok: true, complete: true, checks: map[sighting]processState{seen: processGone}}
			})
			got := (Plugin{}).Observe(t.Context(), pass, []harness.Target{target}, false)[e.session]
			if want := kind == "ordinary" || kind == "user after marker"; got.Ended != want {
				t.Fatalf("Ended = %v, want %v: %+v", got.Ended, want, got)
			}
		})
	}
}

// The table is integrations/claude-code/plugin/tests/fixtures/end-cases.js,
// JSON after its export line; the plugin test "role binding logic" imports it.
func TestEndClassificationTable(t *testing.T) {
	src, err := os.ReadFile("../../../integrations/claude-code/plugin/tests/fixtures/end-cases.js")
	if err != nil {
		t.Fatal(err)
	}
	_, raw, ok := bytes.Cut(src, []byte("export default "))
	if !ok {
		t.Fatal("no export line")
	}
	var table struct {
		Session string
		Cases   []struct{ Name, Text, Want, Next string }
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) < 10 {
		t.Fatal(len(table.Cases), err)
	}
	names := map[endClass]string{endUnknown: "unknown", endOrdinary: "ordinary", endContinued: "continued"}
	for _, c := range table.Cases {
		path := filepath.Join(t.TempDir(), table.Session+".jsonl")
		if err := os.WriteFile(path, []byte(c.Text), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		end, next, err := lastRow(f, table.Session)
		f.Close()
		if err != nil || names[end] != c.Want || next != c.Next {
			t.Errorf("%s: %s %q %v, want %s %q", c.Name, names[end], next, err, c.Want, c.Next)
		}
	}
}
