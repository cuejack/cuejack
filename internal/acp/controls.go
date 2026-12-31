package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Kinds of a form's control.
const (
	ControlText    = "text"
	ControlSecret  = "secret"
	ControlNumber  = "number"
	ControlDate    = "date"
	ControlList    = "list"    // text, one item on each line
	ControlOne     = "one"     // one of Choices
	ControlSeveral = "several" // any of Choices
	ControlYesNo   = "yesno"   // one of Choices, Yes and No
)

// Control is one field of a form as a surface shows it, named by its
// position. A surface needs nothing of the schema: it shows the controls and
// gives back Inputs, and Form.Answer makes the content.
type Control struct {
	Kind string `json:"kind"`
	// Label differs between the controls; a lone field without a title has
	// none, the question is its label.
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	// Limits say what it takes ("1024 to 65535", "Pick at most 2").
	Limits      string `json:"limits,omitempty"`
	Required    bool   `json:"required,omitempty"`
	NamedSecret bool   `json:"namedSecret,omitempty"`
	// Choices have labels that differ.
	Choices []ControlChoice `json:"choices,omitempty"`
	// Text or Picks are the default, which the control shows exactly.
	Text  *string `json:"text,omitempty"`
	Picks []int   `json:"picks,omitzero"`
	// Empty: a ControlSeveral or ControlList that takes an empty list as an
	// answer.
	Empty bool `json:"empty,omitempty"`
}

type ControlChoice struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Input is what the owner did with the control at position At: the text as
// typed, or the positions of the picked choices. Empty text and no picks are
// a cleared control. A control without an Input is untouched, and answers
// with the default it shows.
type Input struct {
	At    int     `json:"at"`
	Text  *string `json:"text,omitempty"`
	Picks []int   `json:"picks,omitzero"`
}

// ErrInput is an input that is not one position with one text or list of
// picks.
var ErrInput = errors.New("each input needs one position (at) and one text or list of picks")

// UnmarshalJSON reads an input strictly: a missing, null or repeated
// position must never become position 0.
func (in *Input) UnmarshalJSON(raw []byte) error {
	*in = Input{}
	names, values, err := ordered(raw)
	if err != nil {
		return ErrInput
	}
	position := func(raw json.RawMessage, to *int) bool { return token(raw) == '0' && json.Unmarshal(raw, to) == nil }
	at := false
	for i, name := range names {
		ok := false
		switch name {
		case "at":
			at = position(values[i], &in.At)
			ok = at
		case "text":
			ok = token(values[i]) == '"' && json.Unmarshal(values[i], &in.Text) == nil
		case "picks":
			var list []json.RawMessage
			ok = token(values[i]) == '[' && json.Unmarshal(values[i], &list) == nil
			in.Picks = make([]int, len(list))
			for j, p := range list {
				ok = ok && position(p, &in.Picks[j])
			}
		}
		if !ok {
			return ErrInput
		}
	}
	if !at || (in.Text == nil) == (in.Picks == nil) {
		return ErrInput
	}
	return nil
}

// ErrNotShown is a form that controls cannot show honestly: it is answered
// with content by field names.
var ErrNotShown = errors.New("the form cannot be shown as controls; give content by field names")

// Controls are the form's controls in the form's order, or ErrNotShown.
func (f Form) Controls() ([]Control, error) {
	titles, names := make([]string, len(f.Fields)), f.names()
	for i, x := range f.Fields {
		titles[i] = x.Title
	}
	labels, ok := distinct(titles, names)
	if !ok {
		return nil, ErrNotShown
	}
	if len(f.Fields) == 1 && seen(titles[0]) == "" {
		labels[0] = ""
	}
	out := make([]Control, 0, len(f.Fields))
	for i, x := range f.Fields {
		c, ok := x.control()
		if !ok {
			return nil, ErrNotShown
		}
		for _, r := range f.Required {
			c.Required = c.Required || r == x.Name
		}
		c.Label = labels[i]
		c.Limits = x.limits(c)
		out = append(out, c)
	}
	return out, nil
}

func (x Field) control() (Control, bool) {
	c := Control{Description: x.Description, NamedSecret: x.NamedSecret}
	switch {
	case x.Secret:
		c.Kind = ControlSecret
		return c, len(x.Choices) == 0 && x.Type != "boolean" && x.Type != "array"
	case x.Type == "boolean":
		c.Kind, c.Choices = ControlYesNo, []ControlChoice{{Label: "Yes"}, {Label: "No"}}
	case len(x.Choices) > 0:
		c.Kind = ControlOne
		if x.Type == "array" {
			c.Kind = ControlSeveral
		}
		titles, values, once := make([]string, len(x.Choices)), make([]string, len(x.Choices)), map[string]bool{}
		for i, o := range x.Choices {
			if once[o.Value] {
				return c, false
			}
			titles[i], values[i], once[o.Value] = o.Title, o.Value, true
		}
		labels, ok := distinct(titles, values)
		if !ok {
			return c, false
		}
		for i, o := range x.Choices {
			c.Choices = append(c.Choices, ControlChoice{Label: labels[i], Description: o.Description})
		}
	case x.Type == "array":
		c.Kind = ControlList
	case x.Type == "number" || x.Type == "integer":
		c.Kind = ControlNumber
	case x.Format == "date":
		c.Kind = ControlDate
	default:
		c.Kind = ControlText
	}
	c.Empty = x.Type == "array" && x.check(json.RawMessage("[]")) == nil
	x.start(&c)
	return c, true
}

// start sets c's default when c, untouched, gives exactly that value back. A
// default that may break a constraint this package cannot check is left out.
func (x Field) start(c *Control) {
	if len(x.Default) == 0 || len(x.Unchecked) > 0 {
		return
	}
	x.preset(c)
	if back, err := x.value(*c, Input{Text: c.Text, Picks: c.Picks}); err != nil || !same(back, x.Default) {
		c.Text, c.Picks = nil, nil
	}
}

// same reports whether two JSON values are equal, numbers by their text.
func same(a, b json.RawMessage) bool {
	read := func(raw json.RawMessage) (v any) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&v)
		return v
	}
	return reflect.DeepEqual(read(a), read(b))
}

// preset puts the default in c.
func (x Field) preset(c *Control) {
	var text string
	var list []string
	switch c.Kind {
	case ControlYesNo:
		c.Picks = []int{1}
		if token(x.Default) == 't' {
			c.Picks = []int{0}
		}
		return
	case ControlOne, ControlSeveral:
		if c.Kind == ControlSeveral {
			_ = json.Unmarshal(x.Default, &list)
		} else {
			_ = json.Unmarshal(x.Default, &text)
			list = []string{text}
		}
		picks := []int{}
		for i, o := range x.Choices {
			for _, v := range list {
				if v == o.Value {
					picks = append(picks, i)
				}
			}
		}
		c.Picks = picks
		return
	case ControlNumber:
		text = string(bytes.TrimSpace(x.Default))
	case ControlList:
		_ = json.Unmarshal(x.Default, &list)
		text = strings.Join(list, "\n")
	default:
		_ = json.Unmarshal(x.Default, &text)
		if t, err := time.Parse(time.DateOnly, text); c.Kind == ControlDate && (err != nil || t.Year() < 1) {
			return // a date control has no year 0
		}
	}
	if text != "" && legible(text) {
		c.Text = &text
	}
}

// legible reports whether a text box shows s as it is: no control
// characters but tab and newline, nothing that turns the direction of the
// text, no replacement for a broken character.
func legible(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t' || r == unicode.ReplacementChar || unicode.Is(unicode.Bidi_Control, r)
	})
}

// lines gives the items of a text, one on each line, spaces kept. A pasted
// text can end its lines with CRLF.
func lines(s string) []string {
	out := []string{}
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// distinct labels each value by its title, else by itself. Labels that look
// the same get their value in quotes; false when some still do.
func distinct(titles, values []string) ([]string, bool) {
	out, count := make([]string, len(values)), map[string]int{}
	for i, v := range values {
		switch {
		case seen(titles[i]) != "":
			out[i] = titles[i]
		case v == "":
			out[i] = "(empty)"
		case seen(v) != v:
			out[i] = strconv.Quote(v)
		default:
			out[i] = v
		}
		count[seen(out[i])]++
	}
	for i, v := range values {
		if count[seen(out[i])] > 1 {
			out[i] += " (" + strconv.Quote(v) + ")"
		}
	}
	// A letter with a mark written as two characters looks like the one that
	// is one character: the first gets its value in codes.
	shapes := map[string]bool{}
	for _, l := range out {
		if !marked(l) {
			shapes[shape(l)] = true
		}
	}
	for i, v := range values {
		if marked(out[i]) && shapes[shape(out[i])] {
			out[i] += " (" + strconv.QuoteToASCII(v) + ")"
		}
	}
	once := map[string]bool{}
	for _, l := range out {
		if once[seen(l)] {
			return nil, false
		}
		once[seen(l)] = true
	}
	return out, true
}

func combining(r rune) bool { return r >= 0x300 && r <= 0x36f || r == 0x3099 || r == 0x309a }
func marked(s string) bool  { return strings.ContainsFunc(s, combining) }

// shape is s with one sign for each letter outside ASCII or with a mark: two
// labels of one shape can look the same.
func shape(s string) string {
	var out []rune
	for _, r := range seen(s) {
		switch {
		case combining(r) && len(out) > 0:
			out[len(out)-1] = unicode.ReplacementChar
		case r > unicode.MaxASCII:
			out = append(out, unicode.ReplacementChar)
		default:
			out = append(out, r)
		}
	}
	return string(out)
}

// seen is a label as the eye gets it: a run of space is one space, and what
// has no shape is not there.
func seen(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)), " ")
}

// limits are what c takes, with the constraints that are not checked.
func (x Field) limits(c Control) string {
	out := x.checkedLimits(c)
	if len(x.unmet) == 0 {
		return out
	}
	if out != "" {
		out += ". "
	}
	return out + "Not checked by Cuejack: " + strings.Join(x.unmet, ", ")
}

func (x Field) checkedLimits(c Control) string {
	switch c.Kind {
	case ControlNumber:
		var low, high *string
		if x.Minimum != nil {
			low = &x.Minimum.Text
		}
		if x.Maximum != nil {
			high = &x.Maximum.Text
		}
		if s := between("", low, high, ""); s != "" {
			return upper(s)
		}
		if x.Type == "integer" {
			return "A whole number"
		}
	case ControlSeveral:
		if s := between("Pick ", least(x.MinItems), count(x.MaxItems), ""); s != "" {
			return s
		}
		if c.Required && c.Empty {
			return "Pick any, or none"
		}
	case ControlList:
		if s := between("", least(x.MinItems), count(x.MaxItems), " items"); s != "" {
			return "One item on each line, " + s
		}
		if c.Required && c.Empty {
			return "One item on each line, or none"
		}
		return "One item on each line"
	case ControlText, ControlSecret:
		switch x.Format {
		case "email":
			return "An email address"
		case "uri":
			return "A link, as https://example.com"
		case "date-time":
			return "As 2026-01-31T15:00:00Z"
		}
		return upper(between("", least(x.MinLength), count(x.MaxLength), " characters"))
	}
	return ""
}

func between(before string, low, high *string, after string) string {
	switch {
	case low != nil && high != nil && *low == *high:
		return before + *low + after
	case low != nil && high != nil:
		return before + *low + " to " + *high + after
	case low != nil:
		return before + "at least " + *low + after
	case high != nil:
		return before + "at most " + *high + after
	}
	return ""
}

func count(n *int) *string {
	if n == nil {
		return nil
	}
	s := strconv.Itoa(*n)
	return &s
}

// least is a lower count, which says nothing at 0.
func least(n *int) *string {
	if n != nil && *n <= 0 {
		return nil
	}
	return count(n)
}

func upper(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Answer makes the content of an answer from what the owner did with the
// form's controls: what they show, and nothing else. A number is the text as
// typed. The error of a field is a *FieldError.
func (f Form) Answer(inputs []Input) (json.RawMessage, error) {
	controls, err := f.Controls()
	if err != nil {
		return nil, err
	}
	given := map[int]Input{}
	for _, in := range inputs {
		if _, again := given[in.At]; again || in.At < 0 || in.At >= len(controls) || (in.Text == nil) == (in.Picks == nil) {
			return nil, fmt.Errorf("the input at position %d is not one text or list of picks of a control", in.At)
		}
		given[in.At] = in
	}
	out := []byte("{")
	for i, x := range f.Fields {
		c := controls[i]
		in, touched := given[i]
		if !touched {
			in = Input{Text: c.Text, Picks: c.Picks}
			// An empty control that is required and may be empty is its answer.
			if c.Text == nil && c.Picks == nil && c.Empty && c.Required {
				if c.Kind == ControlList {
					in.Text = new(string)
				} else {
					in.Picks = []int{}
				}
			}
		}
		v, err := x.value(c, in)
		if err != nil {
			return nil, &FieldError{x.Name, err.Error()}
		}
		if v == nil {
			continue
		}
		name, _ := json.Marshal(x.Name)
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(append(append(out, name...), ':'), v...)
	}
	out = append(out, '}')
	return out, f.Validate(out)
}

// Answered is one field of a recorded answer in words.
type Answered struct {
	Label string `json:"label,omitempty"`
	Text  string `json:"text"`
}

// Answered lists the fields that an answer's content gives, in the form's
// order: a choice by its label, a number and a text as recorded.
func (f Form) Answered(content json.RawMessage) []Answered {
	var values map[string]json.RawMessage
	_ = json.Unmarshal(content, &values)
	controls, err := f.Controls()
	var out []Answered
	for i, x := range f.Fields {
		raw, ok := values[x.Name]
		if !ok {
			continue
		}
		if err != nil {
			out = append(out, Answered{x.Name, words(raw)})
			continue
		}
		c := controls[i]
		label := func(value string) string {
			if at := slices.IndexFunc(x.Choices, func(o Choice) bool { return o.Value == value }); at >= 0 {
				return c.Choices[at].Label
			}
			return value
		}
		text := words(raw)
		switch c.Kind {
		case ControlYesNo:
			text = map[bool]string{true: "Yes", false: "No"}[token(raw) == 't']
		case ControlOne:
			text = label(text)
		case ControlSeveral, ControlList:
			var list []string
			_ = json.Unmarshal(raw, &list)
			for i, v := range list {
				list[i] = label(v)
			}
			text = strings.Join(list, map[string]string{ControlSeveral: ", ", ControlList: "\n"}[c.Kind])
			if len(list) == 0 {
				text = "None"
			}
		}
		out = append(out, Answered{c.Label, text})
	}
	return out
}

// words is a string's text, or any other value as it is written.
func words(raw json.RawMessage) string {
	var s string
	if token(raw) == '"' && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// value is the JSON of what the control holds, nil for no answer.
func (x Field) value(c Control, in Input) (json.RawMessage, error) {
	if len(c.Choices) > 0 {
		if in.Text != nil {
			return nil, errors.New("pick from the choices")
		}
		once := map[int]bool{}
		for _, p := range in.Picks {
			if p < 0 || p >= len(c.Choices) || once[p] {
				return nil, errors.New("pick from the choices")
			}
			once[p] = true
		}
		if c.Kind == ControlSeveral {
			if in.Picks == nil || len(in.Picks) == 0 && !c.Empty {
				return nil, nil
			}
			picked := []string{}
			for i, o := range x.Choices {
				if once[i] {
					picked = append(picked, o.Value)
				}
			}
			return json.Marshal(picked)
		}
		switch {
		case len(in.Picks) == 0:
			return nil, nil
		case len(in.Picks) > 1:
			return nil, errors.New("pick one")
		case c.Kind == ControlYesNo:
			return json.Marshal(in.Picks[0] == 0)
		}
		return json.Marshal(x.Choices[in.Picks[0]].Value)
	}
	if in.Picks != nil {
		return nil, errors.New("give text")
	}
	if in.Text == nil || *in.Text == "" && !c.Empty {
		return nil, nil
	}
	switch x.Type {
	case "number", "integer":
		raw := json.RawMessage(strings.TrimSpace(*in.Text))
		if len(raw) == 0 {
			return nil, nil
		}
		if err := x.check(raw); err != nil {
			return nil, err // before the text is in the content: it may be no JSON
		}
		return raw, nil
	case "array":
		if items := lines(*in.Text); len(items) > 0 || c.Empty {
			return json.Marshal(items)
		}
		return nil, nil
	}
	return json.Marshal(*in.Text)
}
