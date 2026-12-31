package rc_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestConnectionCalls(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	_, conn, err := r.svc.OpenConnection(service.ConnectionRequest{Client: "ChatGPT", ClientHost: "chatgpt.com"})
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Connections []service.Connection `json:"connections"`
	}
	if err := json.Unmarshal([]byte(p.expect("status", "status.read", `{}`, 200)), &st); err != nil || len(st.Connections) != 1 ||
		st.Connections[0].Code != conn.Code || st.Connections[0].ClientHost != "chatgpt.com" {
		t.Fatalf("status %+v %v", st, err)
	}
	p.expect("bad args", "connection.decide", `{"code":"`+conn.Code+`","approve":true,"extra":1}`, 400)
	p.expect("bad risky", "connection.decide", `{"code":"`+conn.Code+`","approve":true,"risky":"maybe"}`, 400)
	got := decode[service.Connection](t, p.expect("approve", "connection.decide", `{"code":"`+strings.ToLower(conn.Code)+`","approve":true,"allMacs":true,"risky":"agents"}`, 200))
	if got.State != service.ConnectionApproved || !got.AllMacs || got.Risky != "agents" {
		t.Fatalf("approve %+v", got)
	}
	p.expect("again", "connection.decide", `{"code":"`+conn.Code+`","approve":false}`, 404)

	g, err := r.svc.CreateGrant(context.Background(), service.Owner, service.GrantRequest{Name: "grok"})
	if err != nil {
		t.Fatal(err)
	}
	list := decode[service.GrantList](t, p.expect("list", "grant.list", `{}`, 200))
	if len(list.Grants) != 1 || list.Grants[0].Risky != "agents" || !list.Grants[0].AllMacs {
		t.Fatalf("list %+v", list)
	}
	scoped := decode[service.RemoteGrant](t, p.expect("scope", "grant.scope", `{"id":"`+g.ID+`","allMacs":true,"risky":"never"}`, 200))
	if !scoped.AllMacs || scoped.Risky != "never" {
		t.Fatalf("scope %+v", scoped)
	}
	if v := decode[service.RemoteGrant](t, p.expect("revoke", "grant.revoke", `{"id":"`+g.ID+`"}`, 200)); v.RevokedAt == "" {
		t.Fatalf("revoke %+v", v)
	}
	p.expect("scope revoked", "grant.scope", `{"id":"`+g.ID+`","risky":"ask"}`, 409)
}

func TestRemoveConnectedAgent(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	ctx := context.Background()
	g, err := r.svc.CreateGrant(ctx, service.Owner, service.GrantRequest{Name: "ChatGPT"})
	if err != nil {
		t.Fatal(err)
	}
	j, err := r.svc.Join(ctx, service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: "grant:" + g.ID, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	local, err := r.svc.Join(ctx, service.Agent, service.JoinRequest{Client: "tool", Surface: service.SurfaceGeneric, Connection: "mcp-0123456789abcdef", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		ConnectedHidden *int `json:"connectedHidden"`
	}
	if err := json.Unmarshal([]byte(p.expect("status", "status.read", `{}`, 200)), &st); err != nil || st.ConnectedHidden == nil || *st.ConnectedHidden != 0 {
		t.Fatalf("status %+v %v", st, err)
	}
	p.expect("bad args", "agent.remove", `{"handle":"`+j.Handle+`","extra":1}`, 400)
	p.expect("no handle", "agent.remove", `{}`, 400)
	p.expect("unknown", "agent.remove", `{"handle":"tool-generic-000000"}`, 404)
	p.expect("not connected", "agent.remove", `{"handle":"`+local.Handle+`"}`, 400)
	v := decode[service.AgentView](t, p.expect("remove", "agent.remove", `{"handle":"`+j.Handle+`"}`, 200))
	if !v.Hidden || v.ForgotAt == "" || v.Handle != j.Handle {
		t.Fatalf("remove %+v", v)
	}
	if err := json.Unmarshal([]byte(p.expect("status", "status.read", `{}`, 200)), &st); err != nil || *st.ConnectedHidden != 1 {
		t.Fatalf("status %+v %v", st, err)
	}
	p.expect("unhide bad args", "agent.unhide", `{}`, 400)
	p.expect("unhide not connected", "agent.unhide", `{"handle":"`+local.Handle+`"}`, 400)
	for range 2 {
		if v := decode[service.AgentView](t, p.expect("unhide", "agent.unhide", `{"handle":"`+j.Handle+`"}`, 200)); v.Hidden {
			t.Fatalf("unhide %+v", v)
		}
	}
	if err := json.Unmarshal([]byte(p.expect("status", "status.read", `{}`, 200)), &st); err != nil || *st.ConnectedHidden != 0 {
		t.Fatalf("status %+v %v", st, err)
	}
}

func TestDeviceForgetsStoppedSession(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, _ := r.device("phone")
	ctx := t.Context()
	if _, err := r.st.RegisterWaiter(ctx, "inp:stopped", "w", &task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "stopped"}); err != nil {
		t.Fatal(err)
	}
	a, _ := r.st.AgentsOf(ctx, "inp:stopped")
	args := `{"handle":"` + a[0].Handle + `"}`
	p.expect("active session cannot be removed", "agent.remove", args, 400)
	if _, err := r.st.ReleaseWaiter(ctx, "inp:stopped", "w"); err != nil {
		t.Fatal(err)
	}
	// It resumes and the Mac hides it: the phone's old row ends no active session.
	if _, err := r.st.RegisterWaiter(ctx, "inp:stopped", "w2", &task.AgentRegistration{Harness: "inp", Surface: "cli", NativeKey: "stopped"}); err != nil {
		t.Fatal(err)
	}
	unmarked := string(p.expect("resumed", "agent.remove", args, 400))
	if err := r.svc.HideSessions(ctx, service.Owner, service.HideSessionsRequest{Agents: []string{a[0].Handle}}); err != nil {
		t.Fatal(err)
	}
	if marked := string(p.expect("resumed and hidden", "agent.remove", args, 400)); marked != unmarked {
		t.Fatal(marked, unmarked)
	}
	// An old Undo does not take the Mac's hide of an active session off.
	p.expect("undo of an active session", "agent.unhide", args, 400)
	if a, _ = r.st.AgentsOf(ctx, "inp:stopped"); a[0].State != task.AgentActive || !a[0].Hidden() {
		t.Fatal(a)
	}
	if _, err := r.st.ReleaseWaiter(ctx, "inp:stopped", "w2"); err != nil {
		t.Fatal(err)
	}
	p.expect("forget stopped", "agent.remove", args, 200)
	p.expect("repeat forget stopped", "agent.remove", args, 200)
	a, _ = r.st.AgentsOf(ctx, "inp:stopped")
	if !a[0].Forgotten || a[0].ForgetReason == "" {
		t.Fatal(a)
	}
	// Undo.
	if v := decode[service.AgentView](t, p.expect("show it again", "agent.unhide", args, 200)); v.Status != task.StatusStopped || v.Hidden {
		t.Fatalf("%+v", v)
	}
	if a, _ = r.st.AgentsOf(ctx, "inp:stopped"); a[0].Forgotten || a[0].State == task.AgentActive {
		t.Fatal(a)
	}
}
