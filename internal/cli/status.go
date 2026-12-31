package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/awake"

	"github.com/cuejack/cuejack/internal/display"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(command{"status", "", "Owner only: every repository, workspace, agent and task on this machine (--closed, --json)", status})
}

// status prints the owner's status snapshot as a table, with display
// words for task states (internal/display); --json prints the API's shape
// with A2A states.
func status(ctx context.Context, e *env, args []string) error {
	f := e.flags("status", ownerOnly)
	closed := f.Bool("closed", false, "include closed contexts")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Status(ctx, service.StatusRequest{Closed: *closed})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showStatus(w, out, time.Now()) })
}

func showStatus(w io.Writer, s service.Status, now time.Time) {
	a := s.Attention
	fmt.Fprintf(w, "attention: %d approvals, %d no report, %d uncertain, %d delivered\n", a.Approvals, a.NoReport, a.Uncertain, a.Delivered)
	if k := s.KeepAwake; k != nil {
		fmt.Fprintf(w, "keep awake: %s\n", keepAwakeLine(*k))
	}
	if len(s.Repositories) == 0 {
		fmt.Fprintln(w, "no agents")
	}
	var names []task.ShownName
	for _, r := range s.Repositories {
		for _, ws := range r.Workspaces {
			for _, ag := range ws.Agents {
				name, _ := ag.Shown()
				names = append(names, name)
			}
		}
	}
	shared := display.SharedNames(names)
	for _, r := range s.Repositories {
		repo := r.Repository
		if repo == "" {
			repo = "(no directory)"
		}
		fmt.Fprintf(w, "\nrepository %s\n", oneSafeLine(repo))
		tw := table(w, "WORKSPACE", "AGENT", "STATUS", "TASK", "STATE", "TITLE")
		for _, ws := range r.Workspaces {
			label := statusWorkspace(ws)
			if len(ws.Agents) == 0 {
				row(tw, label, "", "", "", "", "")
			}
			for _, ag := range ws.Agents {
				shown, _ := ag.Shown()
				agent, st := statusAgent(ag, shared[shown], now)
				if len(ag.Tasks) == 0 {
					row(tw, label, agent, st, "", "", "")
					label = ""
				}
				for _, t := range ag.Tasks {
					title := firstLine(oneSafeLine(t.Title))
					if t.Swarm != "" {
						title = "member " + oneSafeLine(t.Member) + " of swarm " + t.Swarm + " " + firstLine(oneSafeLine(t.SwarmTitle))
					}
					row(tw, label, agent, st, t.TaskID, display.WithTurn(display.TaskState(t.State, t.Reason, t.Accepted), t.Turn), title)
					label, agent, st = "", "", ""
				}
				label = ""
			}
		}
		tw.Flush()
	}
	if len(s.Approvals) > 0 {
		fmt.Fprintln(w)
		tw := table(w, "APPROVAL", "TASK", "AGENT", "OPTIONS", "REQUEST")
		for _, p := range s.Approvals {
			var ids []string
			for _, o := range p.Options {
				ids = append(ids, o.ID)
			}
			row(tw, p.ID, p.TaskID, p.Agent, oneSafeLine(strings.Join(ids, ",")), oneSafeLine(p.Summary))
		}
		tw.Flush()
	}
	if len(s.Machines) > 0 {
		fmt.Fprintln(w)
		tw := table(w, "MACHINE", "STATE", "UPDATED", "RUNTIME", "REVISION", "VIEW")
		for _, m := range s.Machines {
			row(tw, oneSafeLine(m.Name), machineState(m), machineUpdated(m), m.RuntimeID, m.Revision, machineSummary(m.View))
		}
		tw.Flush()
	}
	for _, n := range s.NotCovered {
		fmt.Fprintf(w, "not covered: %s\n", oneSafeLine(n))
	}
}

// machineState is a paired machine's reachability: reconnecting with the
// next try of the capped backoff.
func machineState(m service.MachineView) string {
	switch {
	case m.Reconnecting:
		return fmt.Sprintf("reconnecting (next try in %s)", time.Duration(m.RetryMillis)*time.Millisecond)
	case m.Reachable:
		return "reachable"
	}
	return "connecting"
}

// machineUpdated is a paired machine's freshness: "updated N s ago".
func machineUpdated(m service.MachineView) string {
	if m.UpdatedSecondsAgo == nil {
		return "never"
	}
	return fmt.Sprintf("updated %d s ago", *m.UpdatedSecondsAgo)
}

// machineSummary counts what a paired machine's status shows, when its
// grant has the view scope.
func machineSummary(st *service.Status) string {
	if st == nil {
		return "-"
	}
	agents, tasks := 0, 0
	for _, r := range st.Repositories {
		for _, ws := range r.Workspaces {
			for _, ag := range ws.Agents {
				agents++
				tasks += len(ag.Tasks)
			}
		}
	}
	return fmt.Sprintf("%d agents, %d tasks, %d approvals", agents, tasks, len(st.Approvals))
}

// statusWorkspace labels a workspace: a recorded one by its display name
// with its name, branch and state, a local directory by path and branch.
func statusWorkspace(ws service.StatusWorkspace) string {
	label := oneSafeLine(ws.Path)
	if ws.Kind != service.WorkspaceLocal {
		label = oneSafeLine(ws.Name)
		if ws.Title != "" && ws.Title != ws.Name {
			label = firstLine(oneSafeLine(ws.Title)) + " (" + label + ")"
		}
		if ws.State != task.WorkspaceReady {
			label += " (" + ws.State + ")"
		}
	}
	if ws.Branch != "" {
		label += " [" + oneSafeLine(ws.Branch) + "]"
	}
	if ws.Missing {
		label += " (missing)"
	}
	return label
}

func statusAgent(a service.StatusAgent, shared bool, now time.Time) (agent, st string) {
	agent = a.Handle
	name, source := a.Shown()
	agent += " " + oneSafeLine(display.NameLabel(a.Handle, name, source, shared))
	if a.Profile != "" {
		agent += " (" + a.Profile
		if a.Model != "" {
			agent += ", " + oneSafeLine(a.Model)
		}
		agent += ")"
	} else if a.Harness != "" {
		agent += " (" + a.Harness + ")"
	}
	if a.HighPermission {
		agent += " " + highPermission
	}
	st = a.Status
	if a.Asleep {
		st += " · asleep"
	} else if a.Awake != nil && a.Awake.String() != "" {
		st += " · awake: " + a.Awake.String()
	}
	if a.Closed {
		st += ", closed"
	}
	if at, err := time.Parse(time.RFC3339, a.LastActive); err == nil && a.Status == task.StatusUnverifiable {
		st += " (last active " + service.Ago(at, now) + ")"
	}
	if at, err := time.Parse(time.RFC3339, a.LastSeen); err == nil && a.Status == task.StatusConnected {
		st += " (last request " + service.Ago(at, now) + ")"
	}
	return agent, st
}

// keepAwakeLine is the keep-awake setting and its state.
func keepAwakeLine(k awake.View) string {
	switch {
	case k.Setting == "":
		return oneSafeLine(k.State)
	case k.Setting == awake.SettingOff:
		return "off"
	case k.State == awake.Holding:
		return "on power, holding (the display still sleeps; a closed lid without an external display still sleeps)"
	}
	return "on power, " + oneSafeLine(k.State)
}
