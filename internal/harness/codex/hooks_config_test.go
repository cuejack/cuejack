package codex

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestTheBlockHoldsTheHooksAndNoTrust(t *testing.T) {
	before := "model = \"m\"\n"
	dir := home(t, &before)
	e := entry(dir)
	old := strings.Replace(e.Block(), hookGroups(), "", 1)
	if err := os.WriteFile(ConfigPath(dir), []byte(before+"\n"+old), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Inspect(dir, e); err != nil || got.Current || len(got.Hooks) != 0 {
		t.Fatalf("a block without hooks: %+v, %v", got, err)
	}
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	text := read(t, ConfigPath(dir))
	if text != before+"\n"+e.Block() || strings.Contains(text, "trusted_hash") || strings.Contains(text, "hooks.state") {
		t.Fatalf("config = %q", text)
	}
	// The two entries shipped first, byte for byte: Codex keys their trust by
	// this text.
	for _, event := range []string{"UserPromptSubmit", "Stop"} {
		line := "[[hooks." + event + "]]\nhooks = [{ type = \"mcp_tool\", server = \"cuejack\", tool = \"hook\", timeout = 10, " +
			"input = { event = \"${hook_event_name}\", turn_id = \"${turn_id}\" } }]\n"
		if !strings.Contains(text, line) {
			t.Fatalf("no %s group in %q", event, text)
		}
	}
	for event, input := range map[string]string{
		"SessionStart":      `timeout = 10, input = { event = "${hook_event_name}", session_id = "${session_id}", cwd = "${cwd}", transcript_path = "${transcript_path}", source = "${source}" } }]`,
		"Interrupt":         `timeout = 3, input = { event = "${hook_event_name}", turn_id = "${turn_id}", session_id = "${session_id}" } }]`,
		"PermissionRequest": `timeout = 10, input = { event = "${hook_event_name}", turn_id = "${turn_id}", session_id = "${session_id}", tool_name = "${tool_name}" } }]`,
	} {
		line := "[[hooks." + event + "]]\nhooks = [{ type = \"mcp_tool\", server = \"cuejack\", tool = \"hook\", " + input + "\n"
		if !strings.Contains(text, line) {
			t.Fatalf("no %s group in %q", event, text)
		}
	}
	got, err := Inspect(dir, e)
	if err != nil || !got.Current || !slices.Equal(got.Hooks, HookEvents) {
		t.Fatalf("inspect = %+v, %v", got, err)
	}
	if changed, err := Install(e); err != nil || changed {
		t.Fatal("repeat:", changed, err)
	}
}

// codexTail is what Codex 0.163.0 wrote into a block that ends with hooks,
// when the owner trusted them and when it saved its own settings.
const codexTail = "\n[hooks.state]\n\n[hooks.state.\"/h/config.toml:stop:0:0\"]\ntrusted_hash = \"sha256:6e5a\"\n\n" +
	"[tui]\nscreen_reader_detection_done = true\n"

func TestTablesCodexWritesInTheBlockAreKept(t *testing.T) {
	before := "model = \"m\"\n"
	dir := home(t, &before)
	e := entry(dir)
	block := e.Block()
	inside := strings.Replace(block, endMarker+"\n", strings.TrimPrefix(codexTail, "\n")+endMarker+"\n", 1)
	inside = strings.Replace(inside, "[hooks.state]", "\n[hooks.state]", 1)
	if err := os.WriteFile(ConfigPath(dir), []byte(before+"\n"+inside+"[profiles.after]\nmodel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Inspect(dir, e); err != nil || !got.Current || got.Block != block {
		t.Fatalf("inspect with Codex's tables = %+v, %v", got, err)
	}
	if changed, err := Install(e); err != nil || changed {
		t.Fatal("a current block with Codex's tables changed:", changed, err)
	}
	moved := e
	moved.StateDir = "/Users/me/.cuejack-2"
	if changed, err := Install(moved); err != nil || !changed {
		t.Fatal(changed, err)
	}
	want := before + "\n" + moved.Block() + codexTail + "[profiles.after]\nmodel = \"x\"\n"
	if got := read(t, ConfigPath(dir)); got != want {
		t.Fatalf("update = %q\nwant  %q", got, want)
	}
	if changed, err := Uninstall(dir); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := read(t, ConfigPath(dir)); got != before+codexTail+"[profiles.after]\nmodel = \"x\"\n" {
		t.Fatalf("remove = %q", got)
	}
}

// codexTrust is how Codex 0.177.1 rewrote its hook trust state inside the
// block: right after the server's last tools table, before the first hook
// group.
const codexTrust = "\n[hooks.state]\n\n[hooks.state.\"/h/config.toml:user_prompt_submit:0:0\"]\ntrusted_hash = \"sha256:aa\"\n" +
	"\n[hooks.state.\"plugin:demo:stop:0:0\"]\ntrusted_hash = \"sha256:bb\"\ntrusted_content_hash = \"sha256:cc\"\n"

// Tables others write inside the block, among or after Cuejack's, are not
// judged: status reads current and an install of the current entry changes
// nothing. An update writes the new block and keeps their bytes right after
// it; --remove takes only Cuejack's tables and the marker lines.
func TestOthersTablesInTheBlockAreKept(t *testing.T) {
	before := "model = \"m\"\n"
	after := "[profiles.after]\nmodel = \"x\"\n"
	dir := home(t, &before)
	e := entry(dir)
	e.Preapprove = true
	block := e.Block()
	first := "[[hooks." + HookEvents[0] + "]]\n"
	second := "[[hooks." + HookEvents[1] + "]]\n"
	trust := strings.TrimPrefix(codexTrust, "\n")
	split := strings.Index(trust, "trusted_content_hash")
	tui := "\n[tui]\nx = 1\n# a note\n"
	for name, c := range map[string]struct{ config, foreign, rest string }{
		"codex 0.177.1 trust":  {strings.Replace(block, first, codexTrust+first, 1) + after, codexTrust, after},
		"trust between groups": {strings.Replace(block, second, codexTrust+second, 1) + after, codexTrust, after},
		"mixed tail": {strings.Replace(strings.Replace(block, first, tui+first, 1), endMarker, codexTrust+"[mcp_servers.other]\ncommand = \"o\"\n"+endMarker, 1) + after,
			tui + codexTrust + "[mcp_servers.other]\ncommand = \"o\"\n", after},
		"end marker between trust keys": {strings.Replace(block, endMarker+"\n", trust[:split]+endMarker+"\n"+trust[split:], 1) + after,
			trust[:split], trust[split:] + after},
		"no trailing newline": {strings.Replace(block, first, codexTrust+first, 1) + strings.TrimSuffix(after, "\n"),
			codexTrust, strings.TrimSuffix(after, "\n")},
	} {
		t.Run(name, func(t *testing.T) {
			config := before + "\n" + c.config
			if err := os.WriteFile(ConfigPath(dir), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := Inspect(dir, e)
			if err != nil || got.State != "managed" || !got.Current || got.Block != block {
				t.Fatalf("%s: inspect = %+v, %v", name, got, err)
			}
			if line := facts(status{Entry: got})[1].Value; !strings.HasPrefix(line, "installed (current)") {
				t.Fatalf("%s: status = %q", name, line)
			}
			if changed, err := Install(e); err != nil || changed {
				t.Fatalf("%s: install of the current entry = %v, %v", name, changed, err)
			}
			moved := e
			moved.StateDir = "/Users/me/.cuejack-2"
			moved.Preapprove = false
			if changed, err := Install(moved); err != nil || !changed {
				t.Fatalf("%s: update = %v, %v", name, changed, err)
			}
			if got := read(t, ConfigPath(dir)); got != before+"\n"+moved.Block()+c.foreign+c.rest {
				t.Fatalf("%s: update = %q", name, got)
			}
			if changed, err := Uninstall(dir); err != nil || !changed {
				t.Fatalf("%s: remove = %v, %v", name, changed, err)
			}
			if got := read(t, ConfigPath(dir)); got != before+c.foreign+c.rest {
				t.Fatalf("%s: remove = %q", name, got)
			}
			if err := os.WriteFile(ConfigPath(dir), []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			if changed, err := Uninstall(dir); err != nil || !changed || read(t, ConfigPath(dir)) != before+c.foreign+c.rest {
				t.Fatalf("%s: remove of the current block = %v, %v, %q", name, changed, err, read(t, ConfigPath(dir)))
			}
		})
	}
}

// parsed is each definition of a config as a reader sees it: its full path
// and, for a key, its value.
func parsed(t *testing.T, text string) []string {
	t.Helper()
	defs, err := scanTOML(text)
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	var out []string
	for _, d := range defs {
		def := strings.Join(d.path, ".")
		if !d.header {
			def += " = " + text[d.valueStart:d.valueEnd]
		}
		out = append(out, def)
	}
	return out
}

// When the owner's file ends in a comment with no newline, the block
// starts on a line of its own; --remove, from the block as written or
// after an update, keeps a line break before a table it keeps, so the
// table never lands on the comment line.
func TestRemoveKeepsALineBeforeOthersTables(t *testing.T) {
	before := "model = \"m\"\n# the owner's note"
	first := "[[hooks." + HookEvents[1] + "]]\n"
	for name, table := range map[string]string{
		"trust":   "[hooks.state.\"test:key\"]\ntrusted_hash = \"sha256:aa\"\n",
		"profile": "[profiles.testing]\nmodel = \"x\"\n",
	} {
		for _, update := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s update=%v", name, update), func(t *testing.T) {
				dir := home(t, &before)
				e := entry(dir)
				if _, err := Install(e); err != nil {
					t.Fatal(err)
				}
				config := strings.Replace(read(t, ConfigPath(dir)), first, table+first, 1)
				if err := os.WriteFile(ConfigPath(dir), []byte(config), 0o600); err != nil {
					t.Fatal(err)
				}
				if update {
					moved := e
					moved.StateDir = "/Users/me/.cuejack-2"
					if _, err := Install(moved); err != nil {
						t.Fatal(err)
					}
				}
				want := append(parsed(t, before), parsed(t, table)...)
				if changed, err := Uninstall(dir); err != nil || !changed {
					t.Fatal(changed, err)
				}
				if got := parsed(t, read(t, ConfigPath(dir))); !slices.Equal(got, want) {
					t.Fatalf("after --remove %q\nwant %q\n%s", got, want, read(t, ConfigPath(dir)))
				}
			})
		}
	}
}

// A marker is a whole comment line outside any value: the same text inside
// an owner's multi-line string is the owner's data, and --remove keeps it. A
// marker inside one of Cuejack's tables is refused, with nothing changed.
func TestMarkersAreCommentLines(t *testing.T) {
	before := "model = \"m\"\n"
	dir := home(t, &before)
	e := entry(dir)
	t.Run("markers in a multi-line string", func(t *testing.T) {
		owner := "[agent]\ninstructions = \"\"\"\n" + endMarker + "\n" + beginMarker + "\n\"\"\"\n"
		if err := os.WriteFile(ConfigPath(dir), []byte(before+"\n"+e.Block()+owner), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := Inspect(dir, e); err != nil || !got.Current {
			t.Fatalf("inspect = %+v, %v", got, err)
		}
		if changed, err := Uninstall(dir); err != nil || !changed || read(t, ConfigPath(dir)) != before+owner {
			t.Fatalf("remove = %v, %v, %q", changed, err, read(t, ConfigPath(dir)))
		}
	})

	withoutEnd := strings.TrimSuffix(e.Block(), endMarker+"\n")
	withoutBegin := strings.TrimPrefix(e.Block(), beginMarker+"\n")
	for name, text := range map[string]string{
		"end marker between server keys":   before + "\n" + strings.Replace(withoutEnd, "args = ", endMarker+"\nargs = ", 1),
		"end marker between group keys":    before + "\n" + strings.Replace(withoutEnd, "hooks = ", endMarker+"\nhooks = ", 1),
		"begin marker between server keys": before + "\n" + strings.Replace(withoutBegin, "args = ", beginMarker+"\nargs = ", 1),
		"begin marker in a table":          "[tui]\n" + beginMarker + "\nx = 1\n" + withoutBegin,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(ConfigPath(dir), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Inspect(dir, e); err == nil || !strings.Contains(err.Error(), "marker is inside") {
				t.Fatalf("%s: inspect = %v", name, err)
			}
			if _, err := Install(e); err == nil || read(t, ConfigPath(dir)) != text {
				t.Fatalf("%s: install = %v", name, err)
			}
			if _, err := Uninstall(dir); err == nil || read(t, ConfigPath(dir)) != text {
				t.Fatalf("%s: remove = %v", name, err)
			}
		})
	}
}

func TestOwnerHookForms(t *testing.T) {
	for name, owner := range map[string]string{
		"array of hooks":     "[[hooks]]\nevent = \"stop\"\n",
		"inline hooks":       "hooks = { Stop = [] }\n",
		"event as a value":   "[hooks]\nStop = []\n",
		"dotted event value": "hooks.Stop = []\n",
		"event as a table":   "[hooks.Stop]\nmatcher = \"x\"\n",
	} {
		dir := home(t, &owner)
		if _, err := Install(entry(dir)); err == nil || !strings.Contains(err.Error(), "cannot extend") {
			t.Fatalf("%s: %v", name, err)
		}
		if read(t, ConfigPath(dir)) != owner {
			t.Fatalf("%s: a refusal changed the file", name)
		}
	}
	own := "[[hooks.Stop]]\nhooks = [{ type = \"command\", command = \"say done\" }]\n[hooks.state.x]\nenabled = true\n"
	dir := home(t, &own)
	e := entry(dir)
	if changed, err := Install(e); err != nil || !changed || read(t, ConfigPath(dir)) != own+"\n"+e.Block() {
		t.Fatal("the owner's own group:", changed, err)
	}
	after := read(t, ConfigPath(dir)) + "[hooks.Stop.extra]\nx = 1\n"
	if err := os.WriteFile(ConfigPath(dir), []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(e); err == nil || !strings.Contains(err.Error(), "would extend its [[hooks.Stop]] group") {
		t.Fatalf("a sub-table after the block: %v", err)
	}
	edited := own + "\n" + strings.Replace(e.Block(), "[[hooks.Stop]]\n", "[[hooks.Stop]]\nmatcher = \"x\"\n", 1)
	if err := os.WriteFile(ConfigPath(dir), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(e); err == nil || !strings.Contains(err.Error(), "edited by hand") {
		t.Fatalf("a changed group: %v", err)
	}
}

func TestOneHookEntry(t *testing.T) {
	before := "model = \"m\"\n"
	dir := home(t, &before)
	plain := entry(dir)
	if changed, err := Install(plain); err != nil || !changed {
		t.Fatal(changed, err)
	}
	shipped := read(t, ConfigPath(dir))
	e := plain
	e.TokenHook = true
	got, err := Inspect(dir, e)
	if err != nil || got.Current || len(got.Differs) != 1 || got.Differs[0].Part != "hooks" ||
		!slices.Equal(got.Differs[0].Added, []string{TokenHookEvent}) {
		t.Fatalf("before the token hook: %+v, %v", got, err)
	}
	if changed, err := Install(e); err != nil || !changed {
		t.Fatal(changed, err)
	}
	text := read(t, ConfigPath(dir))
	group := "[[hooks.PostModelRequest]]\nhooks = [{ type = \"command\", command = \"'" + e.Command + "' --state-dir '" + e.StateDir +
		"' __usage-hook --client codex\", async = true, timeout = 5 }]\n"
	if strings.Count(text, "[[hooks.PostModelRequest]]") != 1 || !strings.Contains(text, group+endMarker) {
		t.Fatalf("config = %q", text)
	}
	if strings.Replace(text, group, "", 1) != shipped {
		t.Fatalf("the rest changed:\n%q\n%q", strings.Replace(text, group, "", 1), shipped)
	}
	if got, err := Inspect(dir, e); err != nil || !got.Current || !slices.Equal(got.Hooks, e.hookEvents()) || len(got.OtherTokenHandlers) != 0 {
		t.Fatalf("inspect = %+v, %v", got, err)
	}
	if changed, err := Install(e); err != nil || changed {
		t.Fatal("repeat:", changed, err)
	}
	// An older Codex: the group goes, the shipped ones stay.
	if got, err := Inspect(dir, plain); err != nil || got.Current || got.Differs[0].Part != "hooks" ||
		!slices.Equal(got.Differs[0].Removed, []string{TokenHookEvent}) {
		t.Fatalf("for an older Codex: %+v, %v", got, err)
	}
	if changed, err := Install(plain); err != nil || !changed || read(t, ConfigPath(dir)) != shipped {
		t.Fatal(changed, err)
	}
	// --remove takes the block with its token group.
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	if changed, err := Uninstall(dir); err != nil || !changed || read(t, ConfigPath(dir)) != before {
		t.Fatalf("remove: %v %v %q", changed, err, read(t, ConfigPath(dir)))
	}
}

func TestSecondTokenHandlerIsReported(t *testing.T) {
	before := "[[hooks.PostModelRequest]]\nhooks = [{ type = \"command\", command = \"/usr/bin/true\" }]\n\n" +
		"[[hooks.PostModelRequest]]\nhooks = [{ type = \"command\", command = \"cuejack __usage-hook --client codex\", async = true }]\n"
	dir := home(t, &before)
	e := entry(dir)
	e.TokenHook = true
	if _, err := Install(e); err != nil {
		t.Fatal(err)
	}
	hooks := `{"hooks":{"PostModelRequest":[{"hooks":[{"type":"command","command":"/x/cuejack --state-dir /s __usage-hook --client codex"},{"type":"command","command":"/usr/bin/true"}]}]}}`
	if err := os.WriteFile(dir+"/hooks.json", []byte(hooks), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Inspect(dir, e)
	if err != nil || !got.Current || !slices.Equal(got.OtherTokenHandlers, []string{"config.toml line 5", "hooks.json"}) {
		t.Fatalf("inspect = %+v, %v", got, err)
	}
	// A hooks.json Codex cannot parse runs no hook: none is named.
	if err := os.WriteFile(dir+"/hooks.json", []byte(`{"hooks":`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := Inspect(dir, e); len(got.OtherTokenHandlers) != 1 {
		t.Fatalf("unparsable hooks.json: %+v", got.OtherTokenHandlers)
	}
	// The inline form of the event cannot live beside the block's group.
	inline := "[hooks]\nPostModelRequest = [{ hooks = [] }]\n"
	dir = home(t, &inline)
	e = entry(dir)
	e.TokenHook = true
	if _, err := Install(e); err == nil {
		t.Fatal("an inline PostModelRequest with the block's group")
	}
	e.TokenHook = false
	if _, err := Install(e); err != nil {
		t.Fatal("an older Codex leaves the owner's inline PostModelRequest alone:", err)
	}
}
