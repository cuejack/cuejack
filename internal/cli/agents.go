package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(
		command{"agent", "list", "List the agents in your repository, or on this machine with --scope machine (--cwd, --gone)", agentList},
		command{"agent", "forget", "Owner only: mark an attached session gone (HANDLE|NAME --reason TEXT), or remove a connected agent from the list (HANDLE)", agentForget},
		command{"agent", "unhide", "Owner only: show a removed connected agent in the list again (HANDLE)", agentUnhide},
		command{"agent", "show", "Show one agent's status, open tasks and activity (HANDLE|NAME)", agentShow},
	)
}

// agentFlags are the scope flags of both agent commands. The CLI has no
// roster entry, so the repository scope uses --cwd, by default the current
// directory.
func agentFlags(e *env, name string) (*flags, *string, *string) {
	f := e.flags(name, agentOrOwner)
	scope := f.String("scope", service.ScopeRepository, "repository (your git repository and its worktrees) or machine")
	cwd := f.String("cwd", "", "the directory whose repository to list (default: the current directory)")
	return f, scope, cwd
}

func agentsRequest(f *flags, scope, cwd string) (service.AgentsRequest, error) {
	if cwd == "" && scope == service.ScopeRepository {
		wd, err := os.Getwd()
		if err != nil {
			return service.AgentsRequest{}, err
		}
		cwd = wd
	}
	return service.AgentsRequest{Originator: f.originator, Scope: scope, Cwd: cwd}, nil
}

func agentList(ctx context.Context, e *env, args []string) error {
	f, scope, cwd := agentFlags(e, "agent list")
	gone := f.Bool("gone", false, "include agents that ended")
	if err := f.parse(args); err != nil {
		return err
	}
	in, err := agentsRequest(f, *scope, *cwd)
	if err != nil {
		return err
	}
	in.Gone = *gone
	c := f.client()
	defer c.Close()
	out, err := c.Agents(ctx, in)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if out.Repository != "" {
			fmt.Fprintf(w, "repository %s\n", oneSafeLine(out.Repository))
		}
		if len(out.Agents) == 0 {
			fmt.Fprintln(w, "no agents in this scope")
		}
		tw := table(w)
		if len(out.Agents) > 0 {
			row(tw, "HANDLE", "NAME", "STATUS", "KIND", "HARNESS", "MCP", "CWD")
		}
		var names []task.ShownName
		for _, a := range out.Agents {
			names = append(names, a.Name)
		}
		shared := display.SharedNames(names)
		for _, a := range out.Agents {
			name := display.NameLabel(a.Handle, a.Name, a.NameSource, shared[a.Name])
			kind := a.Kind
			if a.Profile != "" {
				kind += " (" + a.Profile + ")"
			}
			if a.You {
				kind += ", you"
			}
			if a.HighPermission {
				kind += " " + highPermission
			}
			status := a.Status
			switch {
			case a.Status == task.StatusUnverifiable && a.LastActiveAgo != "":
				status += " (last active " + a.LastActiveAgo + ")"
			case a.Status == task.StatusConnected && a.LastActiveAgo != "":
				status += " (last request " + a.LastActiveAgo + ")"
			}
			mcp := ""
			if a.MCP != nil {
				mcp = a.MCP.Era
			}
			row(tw, a.Handle, oneSafeLine(name), status, kind, a.Harness, mcp, oneSafeLine(a.Cwd))
		}
		tw.Flush()
		for _, n := range out.NotCovered {
			fmt.Fprintf(w, "not covered: %s\n", oneSafeLine(n))
		}
	})
}

func agentShow(ctx context.Context, e *env, args []string) error {
	f, scope, cwd := agentFlags(e, "agent show")
	agent := f.idFlag("agent", "the agent's handle or name")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*agent, "agent"); err != nil {
		return err
	}
	in, err := agentsRequest(f, *scope, *cwd)
	if err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Agent(ctx, service.AgentRequest{AgentsRequest: in, Agent: *agent})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showAgent(w, out) })
}

func agentForget(ctx context.Context, e *env, args []string) error {
	f := e.flags("agent forget", ownerOnly)
	agent := f.idFlag("agent", "the attached session's or connected agent's handle or name")
	reason := f.String("reason", "", "why the owner judges the session gone (optional for a connected agent)")
	scope := f.String("scope", service.ScopeRepository, "repository or machine")
	cwd := f.String("cwd", "", "directory for the repository scope (default: current directory)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*agent, "agent"); err != nil {
		return err
	}
	if len(*reason) > 4096 || strings.ContainsRune(*reason, 0) {
		return fmt.Errorf("--reason needs 1 to 4096 bytes")
	}
	in, err := agentsRequest(f, *scope, *cwd)
	if err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.ForgetAgent(ctx, service.ForgetAgentRequest{Agent: *agent, Reason: *reason, Scope: in.Scope, Cwd: in.Cwd})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if out.Hidden {
			fmt.Fprintf(w, "%s hidden: it shows again when it calls again\n", out.Handle)
			return
		}
		fmt.Fprintf(w, "%s gone: %s\n", out.Handle, oneSafeLine(out.ForgetReason))
	})
}

func agentUnhide(ctx context.Context, e *env, args []string) error {
	f := e.flags("agent unhide", ownerOnly)
	agent := f.idFlag("agent", "the connected agent's handle")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*agent, "agent"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.UnhideAgent(ctx, service.AgentRequest{Agent: *agent})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { fmt.Fprintf(w, "%s shown\n", out.Handle) })
}

func showAgent(w io.Writer, d service.AgentDetail) {
	tw := table(w)
	row(tw, "agent", d.Handle)
	if d.AutoName != "" {
		row(tw, "auto name", oneSafeLine(d.AutoName))
	}
	row(tw, "name", oneSafeLine(display.NameLabel(d.Handle, d.Name, d.NameSource, false)))
	status := d.Status
	if d.Why != "" {
		status += ": " + d.Why
	}
	row(tw, "status", oneSafeLine(status))
	if d.LastActive != "" {
		row(tw, "last active", d.LastActiveAgo+" ("+d.LastActive+")")
	}
	switch {
	case d.Hidden:
		row(tw, "hidden", oneSafeLine("since "+d.ForgotAt+": "+d.ForgetReason))
	case d.ForgotAt != "":
		row(tw, "last forgotten", oneSafeLine(d.ForgotAt+": "+d.ForgetReason))
	}
	if d.Untried {
		row(tw, "listed", "not yet: the session has run no turn")
	}
	row(tw, "kind", d.Kind)
	if d.HighPermission {
		row(tw, "permission", highPermission+" the mode skips your approvals")
	}
	delivery := d.Delivery
	if d.DeliveryDetail != "" {
		delivery += ": " + d.DeliveryDetail
	}
	for _, kv := range [][2]string{{"harness", d.Harness}, {"surface", d.Surface}, {"made in", d.MadeIn}, {"launcher", d.Launcher}, {"profile", d.Profile}, {"delivery", delivery},
		{"cwd", d.Cwd}, {"repository", d.Repository}, {"native", d.NativeKey}} {
		if kv[1] != "" {
			row(tw, kv[0], oneSafeLine(kv[1]))
		}
	}
	if d.WorkspaceName != "" {
		row(tw, "workspace", workspaceName(service.Workspace{Name: d.WorkspaceName, Title: d.WorkspaceTitle})+"  "+oneSafeLine(d.WorkspacePath))
	}
	if m := d.MCP; m != nil {
		row(tw, "mcp", oneSafeLine(mcpLine(*m)))
	}
	tw.Flush()
	fmt.Fprintln(w, "open tasks:")
	for _, t := range d.Tasks {
		state := t.State
		if t.Reason != "" {
			state += " (" + t.Reason + ")"
		}
		fmt.Fprintf(w, "  %s %s\n", t.TaskID, state)
		if t.ReasonDetail != "" {
			fmt.Fprintf(w, "    %s\n", t.ReasonDetail)
		}
		if a := t.ActivityAfterIdle; a != nil {
			fmt.Fprintf(w, "    %s\n", afterIdle(*a))
		}
	}
	states := make([]string, 0, len(d.OtherTasks))
	for s := range d.OtherTasks {
		states = append(states, s)
	}
	sort.Strings(states)
	for _, s := range states {
		fmt.Fprintf(w, "  %d %s, held by others\n", d.OtherTasks[s], s)
	}
	if len(d.Tasks) == 0 && len(d.OtherTasks) == 0 {
		fmt.Fprintln(w, "  none")
	}
	a := d.Activity
	if a == nil {
		return
	}
	fmt.Fprintf(w, "activity (%s):\n", oneSafeLine(a.Source))
	for _, l := range a.Lines {
		fmt.Fprintf(w, "  %s %s\n", oneSafeLine(l.At), oneSafeLine(l.Text))
	}
	if a.Source == "journal" {
		if len(a.Lines) == 0 {
			fmt.Fprintln(w, "  no steps yet")
		}
		return
	}
	turn := "last turn"
	if a.Running {
		turn = "current turn"
	} else if a.Ended != "" {
		turn += " (" + a.Ended + ")"
	}
	fmt.Fprintf(w, "  %s %s\n", turn, oneSafeLine(a.At))
	if a.Prompt != "" {
		fmt.Fprintf(w, "  prompt: %s\n", oneSafeLine(a.Prompt))
	}
	for _, s := range a.Steps {
		fmt.Fprintf(w, "  step: %s\n", oneSafeLine(s))
	}
	if a.Text != "" {
		fmt.Fprintf(w, "  reply: %s\n", oneSafeLine(a.Text))
	}
}

// oneSafeLine makes daemon text one terminal-safe line.
// mcpLine is the MCP era of a session's last calls, as the originator
// server recorded it: "modern, protocol 2026-07-28, client claude-code 2.1.300,
// relay 1, catalog 0123abcd... (recorded ...)".
func mcpLine(m service.MCPUse) string {
	out := m.Era
	if m.Protocol != "" {
		out += ", protocol " + m.Protocol
	}
	if m.Client != "" {
		out += ", client " + m.Client
	}
	if m.Relay != 0 {
		out += fmt.Sprintf(", relay %d, catalog %s", m.Relay, m.Catalog)
	}
	if m.SeenAt != "" {
		out += " (recorded " + m.SeenAt + ")"
	}
	return out
}

func oneSafeLine(s string) string {
	return strings.Join(strings.Fields(safeText(s)), " ")
}
