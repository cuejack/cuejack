package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// ErrNoProfile and ErrProfileExists refuse an entry change that names a
// profile the file does not have, or creates one it has.
var (
	ErrNoProfile     = errors.New("no such profile")
	ErrProfileExists = errors.New("the profile exists")
	ErrNoProvider    = errors.New("no such providers entry")
)

// EntryChange is one change to an entry of a profiles file: a profile by
// name, or a providers entry by provider. Set gives keys their JSON values
// and Unset removes keys; the other keys stay as written.
type EntryChange struct {
	Name           string
	Create, Remove bool
	Set            map[string]json.RawMessage
	Unset          []string
}

// ChangeProfile returns the profiles file old (nil: none) with the profile
// change c applied. Every other key, entry and profile stays as written;
// the JSON is indented again. It does not load the result: UpdateProfiles
// does.
func ChangeProfile(old []byte, c EntryChange) ([]byte, error) {
	return changeFile(old, func(file map[string]json.RawMessage) error {
		var list []map[string]json.RawMessage
		if raw, ok := file["profiles"]; ok && string(raw) != "null" {
			if err := json.Unmarshal(raw, &list); err != nil {
				return fmt.Errorf("profiles: %w", err)
			}
		}
		for _, p := range list {
			if err := canonical(p, profileKeys, "a profile"); err != nil {
				return err
			}
		}
		i := slices.IndexFunc(list, func(p map[string]json.RawMessage) bool {
			var name string
			_ = json.Unmarshal(p["name"], &name)
			return name == c.Name
		})
		var entry map[string]json.RawMessage
		if i >= 0 {
			entry = list[i]
		}
		switch {
		case c.Create && i >= 0:
			return fmt.Errorf("profile %s: %w", c.Name, ErrProfileExists)
		case !c.Create && i < 0:
			return fmt.Errorf("profile %s: %w", c.Name, ErrNoProfile)
		case c.Remove:
			list = slices.Delete(list, i, i+1)
		case c.Create:
			name, _ := json.Marshal(c.Name)
			entry = map[string]json.RawMessage{"name": name}
			list = append(list, entry)
		}
		if !c.Remove {
			c.apply(entry)
		}
		raw, err := json.Marshal(list)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			raw = []byte("[]")
		}
		file["profiles"] = raw
		return nil
	})
}

// ChangeProvider returns the profiles file old with the change c applied
// to the providers entry c.Name, as ChangeProfile does for a profile. A
// change of an entry the file lacks creates it.
func ChangeProvider(old []byte, c EntryChange) ([]byte, error) {
	return changeFile(old, func(file map[string]json.RawMessage) error {
		providers := map[string]map[string]json.RawMessage{}
		if raw, ok := file["providers"]; ok && string(raw) != "null" {
			if err := json.Unmarshal(raw, &providers); err != nil {
				return fmt.Errorf("providers: %w", err)
			}
			if providers == nil {
				providers = map[string]map[string]json.RawMessage{}
			}
		}
		for name, entry := range providers {
			if err := canonical(entry, providerKeys, "providers."+name); err != nil {
				return err
			}
		}
		entry, ok := providers[c.Name]
		switch {
		case c.Remove && !ok:
			return fmt.Errorf("provider %s: %w", c.Name, ErrNoProvider)
		case c.Remove:
			delete(providers, c.Name)
		default:
			if entry == nil {
				entry = map[string]json.RawMessage{}
				providers[c.Name] = entry
			}
			c.apply(entry)
		}
		raw, err := json.Marshal(providers)
		if err != nil {
			return err
		}
		file["providers"] = raw
		return nil
	})
}

func (c EntryChange) apply(entry map[string]json.RawMessage) {
	for _, k := range c.Unset {
		delete(entry, k)
	}
	for k, v := range c.Set {
		entry[k] = v
	}
}

// changeFile decodes the file's root object, edits it and indents it
// again. A file that is not a JSON object is refused: nothing is written.
func changeFile(old []byte, edit func(map[string]json.RawMessage) error) ([]byte, error) {
	file := map[string]json.RawMessage{}
	if old != nil {
		if err := json.Unmarshal(old, &file); err != nil {
			return nil, fmt.Errorf("the profiles file is not valid JSON, so it stays as it is: %w", err)
		}
		if file == nil {
			return nil, errors.New("the profiles file holds null, not a JSON object, so it stays as it is")
		}
	}
	if err := canonical(file, []string{"providers", "profiles"}, "the file's root"); err != nil {
		return nil, err
	}
	if err := edit(file); err != nil {
		return nil, err
	}
	out, err := json.MarshalIndent(file, "", "  ")
	return append(out, '\n'), err
}

// The keys of a profile and of a providers entry as the file spells them:
// their JSON names.
var (
	profileKeys  = jsonKeys(reflect.TypeOf(fileProfile{}))
	providerKeys = jsonKeys(reflect.TypeOf(Provider{}))
)

func jsonKeys(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}

// canonical refuses an object with a known key in another spelling. The
// loader matches keys in any case, but an edit matches them exactly: it would
// add the key a second time, and the loader would keep one of the two.
func canonical(obj map[string]json.RawMessage, keys []string, where string) error {
	for k := range obj {
		for _, want := range keys {
			if k != want && strings.EqualFold(k, want) {
				return fmt.Errorf("%s has the key %q, which Cuejack spells %q. The file loads, but an edit cannot change it safely. Rename the key by hand, then run the command again", where, k, want)
			}
		}
	}
	return nil
}
