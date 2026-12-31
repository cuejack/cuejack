package menubar

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/cuejack/cuejack/internal/attention"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
)

// GrantPresentation is one connected agent in Settings: an app grant to this
// Mac's MCP endpoint, however its credential was made.
type GrantPresentation struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Initial string `json:"initial"`
	Used    string `json:"used"`
	AllMacs bool   `json:"allMacs,omitempty"`
	Risky   string `json:"risky"`
	// Wakes is "Wakes by LABEL · last wake AGE" (or "· no wake yet")
	// while a channel wakes one of its handles, else "".
	Wakes string `json:"wakes,omitempty"`
}

// riskyLevels are the Risky steps levels the owner can choose.
var riskyLevels = map[string]string{"ask": "Ask me", "agents": "Let its agents decide", "never": "Never ask"}

// presentGrants lists the grants that are not revoked, the last used
// first, then the newest.
func presentGrants(grants []service.RemoteGrant, now time.Time) []GrantPresentation {
	live := make([]service.RemoteGrant, 0, len(grants))
	for _, g := range grants {
		if g.RevokedAt == "" {
			live = append(live, g)
		}
	}
	sort.SliceStable(live, func(i, j int) bool {
		if live[i].UsedAt != live[j].UsedAt {
			return live[i].UsedAt > live[j].UsedAt
		}
		return live[i].CreatedAt > live[j].CreatedAt
	})
	out := make([]GrantPresentation, 0, len(live))
	for _, g := range live {
		used := "Not used"
		if g.UsedAt != "" {
			used = "used " + ageLabel(g.UsedAt, now)
		}
		wakes := ""
		if g.Wakes != "" {
			wakes = "Wakes by " + g.Wakes + " · no wake yet"
			if g.LastWakeAt != "" {
				wakes = "Wakes by " + g.Wakes + " · last wake " + ageLabel(g.LastWakeAt, now)
			}
		}
		out = append(out, GrantPresentation{ID: g.ID, Name: g.Name, Initial: ownerview.Initial(g.Name), Used: used, AllMacs: g.AllMacs, Risky: g.Risky, Wakes: wakes})
	}
	return out
}

// connectionAction runs a connected agent action. An approval and a revoke
// read the record again and ask first.
func (c *Controller) connectionAction(ctx context.Context, a Action, ui UI) error {
	allMacs := a.AllMacs != nil && *a.AllMacs
	switch a.Action {
	case "connection-decide":
		list, err := c.Client.Connections(ctx)
		if err != nil {
			return err
		}
		var found *service.Connection
		for i := range list.Connections {
			if list.Connections[i].Code == a.ID && list.Connections[i].State == service.ConnectionWaiting {
				found = &list.Connections[i]
			}
		}
		if found == nil {
			return errors.New("this connection request no longer waits; ask the agent to connect again")
		}
		approve := *a.Value
		if approve && !ask(ui, connectionSheet(*found, allMacs, a.Risky)) {
			return nil
		}
		in := service.ConnectionDecision{Approve: approve}
		if approve {
			in.AllMacs, in.Risky = &allMacs, a.Risky
		}
		_, err = c.Client.DecideConnection(ctx, found.Code, in)
		return c.recorded(attention.Connection, found.Code, err)
	}
	list, err := c.Client.Grants(ctx)
	if err != nil {
		return err
	}
	var found *service.RemoteGrant
	var names []string
	for i, g := range list.Grants {
		if g.RevokedAt != "" {
			continue
		}
		if names = append(names, g.Name); g.ID == a.ID {
			found = &list.Grants[i]
		}
	}
	if found == nil {
		return errors.New("this agent is no longer connected; refresh the list")
	}
	if a.Action == "grant-scope" {
		_, err = c.Client.SetGrantScope(ctx, found.ID, service.GrantScopeRequest{AllMacs: allMacs, Risky: a.Risky})
		return err
	}
	if !ask(ui, revokeSheet(found.Name, dated("connected", found.CreatedAt), "connect it again", idAmong(names, found.Name, found.ID))) {
		return nil
	}
	_, err = c.Client.RevokeGrant(ctx, found.ID)
	return err
}
