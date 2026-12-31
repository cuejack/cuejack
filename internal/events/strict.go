package events

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// Unambiguous checks that raw is exactly one JSON document in which no
// object has a key twice. A decoder keeps only one of two equal keys, so a
// request that names its params, its cursor, its handle or any other
// member twice could change state on a value its sender did not mean: it
// is refused before anything reads it. The modern server runs it on the
// whole frame of every events method; Object runs it on the params.
func Unambiguous(raw json.RawMessage) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	// keys holds, for each open object, the keys seen; expectKey says the
	// next string token in that object is a key.
	type object struct {
		keys      map[string]bool
		expectKey bool
	}
	var stack []*object
	var depth int
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) && depth == 0 {
			break
		}
		if err != nil {
			return errors.New("the request must be one JSON document")
		}
		var top *object
		if len(stack) > 0 && stack[len(stack)-1] != nil {
			top = stack[len(stack)-1]
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{':
				if top != nil {
					top.expectKey = true
				}
				stack = append(stack, &object{keys: map[string]bool{}, expectKey: true})
				depth++
				continue
			case '[':
				if top != nil {
					top.expectKey = true
				}
				stack = append(stack, nil)
				depth++
				continue
			case '}', ']':
				stack = stack[:len(stack)-1]
				depth--
				if depth == 0 && d.More() {
					return errors.New("the request must be one JSON document")
				}
				continue
			}
		case string:
			if top != nil && top.expectKey {
				if top.keys[t] {
					return errors.New("the request names " + strconv.Quote(t) + " twice")
				}
				top.keys[t] = true
				top.expectKey = false
				continue
			}
		}
		if top != nil {
			top.expectKey = true
		}
		if depth == 0 && d.More() {
			return errors.New("the request must be one JSON document")
		}
	}
	return nil
}

// Object reads raw as one unambiguous JSON object, member by member under
// the exact name sent. A struct decoder matches names without case, so
// "Cursor" would set cursor; here it stays its own member, which a caller
// that knows only "cursor" refuses or ignores as unknown.
func Object(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if err := Unambiguous(raw); err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, errors.New("params must be an object")
	}
	return m, nil
}
