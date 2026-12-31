package harness

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Edit is what an edit call changed, from the harness's own record of it. The
// counts are of all files; Files and Diffs are what fits in the bounds.
type Edit struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
	// Files are the first files, each once; More counts the others.
	Files []FileEdit `json:"files,omitempty"`
	More  int        `json:"more,omitempty"`
	// Diffs[i] is the change of Files[i], as the lines of a unified diff without
	// the file's own head. They are apart from Files, so that a page of calls is
	// read without them.
	Diffs []string `json:"diffs,omitempty"`
}

// FileEdit is one file of an Edit; Cut counts the lines that its diff leaves out.
type FileEdit struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Cut     int    `json:"cut,omitempty"`
}

// The bounds of an Edit, in files and in bytes as JSON.
const (
	maxEditFiles  = 64
	editPathBytes = 8 << 10
	editDiffBytes = 8 << 10
)

// EditReader is a hosted plugin whose adapter's session/update can tell what an
// edit call changed.
type EditReader interface {
	Hosted
	// HostedEdit takes one tool_call or tool_call_update into its call's state,
	// and reads the edit from that; nil when it does not tell.
	HostedEdit(call *EditCall, update json.RawMessage) *Edit
}

// WordsReader is a hosted plugin whose agent says in words what a command is for.
type WordsReader interface {
	Hosted
	// HostedWords is what one tool_call or tool_call_update says, "" for nothing.
	// It is the agent's own claim: only a step's line shows it, never an approval.
	HostedWords(update json.RawMessage) string
}

// EditCall is what a hosted call's updates last gave of its change: each update
// replaces the parts that it carries. Tool and Record are the harness's own.
type EditCall struct {
	Locations json.RawMessage `json:"locations"`
	Content   json.RawMessage `json:"content"`
	Tool      string          `json:"-"`
	Record    json.RawMessage `json:"-"`
}

// FileChange is one change of a file as a harness records it: Kind add with the
// New text, delete with the Old one, or update with the lines of its Patch from
// the first @@, else both texts. A text that the record does not have is nil,
// never "". Head is a line to show above the change.
type FileChange struct {
	Kind, Path, Head string
	Old, New         *string
	Patch            []string
}

type diffLine struct{ sign, text string }

// NewEdit is the one check of a record: nil, the edit is not known, unless every
// change is whole.
func NewEdit(changes []FileChange) *Edit {
	type file struct {
		FileEdit
		lines []diffLine
	}
	var files []*file
	byPath := map[string]*file{}
	e := &Edit{}
	for _, c := range changes {
		lines, ok := c.lines()
		if !ok || c.Path == "" {
			return nil
		}
		f := byPath[c.Path]
		if f == nil {
			f = &file{FileEdit: FileEdit{Path: c.Path}}
			byPath[c.Path] = f
			files = append(files, f)
		}
		f.lines = append(f.lines, lines...)
		for _, l := range lines {
			switch l.sign {
			case "+":
				f.Added++
				e.Added++
			case "-":
				f.Removed++
				e.Removed++
			}
		}
	}
	if len(files) == 0 {
		return nil
	}
	paths, room := editPathBytes, editDiffBytes
	for _, f := range files {
		if paths -= jsonSize(f.Path); paths < 0 || len(e.Files) == maxEditFiles {
			e.More, paths = e.More+1, -1
			continue
		}
		var diff strings.Builder
		for i, l := range f.lines {
			// The line end is no part of what is shown, CRLF included.
			text := l.sign + strings.TrimSuffix(strings.TrimSuffix(l.text, "\n"), "\r")
			if room -= jsonSize(text); room < 0 {
				f.Cut = len(f.lines) - i
				break
			}
			if i > 0 {
				diff.WriteByte('\n')
			}
			diff.WriteString(text)
		}
		e.Files, e.Diffs = append(e.Files, f.FileEdit), append(e.Diffs, diff.String())
	}
	return e
}

func jsonSize(s string) int {
	b, _ := json.Marshal(s)
	return len(b)
}

// lines are the change's lines; ok is false when the record misses a part.
func (c FileChange) lines() (out []diffLine, ok bool) {
	if c.Head != "" {
		out = []diffLine{{"", c.Head}}
	}
	switch {
	case c.Kind == "add" && c.New != nil:
		return signed(out, "+", *c.New), true
	case c.Kind == "delete" && c.Old != nil:
		return signed(out, "-", *c.Old), true
	case c.Kind == "update" && len(c.Patch) > 0:
		return patchLines(out, c.Patch)
	case c.Kind == "update" && c.Old != nil && c.New != nil:
		return diffLines(out, *c.Old, *c.New)
	}
	return nil, false
}

var hunkHead = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+\d+(?:,(\d+))? @@`)

// patchLines are the lines of hunks that have as many as their heads say.
func patchLines(out []diffLine, patch []string) (_ []diffLine, ok bool) {
	left := map[byte]int{} // of each side of the hunk
	for _, l := range patch {
		if strings.Trim(l, "\r\n") == "" {
			l = " " + l // an empty line around the change, without its space
		}
		if m := hunkHead.FindStringSubmatch(l); m != nil && left['-'] == 0 && left['+'] == 0 {
			for i, sign := range []byte("-+") {
				left[sign] = 1 // a count left out
				if m[i+1] != "" {
					left[sign], _ = strconv.Atoi(m[i+1])
				}
			}
			if ok = left['-']+left['+'] > 0; !ok {
				return nil, false
			}
			out = append(out, diffLine{"", l})
			continue
		}
		switch l[0] {
		case ' ':
			left['-']--
			left['+']--
		case '-', '+':
			left[l[0]]--
		case '\\': // No newline at end of file
		default:
			return nil, false
		}
		if left['-'] < 0 || left['+'] < 0 {
			return nil, false
		}
		out = append(out, diffLine{l[:1], l[1:]})
	}
	return out, ok && left['-'] == 0 && left['+'] == 0
}

func signed(out []diffLine, sign string, text string) []diffLine {
	for l := range strings.Lines(text) {
		out = append(out, diffLine{sign, l})
	}
	return out
}

// maxDiffCells bounds diffLines' table.
const maxDiffCells = 1 << 21

// diffLines adds the shortest diff of two texts to out; ok is false when they
// are too long to compare.
func diffLines(out []diffLine, from, to string) (_ []diffLine, ok bool) {
	a, b := slices.Collect(strings.Lines(from)), slices.Collect(strings.Lines(to))
	w := len(b) + 1
	if from == to {
		return out, true
	}
	if len(a)+1 > maxDiffCells/w {
		return nil, false
	}
	// common[i*w+j] is how many lines a[i:] and b[j:] have in common, in order.
	common := make([]int32, (len(a)+1)*w)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i*w+j] = common[(i+1)*w+j+1] + 1
			} else {
				common[i*w+j] = max(common[(i+1)*w+j], common[i*w+j+1])
			}
		}
	}
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			out = append(out, diffLine{" ", a[i]})
			i, j = i+1, j+1
		case j == len(b) || (i < len(a) && common[(i+1)*w+j] >= common[i*w+j+1]):
			out = append(out, diffLine{"-", a[i]})
			i++
		default:
			out = append(out, diffLine{"+", b[j]})
			j++
		}
	}
	return out, true
}
