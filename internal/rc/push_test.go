package rc_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/redact"
	"github.com/cuejack/cuejack/internal/service"
)

func TestChannelPush(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	phone, _ := r.device("phone")
	tablet, _ := r.device("tablet")
	token, next := strings.Repeat("ab", 32), strings.Repeat("cd", 50)
	// Every answer names this Mac as its payloads do (cj.machine).
	machine := r.column(`SELECT machine_id FROM federation WHERE id=1`)
	state := func(body string) service.PushState {
		t.Helper()
		var s service.PushState
		if err := json.Unmarshal([]byte(body), &s); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if strings.Contains(body, token) || strings.Contains(body, next) || strings.Contains(strings.ToLower(body), "token") {
			t.Fatalf("an answer carries the token: %s", body)
		}
		if machine == "" || s.Machine != machine {
			t.Fatalf("an answer names the machine %q, the ledger %q", s.Machine, machine)
		}
		return s
	}
	// This rig runs no push worker: the sender is off.
	if s := state(phone.expect("state before", "push.state", ``, 200)); s.Registered || s.Sender != service.PushOff {
		t.Fatalf("before = %+v", s)
	}
	for name, args := range map[string]string{
		"no token":       `{"environment":"production","seq":1}`,
		"a short token":  `{"token":"abcd","environment":"production","seq":1}`,
		"not hex":        `{"token":"` + strings.Repeat("zz", 32) + `","environment":"production","seq":1}`,
		"no environment": `{"token":"` + token + `","seq":1}`,
		"an environment": `{"token":"` + token + `","environment":"staging","seq":1}`,
		"a device id":    `{"token":"` + token + `","environment":"production","seq":1,"deviceId":"` + r.deviceID("tablet") + `"}`,
		// The number is required, a whole number from 0 to 2^53.
		"no seq":         `{"token":"` + token + `","environment":"production"}`,
		"a null seq":     `{"token":"` + token + `","environment":"production","seq":null}`,
		"a negative seq": `{"token":"` + token + `","environment":"production","seq":-1}`,
		"a seq too big":  `{"token":"` + token + `","environment":"production","seq":9007199254740993}`,
		"a fraction":     `{"token":"` + token + `","environment":"production","seq":1.5}`,
		"a text seq":     `{"token":"` + token + `","environment":"production","seq":"1"}`,
	} {
		phone.expect(name, "push.register", args, 400)
	}
	for name, args := range map[string]string{"no seq": `{}`, "no args": ``, "a null seq": `{"seq":null}`, "a negative seq": `{"seq":-1}`,
		"a text seq": `{"seq":"2"}`, "a device id": `{"seq":2,"deviceId":"x"}`} {
		phone.expect("unregister: "+name, "push.unregister", args, 400)
	}
	if n := r.count(`SELECT count(*) FROM devices WHERE push_token IS NOT NULL OR push_seq<>0`); n != 0 {
		t.Fatalf("a refused write changed %d devices", n)
	}
	first := state(phone.expect("register", "push.register", `{"token":"`+strings.ToUpper(token)+`","environment":"sandbox","seq":10}`, 200))
	if !first.Registered || first.Environment != "sandbox" || first.RegisteredAt == "" || first.LastSentAt != "" || first.Seq != 10 || first.Outcome != service.PushApplied {
		t.Fatalf("register = %+v", first)
	}
	// The token is the phone's alone, in lower case.
	if got := r.column(`SELECT group_concat(name||'='||push_token) FROM devices WHERE push_token IS NOT NULL`); got != "phone="+token {
		t.Fatalf("tokens: %s", got)
	}
	// An exact repeat returns the recorded result.
	if again := state(phone.expect("repeat", "push.register", `{"token":"`+token+`","environment":"sandbox","seq":10}`, 200)); again != first {
		t.Fatalf("a repeat = %+v, first %+v", again, first)
	}
	read := first
	read.Outcome = ""
	if s := state(phone.expect("state", "push.state", `{}`, 200)); s != read {
		t.Fatalf("state = %+v", s)
	}
	// Writes that arrive late change nothing and say so, with
	// the state that holds: an older unregister, an older registration.
	superseded := first
	superseded.Outcome = service.PushSuperseded
	if s := state(phone.expect("an older unregister", "push.unregister", `{"seq":9}`, 200)); s != superseded {
		t.Fatalf("an older unregister = %+v", s)
	}
	if s := state(phone.expect("an older registration", "push.register", `{"token":"`+next+`","environment":"production","seq":3}`, 200)); s != superseded {
		t.Fatalf("an older registration = %+v", s)
	}
	// An equal number is applied only for an exact repeat. Another write
	// at that number changes nothing and says superseded: an unregister,
	// another token, another environment.
	for name, call := range map[string][2]string{
		"an unregister at the held number":   {"push.unregister", `{"seq":10}`},
		"another token at the held number":   {"push.register", `{"token":"` + next + `","environment":"sandbox","seq":10}`},
		"another environment at that number": {"push.register", `{"token":"` + token + `","environment":"production","seq":10}`},
	} {
		if s := state(phone.expect(name, call[0], call[1], 200)); s != superseded {
			t.Fatalf("%s = %+v, want %+v", name, s, superseded)
		}
	}
	if again := state(phone.expect("the repeat after them", "push.register", `{"token":"`+token+`","environment":"sandbox","seq":10}`, 200)); again != first {
		t.Fatalf("a repeat after the conflicts = %+v", again)
	}
	replaced := state(phone.expect("a new token", "push.register", `{"token":"`+next+`","environment":"production","seq":11}`, 200))
	if !replaced.Registered || replaced.Environment != "production" || replaced.RegisteredAt == first.RegisteredAt || replaced.Seq != 11 || replaced.Outcome != service.PushApplied {
		t.Fatalf("a new token = %+v", replaced)
	}
	// Another device's unregister and state are its own, and so is its number.
	if s := state(tablet.expect("another device", "push.unregister", `{"seq":500}`, 200)); s.Registered || s.Seq != 500 || s.Outcome != service.PushApplied {
		t.Fatalf("tablet = %+v", s)
	}
	if got := r.column(`SELECT push_token||' '||push_seq FROM devices WHERE name='phone'`); got != next+" 11" {
		t.Fatalf("another device's unregister changed the phone: %s", got)
	}
	phone.expect("state with a field", "push.state", `{"deviceId":"x"}`, 400)
	// Forget: an unregister with a greater number, then the registration
	// that was still on its way with a smaller one. The token stays gone.
	gone := state(phone.expect("unregister", "push.unregister", `{"seq":13}`, 200))
	if gone.Registered || gone.Environment != "" || gone.RegisteredAt != "" || gone.Seq != 13 || gone.Outcome != service.PushApplied {
		t.Fatalf("unregister = %+v", gone)
	}
	late := state(phone.expect("a registration that arrives after it", "push.register", `{"token":"`+token+`","environment":"sandbox","seq":12}`, 200))
	if late.Registered || late.Seq != 13 || late.Outcome != service.PushSuperseded {
		t.Fatalf("a late registration = %+v", late)
	}
	if again := state(phone.expect("unregister again", "push.unregister", `{"seq":13}`, 200)); again != gone {
		t.Fatalf("a second unregister = %+v", again)
	}
	// A registration at the number of the held unregister is no repeat.
	if s := state(phone.expect("a registration at the unregister's number", "push.register", `{"token":"`+token+`","environment":"sandbox","seq":13}`, 200)); s.Registered || s.Outcome != service.PushSuperseded {
		t.Fatalf("a registration at the unregister's number = %+v", s)
	}
	// A token that Apple ended is not restored by a repeat of its
	// registration: the answer is the state that holds.
	held := state(phone.expect("a new registration", "push.register", `{"token":"`+token+`","environment":"sandbox","seq":14}`, 200))
	if !held.Registered || held.Outcome != service.PushApplied {
		t.Fatalf("a new registration = %+v", held)
	}
	if ok, err := r.st.EndPushToken(context.Background(), r.deviceID("phone"), redact.NewSecret(token)); err != nil || !ok {
		t.Fatal("Apple's end of the token:", ok, err)
	}
	if s := state(phone.expect("the repeat after Apple's end", "push.register", `{"token":"`+token+`","environment":"sandbox","seq":14}`, 200)); s.Registered || s.Seq != 14 || s.Outcome != service.PushSuperseded {
		t.Fatalf("a repeat after Apple's end = %+v", s)
	}
	if n := r.count(`SELECT count(*) FROM devices WHERE name='phone' AND (push_token IS NOT NULL OR push_env IS NOT NULL OR push_at IS NOT NULL)`); n != 0 {
		t.Fatalf("%d devices keep push fields", n)
	}
}
