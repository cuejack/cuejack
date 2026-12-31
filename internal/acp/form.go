package acp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Form is an elicitation's requestedSchema as ACP restricts it: a flat
// object of primitive properties (string, number, integer, boolean) and
// arrays of string choices, in the order the agent wrote them.
type Form struct {
	Fields   []Field
	Required []string
}

// Field is one property of a form. Unknown keywords are kept out of the
// model; Unchecked names the ones that constrain a value but that this
// package does not check (a pattern RE2 cannot compile, an unknown format).
type Field struct {
	Name        string
	Type        string // string, number, integer, boolean or array
	Title       string
	Description string
	// Choices are enum or oneOf values (string), or the items' enum or
	// anyOf values (array).
	Choices              []Choice
	MinLength, MaxLength *int
	Pattern, Format      string
	Minimum, Maximum     *Number
	MinItems, MaxItems   *int
	// Secret: the agent marked the field secret, its format is password
	// or a namespace of its _meta sets isSecret (vendorSecret).
	Secret bool
	// NamedSecret: the field asks for free text, is not Secret, and its name
	// or title is that of a password or key (namedSecret).
	NamedSecret bool
	// Default is the schema's default when it is a value the field takes;
	// any other default is left out, and a secret field has none.
	Default   json.RawMessage
	Unchecked []string
	// unmet are the same constraints with their values, for a control.
	unmet   []string
	pattern *regexp.Regexp
}

type Choice struct {
	Value       string `json:"value"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// ParseForm reads a requestedSchema. An error says why it is outside the
// ACP form rules: not an object of properties, a nested object, or an
// unknown property type.
func ParseForm(schema json.RawMessage) (Form, error) {
	var top struct {
		Type       string          `json:"type"`
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if len(bytes.TrimSpace(schema)) == 0 {
		return Form{}, errors.New("the form has no requestedSchema")
	}
	if err := json.Unmarshal(schema, &top); err != nil {
		return Form{}, fmt.Errorf("the requestedSchema is not a JSON object: %v", err)
	}
	if top.Type != "" && top.Type != "object" {
		return Form{}, fmt.Errorf("the requestedSchema has type %q, not object", top.Type)
	}
	names, props, err := ordered(top.Properties)
	if err != nil {
		return Form{}, fmt.Errorf("the requestedSchema properties are not an object: %v", err)
	}
	f := Form{Required: top.Required}
	for i, name := range names {
		field, err := parseField(name, props[i])
		if err != nil {
			return Form{}, err
		}
		f.Fields = append(f.Fields, field)
	}
	for _, r := range f.Required {
		if f.Field(r) == nil {
			return Form{}, fmt.Errorf("required field %q is not a property", r)
		}
	}
	return f, nil
}

type rawField struct {
	Type        string                     `json:"type"`
	Title       string                     `json:"title"`
	Description string                     `json:"description"`
	Enum        []string                   `json:"enum"`
	OneOf       []rawChoice                `json:"oneOf"`
	AnyOf       []rawChoice                `json:"anyOf"`
	Items       *rawField                  `json:"items"`
	Properties  json.RawMessage            `json:"properties"`
	MinLength   *int                       `json:"minLength"`
	MaxLength   *int                       `json:"maxLength"`
	Pattern     string                     `json:"pattern"`
	Format      string                     `json:"format"`
	Minimum     json.RawMessage            `json:"minimum"`
	Maximum     json.RawMessage            `json:"maximum"`
	MinItems    *int                       `json:"minItems"`
	MaxItems    *int                       `json:"maxItems"`
	Default     json.RawMessage            `json:"default"`
	Meta        map[string]json.RawMessage `json:"_meta"`
}

type rawChoice struct {
	Const       string `json:"const"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// knownFormats are the string formats ACP allows; "password" marks a secret.
var knownFormats = map[string]bool{"email": true, "uri": true, "date": true, "date-time": true}

// vendorSecret reports whether a namespace of a field's _meta marks the
// field secret (an adapter's own extension; codex-acp writes one). An
// isSecret that is not a boolean is an error.
func vendorSecret(meta map[string]json.RawMessage) (bool, error) {
	secret := false
	for _, ns := range slices.Sorted(maps.Keys(meta)) {
		raw := meta[ns]
		var v map[string]json.RawMessage
		if json.Unmarshal(raw, &v) != nil {
			continue // not an object: no namespace
		}
		// The key in any case, as encoding/json matched it before; each
		// variant counts, and one that is true hides the value.
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if !strings.EqualFold(key, "isSecret") {
				continue
			}
			var b bool
			if json.Unmarshal(v[key], &b) != nil {
				return false, fmt.Errorf("_meta.%s.%s is not a boolean", ns, key)
			}
			secret = secret || b
		}
	}
	return secret, nil
}

// secretWords are the words, and the pairs of words, that name a password, a
// key or a code; secretCJK the same in Chinese. notSecret are the words that,
// right after one, make it name something about it (a token limit).
var (
	secretWords = known([]string{"password", "passwords", "passwd", "passphrase", "passcode", "secret", "secrets", "token", "credential", "credentials", "apikey", "otp",
		"api key", "access key", "private key", "secret key", "signing key", "encryption key", "ssh key", "license key", "recovery key",
		"verification code", "recovery code", "security code"})
	secretCJK = []string{"密码", "口令", "密钥", "私钥", "令牌", "验证码"}
	notSecret = known([]string{"name", "names", "id", "type", "count", "limit", "budget", "length", "size", "policy", "manager", "expiry", "lifetime", "rotation", "path", "url"})
)

// namedSecret reports whether a field's name or title is that of a password
// or key. It is a guess from words: a reader warns, it never hides or refuses.
func namedSecret(name string) bool {
	for _, w := range secretCJK {
		if strings.Contains(name, w) {
			return true
		}
	}
	words := nameWords(name)
	for i := range words {
		for n := 1; n <= 2 && i+n <= len(words); n++ {
			if secretWords[strings.Join(words[i:i+n], " ")] && (i+n == len(words) || !notSecret[words[i+n]]) {
				return true
			}
		}
	}
	return false
}

// nameWords are a name's words in lower case: apiKey, API_KEY and "API key"
// are api and key.
func nameWords(name string) []string {
	var out []string
	var word []rune
	end := func() {
		if len(word) > 0 {
			out, word = append(out, strings.ToLower(string(word))), nil
		}
	}
	runes := []rune(name)
	for i, c := range runes {
		switch {
		case !unicode.IsLetter(c):
			end()
			continue
		case unicode.IsUpper(c) && i > 0 && (unicode.IsLower(runes[i-1]) || i+1 < len(runes) && unicode.IsUpper(runes[i-1]) && unicode.IsLower(runes[i+1])):
			end()
		}
		word = append(word, c)
	}
	end()
	return out
}

func parseField(name string, raw json.RawMessage) (Field, error) {
	var r rawField
	if err := json.Unmarshal(raw, &r); err != nil {
		return Field{}, fmt.Errorf("field %q is not a schema object: %v", name, err)
	}
	if len(r.Properties) > 0 || r.Type == "object" {
		return Field{}, fmt.Errorf("field %q is a nested object; a form holds only flat fields", name)
	}
	var keys, itemKeys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	if r.Items != nil {
		_ = json.Unmarshal(keys["items"], &itemKeys)
	}
	f := Field{Name: name, Type: r.Type, Title: r.Title, Description: r.Description, MinLength: r.MinLength, MaxLength: r.MaxLength,
		Pattern: r.Pattern, Format: r.Format, MinItems: r.MinItems, MaxItems: r.MaxItems,
		Secret: r.Format == "password"}
	for _, b := range []struct {
		key string
		raw json.RawMessage
		to  **Number
	}{{"minimum", r.Minimum, &f.Minimum}, {"maximum", r.Maximum, &f.Maximum}} {
		if len(b.raw) == 0 || token(b.raw) == 'n' {
			continue
		}
		n, ok := exactNumber(b.raw)
		if !ok {
			return Field{}, fmt.Errorf("field %q: %s is not a number", name, b.key)
		}
		*b.to = n
	}
	if marked, err := vendorSecret(r.Meta); err != nil {
		return Field{}, fmt.Errorf("field %q: %v", name, err)
	} else if marked {
		f.Secret = true
	}
	switch r.Type {
	case "string":
		f.Choices = choices(r.Enum, r.OneOf)
	case "number", "integer", "boolean":
	case "array":
		if r.Items == nil {
			return Field{}, fmt.Errorf("field %q is an array without items", name)
		}
		if len(r.Items.Properties) > 0 || (r.Items.Type != "" && r.Items.Type != "string") {
			return Field{}, fmt.Errorf("field %q is an array of %q; a form holds only lists of strings", name, r.Items.Type)
		}
		f.Choices = choices(r.Items.Enum, r.Items.AnyOf)
	default:
		return Field{}, fmt.Errorf("field %q has type %q; a form holds string, number, integer, boolean or array fields", name, r.Type)
	}
	if f.Pattern != "" {
		re, err := regexp.Compile(f.Pattern)
		if err != nil {
			f.Unchecked = append(f.Unchecked, "pattern")
		} else {
			f.pattern = re
		}
	}
	if f.Format != "" && !knownFormats[f.Format] && f.Format != "password" {
		f.Unchecked = append(f.Unchecked, "format")
	}
	// A keyword this package does not know may constrain the value; it is
	// named as not checked, never dropped.
	f.Unchecked = append(f.Unchecked, unknownKeywords(keys, known(append(checked[r.Type], annotations...)), "")...)
	f.Unchecked = append(f.Unchecked, unknownKeywords(itemKeys, itemKeywords, "items.")...)
	for _, u := range f.Unchecked {
		name := strings.TrimPrefix(u, "keyword ")
		value := keys[name]
		if item, ok := strings.CutPrefix(name, "items."); ok {
			value = itemKeys[item]
		}
		f.unmet = append(f.unmet, name+" "+cut(words(value), 80))
	}
	f.NamedSecret = !f.Secret && r.Type == "string" && len(f.Choices) == 0 && (namedSecret(name) || namedSecret(r.Title))
	if len(r.Default) > 0 && !f.Secret && f.check(r.Default) == nil {
		f.Default = r.Default
	}
	return f, nil
}

// cut is s in at most n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// annotations only describe a field or an item; they constrain nothing.
var annotations = []string{"type", "title", "description", "default", "_meta", "examples", "enumNames", "$comment"}

// checked are, by field type, the keywords this package checks, and
// itemKeywords those of an array's items: every other keyword of a field
// or its items is named as not checked (anyOf on a string, multipleOf, a
// format on a number).
var checked = map[string][]string{
	"string":  {"enum", "oneOf", "minLength", "maxLength", "pattern", "format"},
	"number":  {"minimum", "maximum"},
	"integer": {"minimum", "maximum"},
	"boolean": {},
	"array":   {"items", "minItems", "maxItems"},
}

var itemKeywords = known(append([]string{"enum", "anyOf"}, annotations...))

func known(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func unknownKeywords(keys map[string]json.RawMessage, known map[string]bool, prefix string) []string {
	var out []string
	for k := range keys {
		if !known[k] {
			out = append(out, "keyword "+prefix+k)
		}
	}
	sort.Strings(out)
	return out
}

func choices(enum []string, list []rawChoice) []Choice {
	var out []Choice
	for _, v := range enum {
		out = append(out, Choice{Value: v})
	}
	for _, c := range list {
		out = append(out, Choice{Value: c.Const, Title: c.Title, Description: c.Description})
	}
	return out
}

// ordered returns an object's keys in their written order with their values.
func ordered(raw json.RawMessage) ([]string, []json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil, errors.New("missing")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, nil, errors.New("not an object")
	}
	var names []string
	var values []json.RawMessage
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		name, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, err
		}
		if seen[name] {
			return nil, nil, fmt.Errorf("property %q is repeated", name)
		}
		seen[name] = true
		names, values = append(names, name), append(values, v)
	}
	return names, values, nil
}

// Field returns the named field, or nil.
func (f Form) Field(name string) *Field {
	for i := range f.Fields {
		if f.Fields[i].Name == name {
			return &f.Fields[i]
		}
	}
	return nil
}

// Secret lists the secret fields' names.
func (f Form) Secret() []string {
	var out []string
	for _, x := range f.Fields {
		if x.Secret {
			out = append(out, x.Name)
		}
	}
	return out
}

// A FieldError is a value that a field of the form does not take, or a
// required field without one. Problem says what the field takes, never the
// value of a secret field.
type FieldError struct{ Field, Problem string }

func (e *FieldError) Error() string { return fmt.Sprintf("field %q: %s", e.Field, e.Problem) }

// Validate checks an answer's content against the form. The error of a
// field of the form is a *FieldError.
func (f Form) Validate(content json.RawMessage) error {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(content, &values); err != nil || values == nil {
		return errors.New("content must be an object with one value per form field")
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		x := f.Field(k)
		if x == nil {
			return fmt.Errorf("field %q is not in the form; its fields are %s", k, strings.Join(f.names(), ", "))
		}
		if err := x.check(values[k]); err != nil {
			return &FieldError{k, err.Error()}
		}
	}
	for _, r := range f.Required {
		if _, ok := values[r]; !ok {
			return &FieldError{r, "give a value"}
		}
	}
	return nil
}

// Position is the named field's position, -1 for none.
func (f Form) Position(name string) int {
	return slices.IndexFunc(f.Fields, func(x Field) bool { return x.Name == name })
}

func (f Form) names() []string {
	out := make([]string, len(f.Fields))
	for i, x := range f.Fields {
		out[i] = x.Name
	}
	return out
}

// token is the kind of a JSON value by its first byte: json.Unmarshal
// takes null into any destination without an error, so the kind is
// checked first.
func token(raw json.RawMessage) byte {
	b := bytes.TrimSpace(raw)
	switch {
	case len(b) == 0:
		return 0
	case b[0] == '-' || (b[0] >= '0' && b[0] <= '9'):
		return '0'
	}
	return b[0]
}

func (x Field) check(raw json.RawMessage) error {
	switch x.Type {
	case "string":
		var s string
		if token(raw) != '"' || json.Unmarshal(raw, &s) != nil {
			return errors.New("give a string")
		}
		return x.checkString(s)
	case "number", "integer":
		n, ok := exactNumber(raw)
		if !ok {
			return fmt.Errorf("give a %s", number(x.Type))
		}
		if x.Type == "integer" && !n.value.IsInt() {
			return errors.New("give a whole number")
		}
		if x.Minimum != nil && n.value.Cmp(x.Minimum.value) < 0 {
			return fmt.Errorf("give at least %s", x.Minimum.Text)
		}
		if x.Maximum != nil && n.value.Cmp(x.Maximum.value) > 0 {
			return fmt.Errorf("give at most %s", x.Maximum.Text)
		}
	case "boolean":
		var b bool
		if (token(raw) != 't' && token(raw) != 'f') || json.Unmarshal(raw, &b) != nil {
			return errors.New("give true or false")
		}
	case "array":
		var items []json.RawMessage
		if token(raw) != '[' || json.Unmarshal(raw, &items) != nil {
			return errors.New("give a list of strings")
		}
		list := make([]string, len(items))
		for i, item := range items {
			if token(item) != '"' || json.Unmarshal(item, &list[i]) != nil {
				return errors.New("give a list of strings")
			}
		}
		if x.MinItems != nil && len(list) < *x.MinItems {
			return fmt.Errorf("give at least %d items", *x.MinItems)
		}
		if x.MaxItems != nil && len(list) > *x.MaxItems {
			return fmt.Errorf("give at most %d items", *x.MaxItems)
		}
		for _, s := range list {
			if len(x.Choices) > 0 && !x.offered(s) {
				return fmt.Errorf("%s is not a choice; give items of %s", x.show(s), x.choiceList())
			}
		}
	}
	return nil
}

func number(fieldType string) string {
	if fieldType == "integer" {
		return "whole number"
	}
	return "number"
}

// Number is a JSON number: its text, and its exact value.
type Number struct {
	Text  string
	value *big.Rat
}

// Bounds of a number's text and exponent: an exact value takes memory by both.
const maxNumber, maxExponent = 4096, 400

func exactNumber(raw json.RawMessage) (*Number, bool) {
	s := string(bytes.TrimSpace(raw))
	if len(s) > maxNumber || token(raw) != '0' || !json.Valid(raw) {
		return nil, false
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		if e, err := strconv.Atoi(s[i+1:]); err != nil || e > maxExponent || e < -maxExponent {
			return nil, false
		}
	}
	v, ok := new(big.Rat).SetString(s)
	return &Number{s, v}, ok
}

func (x Field) checkString(s string) error {
	if len(x.Choices) > 0 && !x.offered(s) {
		return fmt.Errorf("%s is not a choice; give one of %s", x.show(s), x.choiceList())
	}
	n := utf8.RuneCountInString(s)
	if x.MinLength != nil && n < *x.MinLength {
		return fmt.Errorf("give at least %d characters", *x.MinLength)
	}
	if x.MaxLength != nil && n > *x.MaxLength {
		return fmt.Errorf("give at most %d characters", *x.MaxLength)
	}
	if x.pattern != nil && !x.pattern.MatchString(s) {
		return fmt.Errorf("the value does not match the pattern %s", x.Pattern)
	}
	switch x.Format {
	case "email":
		if _, err := mail.ParseAddress(s); err != nil {
			return errors.New("give an email address")
		}
	case "uri":
		if u, err := url.Parse(s); err != nil || u.Scheme == "" {
			return errors.New("give a URI with a scheme")
		}
	case "date":
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			return errors.New("give a date as YYYY-MM-DD")
		}
	case "date-time":
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return errors.New("give a date and time as RFC 3339")
		}
	}
	return nil
}

// show quotes a given value for an error, never a secret one.
func (x Field) show(s string) string {
	if x.Secret {
		return "the value"
	}
	return fmt.Sprintf("%q", s)
}

func (x Field) offered(s string) bool {
	for _, c := range x.Choices {
		if c.Value == s {
			return true
		}
	}
	return false
}

func (x Field) choiceList() string {
	q := make([]string, len(x.Choices))
	for i, c := range x.Choices {
		q[i] = fmt.Sprintf("%q", c.Value)
	}
	return strings.Join(q, ", ")
}

// Hint says in a few words what the field accepts.
func (x Field) Hint() string {
	var out string
	switch {
	case x.Type == "array" && len(x.Choices) > 0:
		out = "a list of: " + x.choiceList()
	case x.Type == "array":
		out = "a list of strings"
	case len(x.Choices) > 0:
		out = "one of: " + x.choiceList()
	case x.Type == "boolean":
		out = "true or false"
	case x.Type == "number" || x.Type == "integer":
		out = "a " + x.Type
	default:
		out = "free text"
		if x.Format != "" && x.Format != "password" {
			out = "text, format " + x.Format
		}
	}
	if x.Secret {
		out += "; secret"
	}
	if len(x.Unchecked) > 0 {
		out += "; not checked by Cuejack: " + strings.Join(x.Unchecked, ", ")
	}
	return out
}
