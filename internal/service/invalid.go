package service

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cuejack/cuejack/internal/task"
)

// MaxErrorBody bounds an error body as the local client reads it
// (local.Client): a refusal's whole body, encoded by EncodeJSON, fits it.
const MaxErrorBody = 4096

// keptCauses is how many causes a refusal keeps when all of them do not
// fit MaxErrorBody; it says how many it left out.
const keptCauses = 8

// valueBudgets are the sizes a shown value is cut to, largest first, until
// the refusal fits: a path of PATH_MAX fits whole when nothing else is long.
var valueBudgets = []int{1024, 256, 64, 16}

// refused is the invalid_argument of a request's causes (task.Invalid):
// each field that broke a rule, by name, with its value where safe, what
// the context has and the next step. The text is built from the typed
// causes only, and the whole body fits MaxErrorBody as the wire encodes
// it: values are cut first, then causes after the first keptCauses (and
// fewer when needed), and the text says how many it left out.
func refused(causes []task.Cause) error {
	counts := []int{len(causes)}
	for n := min(keptCauses, len(causes)-1); n >= 1; n-- {
		counts = append(counts, n)
	}
	for _, n := range counts {
		for _, max := range valueBudgets {
			if e := (&Error{Code: InvalidArgument, Message: render{max: max}.text(causes[:n], len(causes)-n)}); fits(e) {
				return e
			}
		}
	}
	return fail(InvalidArgument, fmt.Sprintf("%d fields of the request are not valid. Their text does not fit this answer: "+
		"give fewer or shorter values and call again.", len(causes)))
}

// fits reports whether e's body, as the wire encodes it, fits MaxErrorBody.
func fits(e *Error) bool {
	var b bytes.Buffer
	return EncodeJSON(&b, e) == nil && b.Len() <= MaxErrorBody
}

// render says causes with each shown value cut to max bytes.
type render struct{ max int }

// text says each cause in order, and how many were left out. Fields that
// do not go with the same other field share one sentence; each next step
// is said once.
func (r render) text(causes []task.Cause, left int) string {
	var said, next []string
	seen := map[string]bool{}
	step := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			next = append(next, s)
		}
	}
	grouped := map[string]bool{}
	for i, c := range causes {
		if c.Rule == task.RuleNotWith {
			if grouped[c.With] {
				continue
			}
			grouped[c.With] = true
			var fields []string
			for _, d := range causes[i:] {
				if d.Rule == task.RuleNotWith && d.With == c.With {
					f := d.Field
					if d.Given != "" {
						f += " " + r.value(d.Given)
					}
					fields = append(fields, f)
					step(notWithStep(d))
				}
			}
			verb := "does"
			if len(fields) > 1 {
				verb = "do"
			}
			said = append(said, fieldList(fields, "and")+" "+verb+" not go with "+c.With+".")
			continue
		}
		text, then := r.cause(c)
		said = append(said, text)
		step(then)
	}
	out := append(said, next...)
	switch {
	case left == 1:
		out = append(out, "1 more field is not valid: fix these and call again to see it.")
	case left > 1:
		out = append(out, fmt.Sprintf("%d more fields are not valid: fix these and call again to see them.", left))
	}
	return strings.Join(out, " ")
}

// cause says one cause other than RuleNotWith, and its next step.
func (r render) cause(c task.Cause) (text, next string) {
	f, v := c.Field, r.value(c.Given)
	switch c.Rule {
	case task.RuleMissing:
		return missingText(f), ""
	case task.RuleTooLong:
		text = fmt.Sprintf("%s has %d bytes. The limit is %s.", f, c.Size, bytesText(c.Limit))
		if c.With != "" {
			text = fmt.Sprintf("A peer task's %s has %d bytes. The limit is %s.", f, c.Size, bytesText(c.Limit))
		}
		if f == "brief" || f == "text" {
			next = "Write the rest to a file and give its path."
		}
		return text, next
	case task.RuleTooMany:
		if f == "members" {
			return fmt.Sprintf("members makes %d members. A swarm has at most %d.", c.Size, c.Limit), ""
		}
		return fmt.Sprintf("%s has %d items. The limit is %d.", f, c.Size, c.Limit), ""
	case task.RuleBadValue:
		return badValueText(c, v), ""
	case task.RuleRepeated:
		return f + " " + v + " is given twice. Each member's name must differ, also after count (NAME-1 to NAME-N).", ""
	case task.RuleNotAbsolute:
		return f + " " + v + " is not an absolute, clean path.", "Give a path that starts with /, without . or .. parts and without a / at the end."
	case task.RuleNotDirectory:
		return f + " " + v + " is not an existing directory.", "Give the absolute path of a directory."
	case task.RuleNeeds:
		return needsText(c, v), ""
	case task.RuleContextDiffers:
		return fmt.Sprintf("%s %s does not match this context's %s %s.", f, v, f, r.contextValue(c.Has)), differsStep(f)
	case task.RuleContextHasNone:
		switch f {
		case "start":
			return "The context has no workspace, so start " + v + " does not apply.", "Omit start."
		case "base":
			return "base " + v + " does not apply: this context has no worktree base.", "Leave out base, or delegate a new context with a worktree."
		}
		return f + " " + v + " does not apply: this context has no " + f + ".", "Leave out " + f + ", or delegate a new context."
	}
	return f + " is not valid.", ""
}

func missingText(f string) string {
	if memberField(f) == "provider" {
		p := strings.TrimSuffix(f, "provider")
		return "Give " + p + "provider or " + p + "profile: each member needs one. The providers tool lists them."
	}
	switch f {
	case "members":
		return "Give members: a list of at least one member."
	case "provider":
		return "Give provider or profile: a new context needs one. The providers tool lists them."
	case "cwd":
		return "Give cwd: the absolute directory where a new context works."
	case "brief":
		return "Give brief: the task to do."
	case "text":
		return "Give text: it is empty."
	case "key":
		return "key is blank. Give a key, or leave it out."
	}
	return "Give " + f + "."
}

func badValueText(c task.Cause, v string) string {
	f := c.Field
	switch memberField(f) {
	case "name":
		return f + " " + v + " is not valid. A member's name is 1 to 32 letters, digits, _ or -, starts with a letter or digit, and is not all."
	case "count":
		return fmt.Sprintf("%s %s is not valid. count is a whole number from 1 to %d.", f, v, task.MaxMembers)
	case "profile", "provider":
		return f + " " + v + " is not a valid name. A name is 1 to 64 lower-case letters, digits or dashes, and starts with a letter or digit. " +
			"The providers tool lists them."
	}
	switch f {
	case "finalizer":
		return "finalizer " + v + " names no member. Give the name of one member (with count, NAME-1 to NAME-N), or omit finalizer for the first."
	case "profile", "provider":
		return f + " " + v + " is not a valid name. A name is 1 to 64 lower-case letters, digits or dashes, and starts with a letter or digit. " +
			"The providers tool lists them."
	case "title":
		return fmt.Sprintf("title is not valid. A title is one line of at most %d characters, without control characters.", task.MaxTitle)
	case "name":
		return fmt.Sprintf("name is not valid. A name is one line of at most %d characters, without control characters.", task.MaxLabel)
	case "base":
		return "base " + v + " is not a valid branch or commit: give at most 256 bytes, without control characters, that do not start with -."
	case "start":
		return "start " + v + " is not valid. Use now or workspaceIdle."
	case "brief", "text":
		if c.With != "" {
			return "A peer task's " + f + " must be UTF-8 without control characters. Tab and newline are allowed."
		}
		return f + " must be UTF-8 without control characters. Tab and newline are allowed."
	}
	if v == "" {
		return f + " is not valid."
	}
	return f + " " + v + " is not valid."
}

func needsText(c task.Cause, v string) string {
	switch {
	case c.Field == "defaultBase" && c.With == "base":
		return "defaultBase needs base: the branch or commit to make the repository's default."
	case c.Field == "defaultBase":
		return "defaultBase needs a new worktree: give it only for a new context in a git repository, without worktree false."
	case c.Field == "start":
		return "start " + v + " needs an existing workspace: give workspace, or contextId of a context that has one."
	case c.Field == "files":
		return "files go with text: give text too. Nothing was sent."
	}
	return c.Field + " needs " + c.With + "."
}

// memberField is the field of a member cause (members[0].name is name),
// "" for a field of the call.
func memberField(f string) string {
	if !strings.HasPrefix(f, "members[") {
		return ""
	}
	return f[strings.LastIndexByte(f, '.')+1:]
}

// differsStep is the next step after a continuation's field that differs
// from its context.
func differsStep(f string) string {
	switch f {
	case "base":
		return "A context keeps its base. To work from another base, have the executor rebase, or delegate a new context."
	case "provider", "profile":
		return "A context keeps its " + f + ". Leave out " + f + ", or delegate a new context without contextId."
	case "cwd":
		return "A context keeps its cwd. Leave out cwd, or delegate a new context without contextId."
	}
	return "A context keeps its workspace. Leave out " + f + ", or delegate a new context without contextId."
}

// notWithStep is the next step after a field that does not go with c.With:
// a field that only a new context of this machine takes says so, any other
// says what c.With takes.
func notWithStep(c task.Cause) string {
	switch c.Field {
	case "branch":
		return "branch names the branch of a new worktree. Remove branch: the workspace has its branch, or there is none."
	case "defaultBase":
		return "defaultBase sets the base of new worktrees in this repository. Give it only for a new context with a new worktree."
	case "keepSession":
		return "keepSession applies only to a new context on this machine: a context keeps the choice it was created with, " +
			"and another machine's own settings decide there."
	case "routine":
		return "A routine runs on an executor of this machine."
	}
	switch c.With {
	case "to", "a peer context":
		return "A task for a peer takes only to, brief and title: the peer works where it already is, with its own settings. " +
			"To start an executor, give provider or profile and cwd instead of to."
	case "worktree false":
		return "Without a worktree there is no base, branch or workspace. Remove them, or leave out worktree."
	case "workspace":
		return "An existing workspace has its own base and branch. Remove them, or leave out workspace."
	case "members":
		return "A swarm is always new work on this machine. Give provider, profile, model, effort, mode and speed in each member, not on the call."
	}
	return "Remove " + c.Field + "."
}

// value is a value as the text shows it: at most r.max bytes (a cut says
// so with "..."), quoted when it has a space, a quote or a control
// character.
func (r render) value(v string) string {
	cut := false
	if len(v) > r.max {
		v, cut = v[:r.max], true
		for !utf8.ValidString(v) {
			v = v[:len(v)-1]
		}
	}
	if strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' }) >= 0 {
		v = strconv.Quote(v)
	}
	if cut {
		v += "..."
	}
	return v
}

// contextValue is a context's value, "(none)" when it has none.
func (r render) contextValue(v string) string {
	if v == "" {
		return "(none)"
	}
	return r.value(v)
}

func bytesText(n int) string {
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%d bytes (%d KiB)", n, n/1024)
	}
	return fmt.Sprintf("%d bytes", n)
}

// fieldList joins field names: "a", "a and b", "a, b and c".
func fieldList(fields []string, conj string) string {
	switch len(fields) {
	case 0:
		return ""
	case 1:
		return fields[0]
	}
	return strings.Join(fields[:len(fields)-1], ", ") + " " + conj + " " + fields[len(fields)-1]
}

// notDirectory refuses a cwd that is not an existing directory, by its
// value.
func notDirectory(cwd string) error {
	return refused([]task.Cause{{Field: "cwd", Rule: task.RuleNotDirectory, Given: cwd}})
}
