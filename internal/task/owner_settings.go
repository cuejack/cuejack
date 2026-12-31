package task

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// ownerField is one Settings field that is stored only in owner entries.
type ownerField struct {
	label string         // for people; %s is the entry's name
	name  *regexp.Regexp // the names of a map's entries; nil: one entry, no name
	valid func(json.RawMessage) bool
}

// ownerFields is the one list of those fields, by JSON name.
var ownerFields = map[string]ownerField{
	"profiles":              {"Enable profile %s", profileName, shape(func(bool) bool { return true })},
	"nestedDelegation":      {"Nested delegation", nil, shape(func(bool) bool { return true })},
	"keepExecutorSessions":  {"Keep executor sessions", nil, shape(func(bool) bool { return true })},
	"executorSleepAfter":    {"Put idle executors to sleep", nil, shape(func(n int) bool { return n >= 0 && n <= MaxExecutorSleepAfter })},
	"activityRetentionDays": {"Keep activity of closed work", nil, shape(func(n int) bool { return n >= 0 && n <= MaxActivityRetentionDays })},
	"defaultModes": {"Default mode for %s", profileName, shape(func(mode string) bool {
		return mode != "" && len(mode) <= 128 && !strings.ContainsFunc(mode, unicode.IsControl)
	})},
	"relayURL":       {"Relay URL", nil, shape(RelayURLValid)},
	"machineNames":   {"Name of %s", machineIDPattern, shape(DisplayNameValid)},
	"hostedLeaveOut": {"Left out of hosted %s sessions", profileName, leaveOutShape},
}

// shape is the check of a JSON value of type T, never null, that ok accepts.
func shape[T any](ok func(T) bool) func(json.RawMessage) bool {
	return func(value json.RawMessage) bool {
		var v T
		return string(value) != "null" && json.Unmarshal(value, &v) == nil && ok(v)
	}
}

// ownerKey is the field of an owner entry's key and the entry's name. known
// is whether the field is one of this version, ok whether the key has a name
// just when the field is a map.
func ownerKey(key string) (f ownerField, name string, known, ok bool) {
	field, name, named := strings.Cut(key, "/")
	f, known = ownerFields[field]
	return f, name, known, known && named == (f.name != nil)
}

// OwnerSettingLabel names the setting of an owner entry's key for people; a
// key that this version does not know is its own label.
func OwnerSettingLabel(key string) string {
	f, name, _, ok := ownerKey(key)
	if !ok {
		return key
	}
	return strings.Replace(f.label, "%s", name, 1)
}

// ownerKnown reports whether key is an Owner key of this version, and ok
// whether value (nil for a tombstone) has its shape. Only the shape is
// checked, never a local name or catalog.
func ownerKnown(key string, value json.RawMessage) (known, ok bool) {
	f, name, known, ok := ownerKey(key)
	return known, ok && (f.name == nil || f.name.MatchString(name)) && (value == nil || f.valid(value))
}

// OwnerSetting reports whether a Settings field belongs to the owner document
// rather than this Mac's local row.
func OwnerSetting(field string) bool {
	_, known := ownerFields[field]
	return known
}

// ownerValues flattens only Owner fields. Empty strings unset a key.
func ownerValues(fields map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	values := map[string]json.RawMessage{}
	for field, f := range ownerFields {
		raw, ok := fields[field]
		if !ok || string(raw) == "null" {
			continue
		}
		if f.name != nil {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, err
			}
			for key, value := range m {
				values[field+"/"+key] = value
			}
		} else {
			values[field] = raw
		}
	}
	for key, value := range values {
		if string(value) == `""` {
			values[key] = nil
		}
	}
	return values, nil
}

func ownerPatch(p SettingsPatch) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	return ownerValues(fields)
}

// localSettingsBody keeps Owner values out of the local settings row.
func localSettingsBody(s Settings) ([]byte, error) {
	body, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, err
	}
	for key := range ownerFields {
		delete(fields, key)
	}
	return json.Marshal(fields)
}

// MaxLeaveOutBytes bounds one provider's leave-out list as stored.
const MaxLeaveOutBytes = 16 << 10

// leaveOutShape is the ledger's check of a leave-out list: a JSON object
// of at most MaxLeaveOutBytes. Its members are the provider plugin's to
// check (harness.LeavesOut); the ledger keeps the list opaque.
func leaveOutShape(value json.RawMessage) bool {
	var m map[string]json.RawMessage
	return len(value) <= MaxLeaveOutBytes && string(value) != "null" && json.Unmarshal(value, &m) == nil
}

// rawOrNil is a stored JSON value, nil for "".
func rawOrNil(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	return json.RawMessage(s)
}
