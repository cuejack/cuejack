package rc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// sampleConnection is the record that the phone's test encodes too.
func sampleConnection(t *testing.T) service.PhoneConnection {
	t.Helper()
	b, err := os.ReadFile("../service/testdata/connection-values.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Sample service.PhoneConnection }
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f.Sample
}

func callOf(t *testing.T, list ...service.PhoneConnection) string {
	t.Helper()
	b, err := json.Marshal(service.PhoneConnections{Connections: list})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPhoneConnections(t *testing.T) {
	t.Parallel()
	r, ctx := newRig(t), context.Background()
	phone, key := r.device("phone")
	tablet, _ := r.device("tablet")
	sample := sampleConnection(t)
	at := func(n int64) service.PhoneConnection { c := sample; c.Start = n; return c }
	kept := func(device string) []int64 {
		t.Helper()
		l, err := r.svc.PhoneConnections(ctx, service.Owner, device)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, c := range l.Connections {
			out = append(out, c.Start)
		}
		return out
	}

	good := callOf(t, sample)
	for name, args := range map[string]string{
		"no fields":         `{"connections":[{}]}`,
		"another reason":    strings.Replace(good, "appStart", "call me at 192.0.2.7", 1),
		"another end":       strings.Replace(good, "macClosedIt", "mac.example", 1),
		"another network":   strings.Replace(good, "wifi", "home", 1),
		"another route":     strings.Replace(good, `"kind":"relay"`, `"kind":"relay.example"`, 1),
		"another outcome":   strings.Replace(good, `"won"`, `"no route to host"`, 1),
		"an unknown field":  strings.Replace(good, `"life"`, `"address":"x","life"`, 1),
		"an unknown step":   strings.Replace(good, `"tcp"`, `"host":"x","tcp"`, 1),
		"text for a number": strings.Replace(good, `"tcp":3`, `"tcp":"three"`, 1),
		"a negative number": strings.Replace(good, `"tcp":3`, `"tcp":-3`, 1),
		"a device id":       strings.Replace(good, `{"connections"`, `{"deviceId":"x","connections"`, 1),
		"a fifth route": callOf(t, func() service.PhoneConnection {
			c := sample
			c.Routes = make([]service.PhoneConnectionRoute, 5)
			return c
		}()),
		"one of two is wrong": callOf(t, at(1), at(0)),
		"no batch":            `{}`,
		"a null batch":        `{"connections":null}`,
		"an empty batch":      `{"connections":[]}`,
		"no end":              strings.Replace(good, `,"end":"macClosedIt"`, ``, 1),
		"null routes":         callOf(t, func() service.PhoneConnection { c := sample; c.Routes = nil; return c }()),
		"no steps":            strings.Replace(good, `"steps":{"proxied":false,"dns":2,"tcp":3,"tls":4,"upgrade":5},`, ``, 1),
		"a view without one":  strings.Replace(good, `"answer":9,`, ``, 1),
		"a null in the view":  strings.Replace(good, `"answer":9`, `"answer":null`, 1),
		"a null option":       strings.Replace(good, `"life":12`, `"life":null`, 1),
		"a reason twice":      strings.Replace(good, `"reason":`, `"reason":"invalid","reason":`, 1),
		"a step twice":        strings.Replace(good, `"tcp":3`, `"tcp":2,"tcp":3`, 1),
		"the batch twice":     strings.Replace(good, `{"connections"`, `{"connections":[],"connections"`, 1),
	} {
		if args == good {
			t.Fatalf("%s changes nothing", name)
		}
		phone.expect(name, "phone.connections", args, 400)
	}
	if n := r.count(`SELECT count(*) FROM phone_connections`); n != 0 {
		t.Fatalf("a refused call kept %d records", n)
	}

	// Arrival gives the order, not the phone's clock; the first of a start stays.
	phone.expect("three", "phone.connections", callOf(t, at(30), at(10), at(20)), 200)
	changed := at(10)
	changed.Life = nil
	phone.expect("one start again and one more", "phone.connections", callOf(t, changed, at(20), at(5)), 200)
	if l, err := r.svc.PhoneConnections(ctx, service.Owner, ""); err != nil || callOf(t, l.Connections[2].PhoneConnection) != callOf(t, at(10)) {
		t.Fatalf("the first record of a start did not stay: %+v %v", l, err)
	}
	tablet.expect("another device", "phone.connections", callOf(t, at(10)), 200)
	if got := fmt.Sprint(kept(r.deviceID("phone")), kept(r.deviceID("tablet")), kept("")); got != "[5 20 10 30] [10] [10 5 20 10 30]" {
		t.Fatalf("kept %s", got)
	}
	l, err := r.svc.PhoneConnections(ctx, service.Owner, r.deviceID("tablet"))
	if err != nil || l.Connections[0].Device != "tablet" || callOf(t, l.Connections[0].PhoneConnection) != callOf(t, at(10)) {
		t.Fatalf("the record came back as %+v %v", l, err)
	}
	if _, err := r.svc.PhoneConnections(ctx, service.Agent, ""); err == nil {
		t.Fatal("an agent role read the records")
	}

	// The newest are kept.
	var many []service.PhoneConnection
	for i := range int64(task.MaxPhoneConnections) {
		many = append(many, at(1000+i))
	}
	phone.expect("one half", "phone.connections", callOf(t, many[:100]...), 200)
	phone.expect("the other", "phone.connections", callOf(t, many[100:]...), 200)
	phone.expect("one more", "phone.connections", callOf(t, at(7)), 200)
	if got := kept(r.deviceID("phone")); len(got) != task.MaxPhoneConnections || got[0] != 7 || got[len(got)-1] != 1001 {
		t.Fatalf("kept %d, from %d to %d", len(got), got[0], got[len(got)-1])
	}

	// A new pairing of the key and a revocation remove a device's own.
	r.pairKey("phone-2", key)
	if got := fmt.Sprint(kept("")); got != "[10]" {
		t.Fatalf("after the new pairing: %s", got)
	}
	if _, err := r.svc.RevokeDevice(ctx, service.Owner, r.deviceID("tablet")); err != nil {
		t.Fatal(err)
	}
	if got := kept(""); len(got) != 0 {
		t.Fatalf("after the revocation: %v", got)
	}
}
