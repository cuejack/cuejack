package table

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

func TestSeatCardFallbackShowsTheShownName(t *testing.T) {
	t.Parallel()
	q := newCuejack(t, &clock{at: time.Now()}, "")
	ctx := context.Background()
	unnamed, _ := session(t, q, "s1")
	named, _ := session(t, q, "s2")
	if err := q.store.SetAgentName(ctx, named, "lead", task.NameUser); err != nil {
		t.Fatal(err)
	}
	for _, live := range []bool{false, true} {
		got := q.rt.describe(ctx, []task.Seat{{Handle: unnamed}, {Handle: named}}, "owner", live)
		if len(got) != 2 || got[0].Name != (task.RecordedName{}) || got[1].Name != (task.RecordedName{Name: "lead", Source: task.NameUser}) ||
			string(shown(got[0])) != task.Nickname(unnamed) || shown(got[1]) != "lead" {
			t.Fatalf("live %v: %+v", live, got)
		}
	}
}

// The receiver decodes it and shows it: a user name as is, no name as the
// nickname, and a task name without the nickname prefix (an accepted display
// limit: no source on the wire). Older cards decode the same way.
func TestCardCarriesTheRecordedName(t *testing.T) {
	t.Parallel()
	h := "claude-impl-000048"
	for _, c := range []struct {
		name         task.RecordedName
		sender, recv string
	}{
		{task.RecordedName{Name: "Fix the flakes", Source: task.NameTask}, "Calypso · Fix the flakes", "Fix the flakes"},
		{task.RecordedName{Name: "lead", Source: task.NameUser}, "lead", "lead"},
		{task.RecordedName{}, "Calypso", "Calypso"},
	} {
		sent := seat{Handle: h, Name: cardName(c.name), Presence: PresenceIdle}
		raw, err := json.Marshal(sent.card("tbl_1"))
		if err != nil || strings.Contains(string(raw), task.Nickname(h)) || strings.Contains(string(raw), "nameSource") {
			t.Fatalf("%+v card: %s %v", c.name, raw, err)
		}
		var card AgentCard
		if err := json.Unmarshal(raw, &card); err != nil {
			t.Fatal(err)
		}
		got, ok := seatOf(card)
		if !ok || string(shown(sent)) != c.sender || string(shown(got)) != c.recv {
			t.Fatalf("%+v: sender shows %q, receiver %q (%+v)", c.name, shown(sent), shown(got), got.Name)
		}
	}
	// Older cards: the same text decodes the same way.
	for name, want := range map[string]string{"lead": "lead", h: task.Nickname(h)} {
		c := seat{Handle: h, Presence: PresenceIdle}.card("tbl_1")
		c.Name = name
		got, ok := seatOf(c)
		if !ok || string(shown(got)) != want {
			t.Fatalf("older card %q: %+v %v", name, got, ok)
		}
	}
}

// A table message carries the card name's text only. An unnamed sender and an
// ordinary user name show as expected; a real user name equal to the sender's
// own handle shows as the nickname on the other side (an accepted display
// limit), and nothing routes by that nickname: a send to it is refused, a send
// by handle goes through.
func TestTableHandleNameMessage(t *testing.T) {
	for _, kind := range []string{"unnamed", "user", "handle"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			x := seated(t, 0)
			name, want := "", task.Nickname(x.s)
			switch kind {
			case "user":
				name, want = "A human name", "A human name"
			case "handle":
				name = x.s // shows as the nickname there
			}
			if name != "" {
				if err := x.host.store.SetAgentName(ctx, x.s, name, task.NameUser); err != nil {
					t.Fatal(err)
				}
			}
			x.host.rt.seatsChanged(ctx, mustTable(t, x.host, x.id))
			eventually(t, "receiver has the card", func() bool {
				dir, _, err := x.bob.rt.tableDirectory(ctx, mustTable(t, x.bob, x.id), false)
				if err != nil {
					return false
				}
				for _, s := range dir {
					if s.Handle == x.s {
						return string(shown(s)) == want
					}
				}
				return false
			})
			if _, err := x.host.send(x.s, Qualified(x.b, x.id), "synthetic", "r3-"+kind); err != nil {
				t.Fatal(err)
			}
			ns := x.bob.inbox(t, x.bo)
			if len(ns) != 1 || ns[0].Message == nil {
				t.Fatal(ns)
			}
			m := ns[0].Message
			if got, _ := task.Shown(m.FromName, m.From); string(got) != want {
				t.Fatalf("received %+v shows %q, want %q", m.FromName, got, want)
			}
			if kind != "handle" {
				return
			}
			if _, err := x.bob.send(x.b, Qualified(task.Nickname(x.s), x.id), "to the nickname", "r3-nick"); err == nil {
				t.Fatal("a send routed by the nickname")
			}
			if _, err := x.bob.send(x.b, m.From, "reply by handle", "r3-reply"); err != nil {
				t.Fatal("a send by handle:", err)
			}
		})
	}
}
