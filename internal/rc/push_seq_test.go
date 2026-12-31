package rc_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
)

func TestPushEqualNumberIsAppliedOnlyForAnExactRepeat(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	token := strings.Repeat("ab", 32)
	decode := func(body string) service.PushState {
		var out service.PushState
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	args := `{"token":"` + token + `","environment":"sandbox","seq":77}`
	first := decode(p.expect("first", "push.register", args, 200))
	repeat := decode(p.expect("exact repeat", "push.register", args, 200))
	if first != repeat || repeat.Outcome != service.PushApplied {
		t.Fatalf("an exact repeat = %+v, first %+v", repeat, first)
	}
	for _, x := range []struct{ op, args string }{
		{"push.unregister", `{"seq":77}`},
		{"push.register", `{"token":"` + strings.Repeat("cd", 32) + `","environment":"sandbox","seq":77}`},
		{"push.register", `{"token":"` + token + `","environment":"production","seq":77}`},
	} {
		out := decode(p.expect("equal number, other content", x.op, x.args, 200))
		if !out.Registered || out.Seq != 77 || out.Environment != "sandbox" {
			t.Fatalf("%s %s changed the state: %+v", x.op, x.args, out)
		}
		if out.Outcome != service.PushSuperseded {
			t.Errorf("%s %s: outcome %q, want superseded", x.op, x.args, out.Outcome)
		}
	}
	if got := r.column(`SELECT push_token||' '||push_env||' '||push_seq FROM devices WHERE name='phone'`); got != token+" sandbox 77" {
		t.Fatalf("the registration after the conflicts: %s", got)
	}
}

func TestPushNumberBoundsOnTheWire(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	p.expect("seed", "push.register", `{"token":"`+strings.Repeat("ab", 32)+`","environment":"sandbox","seq":8}`, 200)
	for _, seq := range []string{"", "null", "-1", "1.5", `"9"`, "9007199254740993", "true", "9223372036854775808"} {
		args := `{}`
		if seq != "" {
			args = `{"seq":` + seq + `}`
		}
		p.expect("unregister with seq "+seq, "push.unregister", args, 400)
		args = `{"token":"` + strings.Repeat("cd", 32) + `","environment":"production"`
		if seq != "" {
			args += `,"seq":` + seq
		}
		p.expect("register with seq "+seq, "push.register", args+`}`, 400)
		if got := r.column(`SELECT push_seq||':'||push_env FROM devices WHERE name='phone'`); got != "8:sandbox" {
			t.Fatalf("seq %s changed the state: %s", seq, got)
		}
	}
}
