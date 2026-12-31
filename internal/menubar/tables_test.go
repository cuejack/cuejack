package menubar

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/table"
)

func TestTableActionValidation(t *testing.T) {
	for _, raw := range []string{`{"action":"table-create","text":"像素工坊","seconds":0}`, `{"action":"table-join","text":"cjt2.abc"}`,
		`{"action":"table-invite","id":"tbl_a"}`, `{"action":"table-seat","id":"tbl_a","agent":"cuejack.orch-1"}`, `{"action":"table-close","id":"tbl_a"}`,
		`{"action":"table-leave","id":"tbl_a"}`, `{"action":"invitation-done"}`} {
		if _, e := DecodeAction([]byte(raw)); e != nil {
			t.Fatalf("%s: %v", raw, e)
		}
	}
	for _, raw := range []string{`{"action":"table-create","text":"x"}`, `{"action":"table-create","text":"","seconds":0}`, `{"action":"table-create","text":"a\nb","seconds":0}`,
		`{"action":"table-create","text":"x","seconds":-1}`, `{"action":"table-join"}`, `{"action":"table-join","text":"x","id":"tbl_a"}`,
		`{"action":"table-seat","id":"tbl_a"}`, `{"action":"table-seat","id":"tbl_a","agent":"a b"}`, `{"action":"table-close","id":"../x"}`,
		`{"action":"table-invite","id":"tbl_a","agent":"x"}`, `{"action":"invitation-done","id":"tbl_a"}`} {
		if _, e := DecodeAction([]byte(raw)); e == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestTableActionsReviewFirst(t *testing.T) {
	var calls []string
	now := time.Now()
	view := func(role string) table.View {
		return table.View{ID: "tbl_a", Name: "pair", Role: role, Host: table.Person{Name: "Jun", Fingerprint: "3f9a21c0b7e45d11"},
			Players: []table.Person{{Name: "Alex"}}, ExpiresAt: now.Add(90 * time.Minute).UTC().Format(time.RFC3339Nano)}
	}
	role := "host"
	client := ownerClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/tables/tbl_a/invite":
			_ = json.NewEncoder(w).Encode(table.Invitation{Code: "cjt2.code", Table: "pair", ExpiresAt: now.Add(time.Hour).UTC().Format(time.RFC3339Nano)})
		case "/v1/tables/tbl_a/leave":
			_ = json.NewEncoder(w).Encode(table.LeaveResult{ID: "tbl_a", Name: "pair", Told: true})
		default:
			_ = json.NewEncoder(w).Encode(view(role))
		}
	})
	name := "Robin"
	c := Controller{Client: client, tablePerson: func() string { return name }}
	ui := &fakeUI{}
	do := func(raw string) {
		t.Helper()
		if err := c.Handle(context.Background(), []byte(raw), ui); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	do(`{"action":"table-join","text":"cjt2.x"}`)
	if len(calls) != 1 || calls[0] != `POST /v1/tables/preview {"code":"cjt2.x"}` || ui.confirmations != 1 {
		t.Fatalf("a refused join %v", calls)
	}
	for _, want := range []string{"Join “pair”?", "Host: Jun", "Host key: 3f9a 21c0 b7e4 5d11", "There: Alex", "Breaks up in: 1h", "You join as: Robin"} {
		if !strings.Contains(ui.body, want) {
			t.Fatalf("review lacks %q: %s", want, ui.body)
		}
	}
	do(`{"action":"table-close","id":"tbl_a"}`)
	if len(calls) != 2 || !strings.Contains(ui.body, "Close “pair” for everyone?") {
		t.Fatalf("a refused close %v %s", calls, ui.body)
	}
	ui.confirmed = true
	calls = nil
	do(`{"action":"table-join","text":"cjt2.x"}`)
	do(`{"action":"table-close","id":"tbl_a"}`)
	do(`{"action":"table-create","text":"new","seconds":3600}`)
	do(`{"action":"table-seat","id":"tbl_a","agent":"orch"}`)
	want := []string{`POST /v1/tables/preview {"code":"cjt2.x"}`, `POST /v1/tables/join {"code":"cjt2.x","as":"Robin"}`, `GET /v1/tables/tbl_a `,
		`POST /v1/tables/tbl_a/close {}`, `POST /v1/tables {"name":"new","as":"Robin","expiresSeconds":3600}`, `POST /v1/tables/tbl_a/seats {"agent":"orch"}`}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls\n%s", strings.Join(calls, "\n"))
	}
	// Leave is a player's; on a hosted table it refuses before it asks.
	if err := c.Handle(context.Background(), []byte(`{"action":"table-leave","id":"tbl_a"}`), ui); err == nil {
		t.Fatal("left a hosted table")
	}
	role = "player"
	do(`{"action":"table-leave","id":"tbl_a"}`)
	if !strings.HasSuffix(calls[len(calls)-1], "/leave {}") || !strings.Contains(ui.body, "Leave “pair”?") {
		t.Fatalf("leave %v %s", calls, ui.body)
	}
	do(`{"action":"table-invite","id":"tbl_a"}`)
	if v := c.Model.Invitation; v == nil || v.Code != "cjt2.code" || len(v.QR) == 0 || c.liveInvitation(now) == nil {
		t.Fatalf("invitation %+v", c.Model.Invitation)
	}
	if c.liveInvitation(now.Add(2*time.Hour)) != nil {
		t.Fatal("an expired invitation is shown")
	}
	do(`{"action":"invitation-done"}`)
	if c.Model.Invitation != nil {
		t.Fatal("done keeps the invitation")
	}
	// Without a name the menu bar points to the CLI and writes nothing.
	name, calls = "", nil
	if err := c.Handle(context.Background(), []byte(`{"action":"table-create","text":"x","seconds":0}`), ui); err == nil || len(calls) != 0 {
		t.Fatalf("create without a name: %v %v", err, calls)
	}
}

func TestGroupFingerprint(t *testing.T) {
	if g := groupFingerprint("3f9a21c0b7e45d11"); g != "3f9a 21c0 b7e4 5d11" {
		t.Fatal(g)
	}
}
