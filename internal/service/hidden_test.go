package service

import (
	"context"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

func inStatus(st Status, handle string) bool {
	for _, r := range st.Repositories {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Handle == handle {
					return true
				}
			}
		}
	}
	return false
}

func inList(l AgentList, handle string) *AgentView {
	for i := range l.Agents {
		if l.Agents[i].Handle == handle {
			return &l.Agents[i]
		}
	}
	return nil
}

func TestRemoveConnectedAgent(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	ctx := context.Background()
	g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "ChatGPT"})
	if err != nil {
		t.Fatal(err)
	}
	bind := BindRequest{Connection: "grant:" + g.ID, Grant: g.ID}
	j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: bind.Connection, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	bind.Handle = j.Handle
	for _, role := range []Role{Agent, 0} {
		if _, err := svc.ForgetAgent(ctx, role, ForgetAgentRequest{Agent: j.Handle}); CodeOf(err) != PermissionDenied {
			t.Fatal(role, err)
		}
	}
	v, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: j.Handle})
	if err != nil || !v.Hidden || v.Status != task.StatusConnected || v.ForgetReason != RemovedReason || v.ForgotAt == "" {
		t.Fatalf("%+v %v", v, err)
	}
	list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine})
	if err != nil || inList(list, j.Handle) != nil {
		t.Fatal("a hidden handle is in agents", err)
	}
	if gone, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: ScopeMachine, Gone: true}); err != nil || inList(gone, j.Handle) == nil || !inList(gone, j.Handle).Hidden {
		t.Fatal("agents --gone marks it hidden", err)
	}
	for _, closed := range []bool{false, true} {
		st, err := svc.Status(ctx, Owner, StatusRequest{Closed: closed})
		if err != nil || inStatus(st, j.Handle) || st.ConnectedHidden != 1 {
			t.Fatalf("closed %v: %v %v", closed, st.ConnectedHidden, err)
		}
	}
	d, err := svc.Agent(ctx, Owner, AgentRequest{Agent: j.Handle})
	if err != nil || !d.Hidden || d.ForgotAt != v.ForgotAt {
		t.Fatalf("owner detail: %+v %v", d.AgentView, err)
	}
	if d, err := svc.Agent(ctx, Agent, AgentRequest{Agent: j.Handle, AgentsRequest: AgentsRequest{Originator: j.Originator}}); err != nil || d.Hidden || d.ForgotAt != "" {
		t.Fatalf("agent detail: %+v %v", d.AgentView, err)
	}
	quiet := bind
	quiet.NoContact = true
	if _, err := svc.BindJoined(ctx, Agent, quiet); err != nil {
		t.Fatal(err)
	}
	if st, _ := svc.Status(ctx, Owner, StatusRequest{}); st.ConnectedHidden != 1 {
		t.Fatal("a channel check shows the handle")
	}
	if _, err := svc.BindJoined(ctx, Agent, bind); err != nil {
		t.Fatal(err)
	}
	st, err := svc.Status(ctx, Owner, StatusRequest{})
	if err != nil || !inStatus(st, j.Handle) || st.ConnectedHidden != 0 {
		t.Fatal("the next call shows it again", st.ConnectedHidden, err)
	}
	// The owner's undo: unhide, owner only, idempotent.
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: j.Handle}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UnhideAgent(ctx, Agent, AgentRequest{Agent: j.Handle}); CodeOf(err) != PermissionDenied {
		t.Fatal(err)
	}
	for range 2 {
		if u, err := svc.UnhideAgent(ctx, Owner, AgentRequest{Agent: j.Handle}); err != nil || u.Hidden || u.Status != task.StatusConnected {
			t.Fatalf("%+v %v", u, err)
		}
	}
	if st, _ := svc.Status(ctx, Owner, StatusRequest{}); !inStatus(st, j.Handle) || st.ConnectedHidden != 0 {
		t.Fatal("unhide shows it")
	}
	session, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: "mcp-0123456789abcdef", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: session.Handle}); CodeOf(err) != InvalidArgument {
		t.Fatal("a local joined handle is removed:", err)
	}
}
