package federation

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// A code is one whole document with every field in form.
func TestParseCode(t *testing.T) {
	c := Code{MachineID: "mch_" + strings.Repeat("a", 32), Name: "mini", Relay: "wss://relay.example", Room: strings.Repeat("d", 64),
		Key: strings.Repeat("b", 64), Secret: SecretPrefix + strings.Repeat("C", 43), Projects: []string{"/w"}, View: true}
	got, err := ParseCode(" " + c.String() + "\n")
	if err != nil || got.Relay != c.Relay || got.RoomURL() != "wss://relay.example/v1/table/"+c.Room || !got.View || !strings.HasPrefix(c.String(), "cjm2.") {
		t.Fatalf("%+v %v", got, err)
	}
	for name, text := range map[string]string{
		"prefix":   strings.TrimPrefix(c.String(), CodePrefix),
		"trailing": CodePrefix + base64.RawURLEncoding.EncodeToString([]byte(`{"m":"x"} {}`)),
		"unknown":  CodePrefix + base64.RawURLEncoding.EncodeToString([]byte(`{"zz":1}`)),
	} {
		if _, err := ParseCode(text); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	for name, change := range map[string]func(*Code){
		"relay scheme": func(c *Code) { c.Relay = "https://relay.example" },
		"relay length": func(c *Code) { c.Relay = "wss://" + strings.Repeat("h", MaxRelayURL) },
		"room":         func(c *Code) { c.Room = "abc" },
		"key":          func(c *Code) { c.Key = strings.Repeat("B", 64) },
	} {
		bad := c
		change(&bad)
		if _, err := ParseCode(bad.String()); err == nil {
			t.Errorf("%s: parsed", name)
		}
	}
	bad := c
	bad.Projects = make([]string, 17)
	if _, err := ParseCode(bad.String()); err == nil {
		t.Error("a code with 17 projects parsed")
	}
	// A pairback's code may grant no project.
	viewOnly := c
	viewOnly.Projects = nil
	if _, err := ParseCode(viewOnly.String()); err != nil {
		t.Errorf("a view-only code: %v", err)
	}
}

// Producers and ParseCode share one limit: a code that Fits parses, and
// the first one past it is refused.
func TestCodeLimit(t *testing.T) {
	c := Code{MachineID: "mch_" + strings.Repeat("a", 32), Name: "mini", Relay: "ws://127.0.0.1:1", Room: strings.Repeat("d", 64),
		Key: strings.Repeat("b", 64), Secret: SecretPrefix + strings.Repeat("C", 43), Projects: []string{""}, View: true}
	for n := 1; ; n++ {
		c.Projects[0] = "/" + strings.Repeat("p", n)
		_, err := ParseCode(c.String())
		if c.Fits() != (err == nil) {
			t.Fatalf("at %d bytes Fits says %v, ParseCode %v", len(c.String()), c.Fits(), err)
		}
		if !c.Fits() {
			return
		}
	}
}

func TestOldCodeRefused(t *testing.T) {
	old := "cjm1." + base64.RawURLEncoding.EncodeToString([]byte(`{"m":"mch_`+strings.Repeat("a", 32)+`","a":"100.64.0.1:7443"}`))
	if _, err := ParseCode(old); !errors.Is(err, ErrOldCode) || !strings.Contains(err.Error(), "Pair again") {
		t.Fatalf("cjm1.: %v", err)
	}
}

// The removed wire fields: a Send has no routine field and health has no
// ownerClock, so Decode refuses either.
func TestWireBridges(t *testing.T) {
	var s Send
	if err := Decode(strings.NewReader(`{"key":"k","messageId":"m","thread":"t","to":"a","text":"x","delivery":"queue","routine":true}`), &s); err == nil {
		t.Fatal("a send with routine was decoded")
	}
	var h Health
	if err := Decode(strings.NewReader(`{"api":"a","machineId":"m","epoch":"e","runtimeId":"r","ownerClock":true}`), &h); err == nil {
		t.Fatal("a health with ownerClock was decoded")
	}
}
