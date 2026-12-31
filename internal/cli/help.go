package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
)

// isHelp reports whether an argument asks for help.
func isHelp(arg string) bool {
	switch arg {
	case "-h", "-help", "--help", "help":
		return true
	}
	return false
}

// help prints the help that args name: everything, a noun, or a noun's
// verb. It is the text of `cuejack help ...`, `cuejack NOUN --help` and
// `cuejack NOUN VERB --help`.
func help(w io.Writer, e *env, args []string) error {
	switch {
	case len(args) == 0:
		fmt.Fprint(w, usage())
		return nil
	case args[0] == "mcp":
		return serveMCP(context.Background(), e, []string{"--help"}, func() error { return nil })
	}
	noun := args[0]
	if !knownNoun(noun) {
		return fmt.Errorf("unknown command %q; run cuejack help", noun)
	}
	if len(args) == 1 && !onlyNoun(noun) {
		fmt.Fprint(w, nounHelp(noun))
		return nil
	}
	if onlyNoun(noun) {
		args = []string{noun, ""}
	}
	for _, c := range commands {
		if c.noun == noun && c.verb == args[1] {
			// The command's own flag set prints its help, so the flags
			// shown are the flags it parses.
			return c.run(context.Background(), e, []string{"--help"})
		}
	}
	return fmt.Errorf("%s has no verb %q; run cuejack %s --help", noun, args[1], noun)
}

func knownNoun(noun string) bool {
	for _, n := range nouns {
		if n.name == noun {
			return true
		}
	}
	return false
}

// nounHelp is a noun's verbs, each with its summary and examples.
func nounHelp(noun string) string {
	var b strings.Builder
	for _, n := range nouns {
		if n.name == noun {
			fmt.Fprintf(&b, "cuejack %s: %s\n\n", n.name, n.summary)
		}
	}
	for _, c := range commands {
		if c.noun != noun {
			continue
		}
		name := strings.TrimSpace(c.noun + " " + c.verb)
		fmt.Fprintf(&b, "%s\n  %s\n", name, c.summary)
		for _, ex := range examples[name] {
			fmt.Fprintf(&b, "    $ cuejack %s\n", ex)
		}
	}
	verb := " VERB"
	if onlyNoun(noun) {
		verb = ""
	}
	fmt.Fprintf(&b, "\nRun cuejack %s%s --help for every flag.\n", noun, verb)
	return b.String()
}

func onlyNoun(noun string) bool {
	for _, c := range commands {
		if c.noun == noun && c.verb != "" {
			return false
		}
	}
	return true
}

// commandHelp is one command's help: its summary, usage, examples and
// every flag of f.
func commandHelp(w io.Writer, name string, f *flag.FlagSet, idName string) {
	summary := ""
	for _, c := range commands {
		if strings.TrimSpace(c.noun+" "+c.verb) == name {
			summary = c.summary
		}
	}
	if summary != "" {
		fmt.Fprintf(w, "cuejack %s: %s\n\n", name, summary)
	}
	id := ""
	if idName != "" {
		id = " [" + strings.ToUpper(idName) + "]"
	}
	fmt.Fprintf(w, "Usage: cuejack %s%s [FLAGS]\n", name, id)
	if list := examples[name]; len(list) > 0 {
		fmt.Fprintln(w, "\nExamples:")
		for _, ex := range list {
			fmt.Fprintf(w, "  $ cuejack %s\n", ex)
		}
	}
	fmt.Fprintln(w, "\nFlags:")
	n := 0
	f.VisitAll(func(*flag.Flag) { n++ })
	if n == 0 {
		fmt.Fprintln(w, "  none")
		return
	}
	out := f.Output()
	f.SetOutput(w)
	f.PrintDefaults()
	f.SetOutput(out)
}

// examples are one or two short calls per command, by "noun verb" (a noun
// without verbs by its name). TestHelpExamplesParse runs each one with
// --help, so every flag in them exists.
var examples = map[string][]string{
	"relay check": {"relay check wss://cuejack-relay.example.workers.dev", "relay check"},
	"schedule create": {`schedule create report --owner --route "$ORIGINATOR" --delegate --profile review --cwd "$PWD" --brief "Write the daily report" --cron "0 9 * * 1-5"`,
		`schedule create heartbeat --agent claude-1 --text "Check the build and tell me what failed." --every 1h --max-runs 24`,
		`schedule create look-again --text "Read the build's result." --at +2h`,
		`schedule create ci-watch --task task_123 --routine --every 1h --max-runs 8`},
	"schedule list":        {"schedule list", `schedule list --originator "$ORIGINATOR" --all --json`},
	"schedule show":        {"schedule show report"},
	"schedule edit":        {`schedule edit heartbeat --agent claude-2`, `schedule edit report --cron "30 9 * * 1-5" --unset until`},
	"schedule pause":       {"schedule pause report"},
	"schedule resume":      {"schedule resume report"},
	"schedule delete":      {"schedule delete heartbeat"},
	"schedule run":         {"schedule run report"},
	"schedule claim":       {"schedule claim sch_0123456789abcdef0123456789abcdef", `schedule claim report --owner --originator "$ORIGINATOR"`},
	"machine display-name": {`machine display-name "Studio Mac"`, `machine display-name Air --machine air`, "machine display-name --machine air --clear"},
	"profile check":        {"profile check", "profile check --profiles ./profiles.json"},
	"profile list":         {"profile list", "profile list --json"},
	"profile create":       {`profile create review --provider codex --purpose "code review" --effort high`, `profile create quick --provider claude --purpose "small fixes" --model sonnet --keep-session=false`},
	"profile edit":         {"profile edit review --effort medium", "profile edit review --unset model"},
	"profile remove":       {"profile remove quick"},

	"provider list":   {"provider list", "provider list --json"},
	"provider usage":  {"provider usage", "provider usage --refresh"},
	"provider set":    {"provider set codex --models gpt-5.5,gpt-5.5-mini --efforts medium,high", "provider set claude --modes default,plan"},
	"provider remove": {"provider remove codex"},

	"task delegate": {`task delegate --originator "$ORIGINATOR" --provider codex --cwd "$PWD" --brief "Fix the failing test in ./internal/x"`, `task delegate --originator "$ORIGINATOR" --profile review --cwd "$PWD" --brief-file brief.md --name review-1`,
		`task delegate --originator "$ORIGINATOR" --profile watch --cwd "$PWD" --brief "Check CI on main and tell me about new failures" --title ci-watch --every 1h --max-runs 9`},
	"task list":    {"task list", `task list --originator "$ORIGINATOR" --json`},
	"inbox digest": {"inbox digest dgt_0123456789abcdef0123456789abcdef --json"},
	"task show":    {"task show task_123", "task show task_123 --json"},
	"task message": {`task message --task task_123 --originator "$ORIGINATOR" --text "Also update the README"`},
	"task cancel":  {`task cancel task_123 --reason "not needed"`},
	"task accept":  {"task accept task_123"},
	"task watch":   {"task watch task_123"},

	"session view":    {"session view --json", "session view --session 0b5c6d1e-1f2a-4b3c-8d9e-0a1b2c3d4e5f --json"},
	"session adjust":  {"session adjust --context ctx_123 --effort high", "session adjust --context ctx_123 --mode plan"},
	"session close":   {"session close ctx_123"},
	"session handoff": {"session handoff planner --to claude-cli-1a2b3c", "session handoff 0b5c6d1e-1f2a-4b3c-8d9e-0a1b2c3d4e5f --to 9f8e7d6c-5b4a-4c3d-8e2f-1a0b9c8d7e6f --json"},
	"session purge":   {"session purge --dry-run", "session purge"},
	"session watch":   {"session watch ctx_123"},

	"workspace create": {`workspace create feature-x --cwd "$PWD"`, `workspace create feature-x --cwd "$PWD" --base main`},
	"workspace list":   {"workspace list", "workspace list --json"},
	"workspace show":   {"workspace show feature-x"},
	"workspace close":  {"workspace close feature-x"},

	"adapter status":   {"adapter status", "adapter status --json"},
	"adapter upgrade":  {"adapter upgrade"},
	"adapter rollback": {"adapter rollback"},

	"setup": {"setup"},

	"mcp": {"mcp --client claude", "mcp --originator"},

	"integrate claude":      {"integrate claude", "integrate claude --dry-run"},
	"integrate codex":       {"integrate codex", "integrate codex --dry-run"},
	"integrate antigravity": {"integrate antigravity", "integrate antigravity --dry-run"},
	"integrate mcp":         {"integrate mcp --print", "integrate mcp --print --client cursor"},
	"integrate status":      {"integrate status", "integrate status --client codex"},
}
