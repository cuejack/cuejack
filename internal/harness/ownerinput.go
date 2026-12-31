package harness

import (
	"regexp"
	"strconv"
	"strings"
)

// The marker line of an owner input: what the session gets before the
// owner's text. One place builds it and reads it back, for the core and
// for a plugin that finds an input's id on its harness's own record of who
// submitted a row.

// OwnerInputMark is what an owner input's marker line says.
type OwnerInputMark struct {
	// Device is the paired device's name; "" for a local owner call.
	Device string
	// ID is the input's id; "" when the line has none, or only Short.
	ID string
	// Short is the first digits of the id, which a session's own inputs
	// tell apart: the ledger has the whole id.
	Short string
}

// phoneNote is the line after the marker line of a session's first input from
// a paired device: agents write no diagram for a terminal. It says what the
// phone does, not where the owner reads.
const phoneNote = "[The user's phone shows ```mermaid blocks as diagrams.]"

// ownerMarker matches the marker line, the phone's note and the blank line after them;
// oldMarker the line as it was before, which stands in transcripts.
var (
	ownerMarker = regexp.MustCompile(`^\[From the user(?:, ([^\[\]·\n]+?))?(?: · [0-9]+ files?)?(?: · ([0-9a-f]{8}))?\]\n(?:` + regexp.QuoteMeta(phoneNote) + `\n)?\n`)
	oldMarker   = regexp.MustCompile(`^\[From the user(?: on device ("(?:[^"\\]|\\.)*"))?, through Cuejack(?: · (inp_[0-9a-f]{32}))?\]\n\n`)
)

// markerName replaces what the marker line uses itself, or cannot hold, in
// a device's name.
var markerName = strings.NewReplacer("[", "(", "]", ")", "·", "-", "\n", " ", "\r", " ")

// OwnerInputText is the text a session gets for an owner input: the marker
// line, with the device it came from, how many files Cuejack lists at the end
// of the text and the first digits of the input's id, each when given (the
// count alone says that the list is Cuejack's), the phone's note when it is the session's first input
// from a paired device, a blank line, then the text.
func OwnerInputText(device, id, text string, files int, firstFromPhone bool) string {
	line := "[From the user"
	if name := strings.TrimSpace(markerName.Replace(device)); name != "" {
		line += ", " + name
	}
	switch {
	case files == 1:
		line += " · 1 file"
	case files > 1:
		line += " · " + strconv.Itoa(files) + " files"
	}
	if IsOwnerInputID(id) {
		line += " · " + id[len("inp_"):len("inp_")+8]
	}
	line += "]\n"
	if firstFromPhone {
		line += phoneNote + "\n"
	}
	return line + "\n" + text
}

// inputID matches an owner input's id.
var inputID = regexp.MustCompile(`^inp_[0-9a-f]{32}$`)

// IsOwnerInputID reports whether id has the form of an owner input's id.
func IsOwnerInputID(id string) bool { return inputID.MatchString(id) }

// OwnerInputIn reads the marker line that text starts with: what it says
// and the text after it. The line alone never proves who wrote it: only a
// plugin calls this, and only for a row that its harness's own record
// says Cuejack submitted.
func OwnerInputIn(text string) (mark OwnerInputMark, rest string, ok bool) {
	if m := oldMarker.FindStringSubmatch(text); m != nil {
		if m[1] != "" {
			mark.Device, _ = strconv.Unquote(m[1])
		}
		mark.ID = m[2]
		return mark, text[len(m[0]):], true
	}
	m := ownerMarker.FindStringSubmatch(text)
	if m == nil {
		return OwnerInputMark{}, text, false
	}
	return OwnerInputMark{Device: m[1], Short: m[2]}, text[len(m[0]):], true
}
