package menubar

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/cuejack/cuejack/internal/service"
)

type raw = json.RawMessage

type member struct {
	name  string
	value raw
}

// members are the members of a JSON object in the order they were sent, a
// repeated name too; ok is false for any other value.
func members(object raw) (out []member, ok bool) {
	d := json.NewDecoder(bytes.NewReader(object))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	for d.More() {
		t, err := d.Token()
		name, isName := t.(string)
		m := member{name: name}
		if err != nil || !isName || d.Decode(&m.value) != nil {
			return nil, false
		}
		out = append(out, m)
	}
	if _, err := d.Token(); err != nil { // the closing brace
		return nil, false
	}
	_, err := d.Token()
	return out, err == io.EOF
}

// parts are the members with these exact names. all is true when object has no
// others, and none twice.
func parts(object raw, names ...string) (got map[string]raw, all bool) {
	list, all := members(object)
	got = map[string]raw{}
	for _, m := range list {
		if got[m.name] != nil || !slices.Contains(names, m.name) {
			all = false
			continue
		}
		got[m.name] = m.value
	}
	return got, all
}

// callFacts are the parts of a request's tool call, each as it was sent and
// under its own name: Cuejack draws no conclusion from them. more is true when
// the call has anything that they do not show.
func callFacts(request raw) (facts []Fact, more bool, note string) {
	r, all := parts(request, "sessionId", "options", "toolCall")
	call, allCall := parts(r["toolCall"], "toolCallId", "status", "title", "kind", "name", "rawInput", "content", "locations")
	more = !all || !allCall
	add := func(group, name string, value raw) {
		if value != nil {
			facts = append(facts, valueFact(group, name, value))
		}
	}
	items := func(list raw) (out []raw) {
		unread := list != nil && (json.Unmarshal(list, &out) != nil || out == nil)
		more = more || unread
		return out
	}
	add("The app says", "title", call["title"])
	add("The app says", "kind", call["kind"])
	add("The app says", "tool", call["name"])
	var changes []map[string]raw
	for _, item := range items(call["content"]) {
		c, all := parts(item, "type", "content")
		if t, allText := parts(c["content"], "type", "text"); all && allText && string(t["type"]) == `"text"` && string(c["type"]) == `"content"` && t["text"] != nil {
			add("The app says", "text", t["text"])
			continue
		}
		d, all := parts(item, "type", "path", "oldText", "newText")
		more = more || !all || string(d["type"]) != `"diff"` || d["path"] == nil || d["newText"] == nil
		changes = append(changes, d)
	}
	input, _ := members(call["rawInput"])
	for _, m := range input {
		if m.name == "" || m.name[0] == '"' || hidesEnds(m.name) {
			m.name = jsonText(m.name)
		}
		add("Input", m.name, m.value)
	}
	if len(input) == 0 {
		add("Input, one value", "", call["rawInput"])
	}
	for _, d := range changes {
		add("Changes", "file", d["path"])
		if string(d["oldText"]) != "null" { // ACP's word for a new file
			add("Changes", "removed", d["oldText"])
		}
		add("Changes", "added", d["newText"])
	}
	files := items(call["locations"])
	for _, item := range files {
		l, all := parts(item, "path", "line")
		more = more || !all || l["path"] == nil
		add("Files", "path", l["path"])
		add("Files", "line", l["line"])
	}
	if !more && string(call["kind"]) == `"edit"` && len(changes) == 0 && slices.Contains([]string{"", "null", "{}"}, string(call["rawInput"])) {
		if note = "The app did not send the changes."; len(files) > 0 {
			note = "The app sent file names only. It did not send the changes."
		}
	}
	// An escaped character reads as its escape written out; the record tells
	// the two apart.
	return facts, more || slices.ContainsFunc(facts, func(f Fact) bool { return ReviewText(f.Name+f.Value) != f.Name+f.Value }), note
}

// hidesEnds reports a text of one line whose first or last characters are
// white space, which nobody can see.
func hidesEnds(s string) bool {
	seen := strings.TrimSpace(s)
	return seen != s && !strings.Contains(seen, "\n")
}

func jsonText(s string) string { b, _ := json.Marshal(s); return string(b) }

// textFact shows a text as itself, and as JSON when its ends hide.
func textFact(group, name, s string) Fact {
	switch {
	case s == "":
		return Fact{Group: group, Name: name, Form: "empty"}
	case hidesEnds(s):
		return Fact{Group: group, Name: name, Value: jsonText(s), Form: "JSON"}
	}
	return Fact{Group: group, Name: name, Value: s}
}

// valueFact shows a text by textFact, and any other value as JSON, named so.
func valueFact(group, name string, value raw) Fact {
	var s string
	if value[0] == '"' && json.Unmarshal(value, &s) == nil {
		return textFact(group, name, s)
	}
	var b bytes.Buffer
	if json.Compact(&b, value) == nil && b.Len() > 60 {
		b.Reset()
		_ = json.Indent(&b, value, "", "  ")
	}
	return Fact{Group: group, Name: name, Value: b.String(), Form: "JSON"}
}

// approvalActs are Cuejack's own words for a choice, by its ACP kind: the
// agent's app names its options as it likes, "Cancel" too.
var approvalActs = map[string]string{"allow_once": "Allow once", "allow_always": "Always allow", "reject_always": "Never allow"}

// approvalSheet asks for the option o of a request. How long a choice counts
// is the app's to say, in its own name for it.
func approvalSheet(a service.Approval, options []service.StatusOption, o service.StatusOption, who, record string) Sheet {
	act := cmp.Or(approvalActs[o.Kind], "Choose")
	facts, more, note := callFacts(a.Request)
	choice := []Fact{textFact("The app says", "choice", o.Name)}
	looks := func(name string) string { return strings.Join(strings.Fields(ReviewText(name)), " ") }
	if slices.ContainsFunc(options, func(v service.StatusOption) bool { return v.ID != o.ID && looks(v.Name) == looks(o.Name) }) {
		choice = append(choice, textFact("The app says", "id", o.ID))
	}
	return Sheet{Title: strings.TrimSuffix(act, " once") + " this for " + who + "?", Text: note, Act: act, Lasting: o.Kind != "allow_once",
		Facts: append(choice, facts...), Record: record, Open: more}
}
