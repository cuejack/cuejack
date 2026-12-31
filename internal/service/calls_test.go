package service

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

func TestCallSessionsAreBounded(t *testing.T) {
	s := &Service{}
	name := func(call, session string) error {
		_, err := s.NameCall(context.Background(), Agent, CallSessionRequest{Call: call, Session: session})
		return err
	}
	for i := range maxCallSessions + 1 {
		if err := name(strconv.Itoa(i), "claude:s1"); err != nil {
			t.Fatal(err)
		}
	}
	take := func(call, session string, named bool) {
		t.Helper()
		if got, ok := s.TakeCallSession(call); got != session || ok != named {
			t.Fatalf("%s = %q %v", call, got, ok)
		}
	}
	take("0", "", false) // the oldest went
	if len(s.calls.of) != maxCallSessions {
		t.Fatalf("kept %d", len(s.calls.of))
	}
	// The hook may name a call again. The call that takes the pair ends it.
	if err := name("1", "claude:s1"); err != nil {
		t.Fatal(err)
	}
	take("1", "claude:s1", true)
	take("1", "", false)
	// A second session voids the pair, and it stays void.
	if err := name("2", "claude:s2"); err == nil {
		t.Fatal("another session named the call")
	}
	take("2", "", true)
	if err := name("2", "claude:s1"); err == nil {
		t.Fatal("a void pair was named again")
	}
	take("2", "", true)
	if len(s.calls.of) != len(s.calls.order) {
		t.Fatalf("%d pairs, %d in order", len(s.calls.of), len(s.calls.order))
	}
	if name("", "claude:s1") == nil || name("x", "") == nil || name("x", "claude:") == nil || name("x", "s1") == nil {
		t.Fatal("an empty id was kept")
	}
}

// The request names each member once, by its exact name.
func TestCallSessionRequestIsExact(t *testing.T) {
	for body, good := range map[string]bool{
		`{"call":"a","session":"claude:s1"}`:                       true,
		`{"call":"a","session":"claude:s1","session":"claude:s2"}`: false,
		`{"call":"a","session":"claude:s1","Session":"claude:s2"}`: false,
		`{"call":"a","call":"b","session":"claude:s1"}`:            false,
		`{"call":"a","Session":"claude:s1"}`:                       false,
		`{"call":1,"session":"claude:s1"}`:                         false,
		`{"call":"a","session":"claude:s1","other":1}`:             false,
	} {
		var in CallSessionRequest
		if err := DecodeStrict(strings.NewReader(body), &in); (err == nil) != good {
			t.Errorf("%s: %v", body, err)
		}
	}
}
