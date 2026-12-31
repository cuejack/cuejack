package rc_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
)

func TestChannelActivity(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	phone, _ := r.device("phone")
	tablet, _ := r.device("tablet")
	token, next := strings.Repeat("ab", 32), strings.Repeat("cd", 50)
	state := func(body string) service.PushState {
		t.Helper()
		var s service.PushState
		if err := json.Unmarshal([]byte(body), &s); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if strings.Contains(body, token) || strings.Contains(body, next) || strings.Contains(strings.ToLower(body), "token") {
			t.Fatalf("an answer carries the token: %s", body)
		}
		return s
	}
	reg := func(activity, tok string, seq string) string {
		return `{"activity":"` + activity + `","token":"` + tok + `","environment":"production","seq":` + seq + `}`
	}
	if s := state(phone.expect("state before", "push.state", ``, 200)); s.Activity.Active || s.Activity.Activity != "" || s.Activity.Content != nil {
		t.Fatalf("before = %+v", s.Activity)
	}
	for name, args := range map[string]string{
		"no activity":      `{"token":"` + token + `","environment":"production","seq":1}`,
		"a long activity":  reg(strings.Repeat("a", 65), token, "1"),
		"an activity form": reg("a b", token, "1"),
		"no token":         `{"activity":"act-1","environment":"production","seq":1}`,
		"a short token":    reg("act-1", "abcd", "1"),
		"no environment":   `{"activity":"act-1","token":"` + token + `","seq":1}`,
		"no seq":           `{"activity":"act-1","token":"` + token + `","environment":"production"}`,
		"a seq too big":    reg("act-1", token, "9007199254740993"),
		"a device id":      `{"activity":"act-1","token":"` + token + `","environment":"production","seq":1,"deviceId":"x"}`,
	} {
		phone.expect(name, "push.activity", args, 400)
	}
	for name, args := range map[string]string{"no activity": `{"seq":1}`, "no seq": `{"activity":"act-1"}`, "no args": ``, "a device id": `{"activity":"act-1","seq":1,"deviceId":"x"}`} {
		phone.expect("end: "+name, "push.activityEnd", args, 400)
	}
	if n := r.count(`SELECT count(*) FROM devices WHERE activity_id IS NOT NULL OR push_seq<>0`); n != 0 {
		t.Fatalf("a refused write changed %d devices", n)
	}

	first := state(phone.expect("register", "push.activity", reg("act-1", strings.ToUpper(token), "10"), 200))
	if a := first.Activity; !a.Active || a.Activity != "act-1" || a.StartedAt == "" || a.Until == "" || first.Seq != 10 || first.Outcome != service.PushApplied || first.Registered {
		t.Fatalf("register = %+v", first)
	}
	if got := r.column(`SELECT group_concat(name||'='||activity_token||'='||activity_env) FROM devices WHERE activity_token IS NOT NULL`); got != "phone="+token+"=production" {
		t.Fatalf("tokens: %s", got)
	}
	// An exact repeat returns the recorded result; another write at that
	// number, and an older one, change nothing and say so.
	if again := state(phone.expect("repeat", "push.activity", reg("act-1", token, "10"), 200)); again != first {
		t.Fatalf("a repeat = %+v, first %+v", again, first)
	}
	superseded := first
	superseded.Outcome = service.PushSuperseded
	for name, call := range map[string][2]string{
		"another token at the held number":    {"push.activity", reg("act-1", next, "10")},
		"another activity at the held number": {"push.activity", reg("act-2", token, "10")},
		"an end at the held number":           {"push.activityEnd", `{"activity":"act-1","seq":10}`},
		"an older end":                        {"push.activityEnd", `{"activity":"act-1","seq":9}`},
		// One number for the device: the alert token's write at or below
		// it is late too.
		"an alert registration at the held number": {"push.register", `{"token":"` + next + `","environment":"production","seq":10}`},
	} {
		if s := state(phone.expect(name, call[0], call[1], 200)); s != superseded {
			t.Fatalf("%s = %+v, want %+v", name, s, superseded)
		}
	}
	// A new token of the same activity keeps its start; the alert token's
	// writes leave the activity as it is.
	rotated := state(phone.expect("a new token", "push.activity", reg("act-1", next, "11"), 200))
	if rotated.Activity != first.Activity || rotated.Seq != 11 || rotated.Outcome != service.PushApplied {
		t.Fatalf("a new token = %+v", rotated)
	}
	alert := state(phone.expect("an alert registration", "push.register", `{"token":"`+token+`","environment":"production","seq":12}`, 200))
	if !alert.Registered || alert.Activity != first.Activity || alert.Outcome != service.PushApplied {
		t.Fatalf("an alert registration = %+v", alert)
	}
	if s := state(phone.expect("unregister", "push.unregister", `{"seq":13}`, 200)); s.Registered || s.Activity != first.Activity {
		t.Fatalf("an unregister changed the activity: %+v", s)
	}
	// The end of an earlier activity that the phone reports late takes
	// the number and leaves the current activity: it is applied, because
	// the Mac holds no token of that activity.
	if s := state(phone.expect("a late end of an old activity", "push.activityEnd", `{"activity":"act-0","seq":14}`, 200)); s.Activity != first.Activity || s.Seq != 14 || s.Outcome != service.PushApplied {
		t.Fatalf("a late end = %+v", s)
	}
	// Another device's writes are its own.
	if s := state(tablet.expect("another device", "push.activityEnd", `{"activity":"act-1","seq":500}`, 200)); s.Activity.Active || s.Seq != 500 {
		t.Fatalf("tablet = %+v", s)
	}
	// A token that the Mac or Apple ended: the activity is known and not
	// active, and a repeat of its registration restores nothing.
	if ok, err := r.st.EndActivityToken(context.Background(), r.deviceID("phone"), redact.NewSecret(next)); err != nil || !ok {
		t.Fatal("the token's end:", ok, err)
	}
	if s := state(phone.expect("the repeat after the token's end", "push.activity", reg("act-1", next, "11"), 200)); s.Activity.Active || s.Activity.Activity != "act-1" || s.Activity.StartedAt != first.Activity.StartedAt || s.Outcome != service.PushSuperseded {
		t.Fatalf("a repeat after the token's end = %+v", s)
	}
	gone := state(phone.expect("end", "push.activityEnd", `{"activity":"act-1","seq":15}`, 200))
	if gone.Activity != (service.PushActivity{}) || gone.Seq != 15 || gone.Outcome != service.PushApplied {
		t.Fatalf("end = %+v", gone)
	}
	if s := state(phone.expect("a registration that arrives after the end", "push.activity", reg("act-1", token, "12"), 200)); s.Activity.Active || s.Outcome != service.PushSuperseded {
		t.Fatalf("a late registration = %+v", s)
	}
	if n := r.count(`SELECT count(*) FROM devices WHERE activity_token IS NOT NULL OR activity_env IS NOT NULL OR activity_id IS NOT NULL OR activity_at IS NOT NULL`); n != 0 {
		t.Fatalf("%d devices keep activity fields", n)
	}
}
