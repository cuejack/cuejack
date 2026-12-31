package task

import (
	_ "embed"
	"hash/fnv"
	"strings"
	"unicode/utf8"
)

// NameNickname is the source of a shown name that is the agent's nickname
// alone.
const NameNickname = "nickname"

// nicknameData is the nickname list: one name of a star, a planet or
// a moon per line; lines starting with # are notes. The list is fixed:
// the index depends on its length, so any change renames almost every agent.
//
//go:embed nicknames.txt
var nicknameData string

var nicknames = func() []string {
	var out []string
	for _, line := range strings.Split(nicknameData, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}()

// Nickname is an agent's nickname: the name at FNV-1a of its handle in the
// list. Nothing stores it. A qualified handle, <handle>@<machine> or
// <handle>#<table>, names the same agent, so it has the nickname of its
// handle.
func Nickname(handle string) string {
	if i := strings.IndexAny(handle, "@#"); i > 0 {
		handle = handle[:i]
	}
	h := fnv.New32a()
	h.Write([]byte(handle))
	return nicknames[h.Sum32()%uint32(len(nicknames))]
}

// maxShownName is the bound of a shown name in characters.
const maxShownName = 128

// RecordedName is an agent's recorded display name and its source (owner,
// user, task, auto, preview; both empty without a name). Display takes a
// ShownName, made from it only by Shown.
type RecordedName struct {
	Name   string `json:"name"`
	Source string `json:"nameSource,omitempty"`
}

// WireName decodes a recorded name that another Cuejack gives for its agent
// handle: the handle as name with no source is the older form of an unnamed
// agent, so no name. Each wire bounds the text itself; this is the one decoder
// they share (a machine's view and agent route, table cards and table
// messages).
func WireName(r RecordedName, handle string) RecordedName {
	if r.Source == "" && r.Name == handle {
		return RecordedName{}
	}
	return r
}

// ShownName is the text to show for an agent.
type ShownName string

// Shown is the name to show for the agent with handle and recorded name r, and
// its source. It is the only conversion from a recorded name to a shown one.
func Shown(r RecordedName, handle string) (ShownName, string) {
	switch {
	case r.Name == "":
		return ShownName(Nickname(handle)), NameNickname
	case r.Source == NameTask:
		prefix := Nickname(handle) + " · "
		name := r.Name
		room := maxShownName - utf8.RuneCountInString(prefix)
		if runes := []rune(name); len(runes) > room {
			name = string(runes[:room-1]) + "…"
		}
		return ShownName(prefix + name), r.Source
	}
	return ShownName(r.Name), r.Source
}

// Shown is the agent's shown name and its source (Shown).
func (a Agent) Shown() (ShownName, string) {
	return Shown(a.Name, a.Handle)
}
