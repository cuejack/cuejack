package cli

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// ownerTextSources are the sources of text an agent reads that the owner
// command scan covers, relative to the repository root. A
// directory covers its .go, .js and .jsx files that are not tests.
var ownerTextSources = []string{
	"integrations/skill/SKILL.md",
	"integrations/claude-code/plugin/hooks",
	"integrations/claude-code/notices/hooks",
	"integrations/claude-code/shared",
	"internal/mcp",
	"internal/executor",
	"internal/host",
	"internal/delivery",
	"internal/service",
	"internal/task",
	"internal/harness/claude/bind.go",
	"internal/harness/codex/bind.go",
	"internal/harness/codex/doorbell.go",
	"internal/harness/codex/current.go",
	"internal/harness/codex/roster.go",
}

// ownerTextExcluded are files in those directories that no agent reads,
// with the reason; the rule names them too.
var ownerTextExcluded = map[string]string{
	"internal/mcp/clients.go":          "client configurations printed for the owner (integrate mcp, menu bar)",
	"internal/service/setup.go":        "Setup requires the owner role",
	"internal/service/devices.go":      "device operations require the owner role",
	"internal/service/connections.go":  "remote connections are the owner's",
	"internal/service/owner.go":        "owner conflicts and the machine link's owner reads",
	"internal/service/machinenames.go": "SetMachineName requires the owner role",
}

// giveForm is the one form in which agent text names an owner command.
const giveForm = "give your user this command: "

// ownerCommands are the registry's commands without an agent route: their
// flags take no --originator, so they run on the owner socket or on the
// machine itself.
func ownerCommands(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	var out []string
	for _, c := range commands {
		name := strings.TrimSpace(c.noun + " " + c.verb)
		args := append([]string{"--state-dir", dir}, strings.Fields(name)...)
		args = append(args, "--originator", "probe", "--help")
		var stdout, stderr bytes.Buffer
		err := Run(context.Background(), args, &stdout, &stderr, "test-version")
		switch {
		case err == nil:
			// --originator parsed: the command has an agent route.
		case strings.Contains(err.Error(), "flag provided but not defined: -originator"):
			out = append(out, name)
		default:
			t.Fatalf("%s: %v", name, err)
		}
	}
	if len(out) == 0 || len(out) == len(commands) {
		t.Fatalf("owner commands: %v", out)
	}
	return out
}

// ownerTextFinder finds mentions of owner commands: a command without an
// agent route, an owner command family (a noun whose commands are all
// owner commands, given with or without a verb), or any command with
// --owner later on its line.
type ownerTextFinder struct{ owner, any *regexp.Regexp }

// ownerNouns are the nouns whose registered commands are all owner
// commands.
func ownerNouns(owner []string) []string {
	isOwner := map[string]bool{}
	for _, n := range owner {
		isOwner[n] = true
	}
	all := map[string]bool{}
	for _, c := range commands {
		if c.verb == "" {
			continue
		}
		name := c.noun + " " + c.verb
		if _, seen := all[c.noun]; !seen {
			all[c.noun] = true
		}
		all[c.noun] = all[c.noun] && isOwner[name]
	}
	var out []string
	for n, ok := range all {
		if ok {
			out = append(out, n)
		}
	}
	return out
}

func newOwnerTextFinder(owner []string) ownerTextFinder {
	owner = append(append([]string(nil), owner...), ownerNouns(owner)...)
	alt := func(names []string) string {
		names = append([]string(nil), names...)
		sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
		for i, n := range names {
			names[i] = regexp.QuoteMeta(n)
		}
		return `cuejack(?: --state-dir \S+)? (?:` + strings.Join(names, "|") + `)\b`
	}
	var all []string
	for _, c := range commands {
		if c.verb != "" {
			all = append(all, c.noun+" "+c.verb)
		}
	}
	return ownerTextFinder{owner: regexp.MustCompile(alt(owner)), any: regexp.MustCompile(alt(all))}
}

// findings lists each owner command mention in text that is not in the
// give form, as "where:line: text". Whole comment lines are code, not text
// for agents.
func (f ownerTextFinder) findings(where, text string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if !strings.HasSuffix(where, ".md") && (strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*")) {
			continue
		}
		starts := map[int]bool{}
		for _, m := range f.owner.FindAllStringIndex(line, -1) {
			starts[m[0]] = true
		}
		for _, m := range f.any.FindAllStringIndex(line, -1) {
			if strings.Contains(line[m[1]:], "--owner") {
				starts[m[0]] = true
			}
		}
		for at := range starts {
			before := strings.TrimSuffix(line[:at], "`")
			if !strings.HasSuffix(strings.ToLower(before), giveForm) {
				out = append(out, where+":"+strconv.Itoa(n)+": "+trimmed)
			}
		}
	}
	return out
}

func TestAgentTextGivesOwnerCommands(t *testing.T) {
	find := newOwnerTextFinder(ownerCommands(t))
	root := filepath.Join("..", "..")
	var findings []string
	scan := func(path string) {
		b, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		findings = append(findings, find.findings(path, string(b))...)
	}
	for _, src := range ownerTextSources {
		st, err := os.Stat(filepath.Join(root, src))
		if err != nil {
			t.Fatalf("source %s: %v", src, err)
		}
		if !st.IsDir() {
			scan(src)
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, src))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			n, path := e.Name(), src+"/"+e.Name()
			if e.IsDir() || strings.HasSuffix(n, "_test.go") || ownerTextExcluded[path] != "" ||
				!(strings.HasSuffix(n, ".go") || strings.HasSuffix(n, ".js") || strings.HasSuffix(n, ".jsx")) {
				continue
			}
			scan(path)
		}
	}
	for path := range ownerTextExcluded {
		if _, err := os.Stat(filepath.Join(root, path)); err != nil {
			t.Errorf("excluded %s: %v", path, err)
		}
	}
	// Rendered text: the agent socket's error with no daemon (an agent's CLI
	// call or MCP server), and the start hint an agent's watch gives. A unix
	// socket path has a short limit, so the state lives in a short directory.
	dir, err := os.MkdirTemp("/tmp", "cjown")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	c := local.NewClient(dir, service.Agent)
	defer c.Close()
	_, err = c.Health(context.Background())
	want := giveForm + "cuejack --state-dir " + dir + " daemon serve"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("agent socket with no daemon: %v", err)
	} else {
		findings = append(findings, find.findings("local.Client(agent) error", err.Error())...)
	}
	if hint := local.StartHint(dir, true); !strings.Contains(hint, want) {
		t.Errorf("agent start hint: %s", hint)
	}
	// The long reads use copies of the client with a longer timeout: the
	// notices read keeps the state directory in its hint.
	if _, err := c.Notices(context.Background(), service.NoticesRequest{Originator: "probe"}, 0); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("agent notices with no daemon: %v", err)
	}
	if _, err := c.Poll(context.Background(), service.WaiterRequest{}, 0); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("agent poll with no daemon: %v", err)
	}
	// A status built at run time: a session with no delivery address.
	findings = append(findings, find.findings("delivery.NoAddress", delivery.NoAddress)...)
	if !strings.Contains(delivery.NoAddress, giveForm+"cuejack integrate status") {
		t.Errorf("delivery.NoAddress: %s", delivery.NoAddress)
	}
	for _, f := range findings {
		t.Errorf("an owner command outside the form %q: %s", giveForm, f)
	}
}

// TestOwnerTextFinderFailsOldTexts keeps the texts that once told an agent
// to run an owner command, or named a bare owner command family, as cases
// the scan must find.
func TestOwnerTextFinderFailsOldTexts(t *testing.T) {
	find := newOwnerTextFinder(ownerCommands(t))
	for _, old := range []string{
		"To edit profiles, use the `cuejack profile` CLI; `cuejack profile --help` shows how.",
		"Profiles are the owner's: to change one, do not run `cuejack profile` yourself; give your user the exact command with its arguments",
		"so Cuejack cannot keep the limits of the work. The owner can update the integration with cuejack integrate and restart the session",
		"so Cuejack cannot keep the limits of the work. Report this with task_done; the owner's fix is the command cuejack integrate and a restart of the session",
		"no delivery address registered: the session's Cuejack MCP server has not reported one (run cuejack integrate claude); read notices with the notices tool",
		"Claim it: cuejack schedule claim sch_1 --owner --originator claude:x",
		"cannot reach the local daemon; start it with cuejack daemon serve and the same state directory",
	} {
		if len(find.findings("fixture", old)) == 0 {
			t.Errorf("not found: %s", old)
		}
	}
	for _, ok := range []string{
		"To see why, give your user this command: cuejack integrate status.",
		"To claim it, give your user this command: cuejack schedule claim sch_1 --owner --originator claude:x",
		"use the cuejack schedule CLI",
	} {
		if f := find.findings("fixture", ok); len(f) != 0 {
			t.Errorf("found in the form: %v", f)
		}
	}
}
