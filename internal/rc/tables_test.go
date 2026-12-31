package rc_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/relay/devrelay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
)

// startTables runs a Tables runtime for svc until the test ends.
func startTables(t *testing.T, svc *service.Service, st *task.Store) {
	rt := table.New(table.Options{Store: st, StateDir: t.TempDir()})
	svc.SetTables(rt)
	ctx, cancel := context.WithCancel(context.Background())
	wait := rt.Start(ctx)
	t.Cleanup(func() { cancel(); wait() })
}

// tablesView is the tables of a status view.
type tablesView struct {
	Tables           []table.View `json:"tables"`
	TablePerson      string       `json:"tablePerson"`
	TableFingerprint string       `json:"tableFingerprint"`
}

func readTables(t *testing.T, p *peer) tablesView {
	t.Helper()
	var v tablesView
	if err := json.Unmarshal([]byte(p.expect("status", "status.read", `{}`, 200)), &v); err != nil || v.Tables == nil {
		t.Fatalf("status tables %+v %v", v, err)
	}
	return v
}

func decode[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(body, err)
	}
	return v
}

func waitTables(t *testing.T, what string, p *peer, ok func(tablesView) bool) tablesView {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		v := readTables(t, p)
		if ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: %+v", what, v)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Two Macs of two owners and a local relay.
func TestTableCallsAcrossOwners(t *testing.T) {
	srv := httptest.NewServer(&devrelay.Server{})
	defer srv.Close()
	// The relay setting's default is the local relay.
	o := rigOptions{tables: true, defaultRelay: "ws" + strings.TrimPrefix(srv.URL, "http")}
	host, player := newRigWith(t, o), newRigWith(t, o)
	hp, _ := host.device("host phone")
	pp, _ := player.device("player phone")

	// Without a table the view has an empty list and no fingerprint.
	if v := readTables(t, hp); len(v.Tables) != 0 || v.TableFingerprint != "" {
		t.Fatalf("no tables: %+v", v)
	}
	created := decode[table.View](t, hp.expect("create", "table.create", `{"name":"pair","as":"Robin","expiresSeconds":7200}`, 200))
	if created.Role != "host" || created.ExpiresAt == "" {
		t.Fatalf("create %+v", created)
	}
	inv := decode[table.Invitation](t, hp.expect("invite", "table.invite", `{"id":"`+created.ID+`"}`, 200))
	if !strings.HasPrefix(inv.Code, table.CodePrefix) || inv.Reusable {
		t.Fatalf("invite %+v", inv)
	}
	hv := readTables(t, hp)
	if len(hv.Tables) != 1 || hv.Tables[0].Name != "pair" || len(hv.Tables[0].Invitations) != 1 || hv.TableFingerprint == "" {
		t.Fatalf("host tables %+v", hv)
	}

	// The preview crosses to the host and joins nothing.
	pv := decode[table.View](t, pp.expect("preview", "table.preview", `{"code":"`+inv.Code+`"}`, 200))
	if pv.Name != "pair" || pv.Host.Name != "Robin" || pv.Host.Fingerprint != hv.TableFingerprint {
		t.Fatalf("preview %+v", pv)
	}
	if v := readTables(t, pp); len(v.Tables) != 0 {
		t.Fatalf("a preview joined: %+v", v)
	}
	pp.expect("join", "table.join", `{"code":"`+inv.Code+`","as":"Alice"}`, 200)
	// The one-time code is spent.
	pp.expect("join again", "table.join", `{"code":"`+inv.Code+`","as":"Alice"}`, 409)
	waitTables(t, "the host sees Alice connected", hp, func(v tablesView) bool {
		return len(v.Tables) == 1 && len(v.Tables[0].Players) == 1 && v.Tables[0].Players[0].Connected && len(v.Tables[0].Invitations) == 0
	})
	waitTables(t, "the player's view has the table", pp, func(v tablesView) bool {
		return len(v.Tables) == 1 && v.Tables[0].Role == "player" && v.Tables[0].Link != nil && v.Tables[0].Link.Connected
	})

	// Seats: the owner's own sessions, at either end.
	a, err := host.st.RegisterAgent(context.Background(), task.AgentRegistration{Harness: "claude", Surface: "cli", NativeKey: "s1", Cwd: "/tmp/s1", Repository: "/tmp/s1"})
	if err != nil {
		t.Fatal(err)
	}
	seated := decode[table.View](t, hp.expect("seat", "table.seat", `{"id":"`+created.ID+`","agent":"`+a.Handle+`"}`, 200))
	if len(seated.Seats) != 1 || seated.Seats[0].Handle != a.Handle || !seated.Seats[0].You {
		t.Fatalf("seat %+v", seated)
	}
	waitTables(t, "the player sees the host's seat", pp, func(v tablesView) bool {
		return len(v.Tables) == 1 && len(v.Tables[0].Seats) == 1 && v.Tables[0].Seats[0].Person == "Robin"
	})
	hp.expect("unseat", "table.unseat", `{"id":"`+created.ID+`","agent":"`+a.Handle+`"}`, 200)
	hp.expect("unseat again", "table.unseat", `{"id":"`+created.ID+`","agent":"`+a.Handle+`"}`, 404)
	hp.expect("seat no one", "table.seat", `{"id":"`+created.ID+`","agent":"nobody"}`, 404)

	// Kick: the player's copy goes.
	hp.expect("kick", "table.kick", `{"id":"`+created.ID+`","player":"Alice"}`, 200)
	waitTables(t, "the kicked player has no table", pp, func(v tablesView) bool { return len(v.Tables) == 0 })

	// Leave a second table; then close both on the host.
	two := decode[table.View](t, hp.expect("create two", "table.create", `{"name":"two","as":"Robin"}`, 200))
	inv2 := decode[table.Invitation](t, hp.expect("invite two", "table.invite", `{"id":"`+two.ID+`","reusable":true}`, 200))
	if !inv2.Reusable {
		t.Fatalf("reusable invite %+v", inv2)
	}
	// A reusable code is not spent by a join: it admits the player again
	// after a leave.
	for _, round := range []string{"first", "second"} {
		pp.expect("join two, "+round, "table.join", `{"code":"`+inv2.Code+`","as":"Alice"}`, 200)
		left := decode[table.LeaveResult](t, pp.expect("leave, "+round, "table.leave", `{"id":"`+two.ID+`"}`, 200))
		if !left.Told {
			t.Fatalf("leave %+v", left)
		}
	}
	pp.expect("leave a hosted table", "table.leave", `{"id":"`+two.ID+`"}`, 404)
	hp.expect("host leaves", "table.leave", `{"id":"`+two.ID+`"}`, 409)
	hp.expect("close", "table.close", `{"id":"`+created.ID+`"}`, 200)
	hp.expect("close two", "table.close", `{"id":"`+two.ID+`"}`, 200)
	if v := readTables(t, hp); len(v.Tables) != 0 {
		t.Fatalf("closed tables listed: %+v", v)
	}

	// Args are one object with the call's fields only.
	hp.expect("unknown field", "table.close", `{"id":"x","player":"y"}`, 400)
	hp.expect("unknown op", "table.list", `{}`, 404)
}
