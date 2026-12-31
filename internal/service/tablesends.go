package service

import (
	"context"
	"errors"
	"slices"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
)

// ScopeTable lists the seated teammates of the caller's tables.
const ScopeTable = "table"

// TableSeatRequest names the session the owner seats at a table or takes
// off it.
type TableSeatRequest struct {
	Agent string `json:"agent"`
}

// SeatTable seats one of the owner's sessions at a table.
func (s *Service) SeatTable(ctx context.Context, role Role, ref string, in TableSeatRequest) (table.View, error) {
	return tableCall(s, role, "seating a session", func(rt *table.Runtime) (table.View, error) { return rt.Seat(ctx, ref, in.Agent, false) })
}

// UnseatTable takes one of the owner's sessions off a table.
func (s *Service) UnseatTable(ctx context.Context, role Role, ref string, in TableSeatRequest) (table.View, error) {
	return tableCall(s, role, "taking a session off a table", func(rt *table.Runtime) (table.View, error) { return rt.Seat(ctx, ref, in.Agent, true) })
}

// Describe gives Tables the cards of this owner's seated sessions.
func (s *Service) Describe(ctx context.Context, handles []string) map[string]table.SeatInfo {
	out := map[string]table.SeatInfo{}
	var list []task.Agent
	for _, h := range handles {
		a, err := s.store.AgentByHandle(ctx, h)
		if err != nil {
			continue
		}
		out[h] = table.SeatInfo{Name: a.Name, Harness: a.Harness, Presence: table.PresenceOffline}
		if a.State == task.AgentActive {
			list = append(list, a)
		}
	}
	if len(list) == 0 {
		return out
	}
	pass := harness.NewPass()
	defer pass.Close()
	observed, named, err := s.observeNamed(ctx, pass, list, false)
	if err != nil {
		return out
	}
	for _, a := range list {
		info := out[a.Handle]
		if n, ok := named[a.Handle]; ok {
			info.Name = n.Name
		}
		switch observed[a.Handle].Status {
		case task.StatusWorking:
			info.Presence = table.PresenceWorking
		case task.StatusIdle:
			info.Presence = table.PresenceIdle
		}
		out[a.Handle] = info
	}
	return out
}

// tableAgents is agents with scope table. A caller seated nowhere gets an empty
// list that says so.
func (s *Service) tableAgents(ctx context.Context, originator string) (AgentList, error) {
	out := AgentList{Scope: ScopeTable, Agents: []AgentView{}}
	if s.tables == nil {
		out.NotCovered = []string{"This daemon runs no Tables."}
		return out, nil
	}
	// A seated connected agent's handle obeys its grant here too
	// (remote-oauth.md): the call's fence (an active grant, its own handle,
	// still bound) holds now, as it does in every ledger transaction.
	if err := s.store.CheckFence(ctx); err != nil {
		return AgentList{}, translate(err, agentMessages)
	}
	sender, err := s.sender(ctx, originator)
	if err != nil {
		return AgentList{}, err
	}
	mates, err := s.tables.Teammates(ctx, sender.Handle)
	if err != nil {
		return AgentList{}, tableError(err)
	}
	for _, m := range mates {
		out.Agents = append(out.Agents, tableView(m))
	}
	if len(mates) == 0 {
		out.NotCovered = []string{"Your session is not seated at a table with other people's agents. To seat it, give your user this command: cuejack table add TABLE AGENT."}
	}
	return out, nil
}

// tableView is a teammate's line, with the name this Cuejack shows for it.
func tableView(m table.Teammate) AgentView {
	return AgentView{Handle: m.Handle, Name: m.Name, Status: m.Presence, Kind: "table", Harness: m.Harness, Person: m.Person, Table: m.Table}
}

// tableAgent reads one teammate by its qualified handle.
func (s *Service) tableAgent(ctx context.Context, originator, handle string) (AgentDetail, error) {
	list, err := s.tableAgents(ctx, originator)
	if err != nil {
		return AgentDetail{}, err
	}
	i := slices.IndexFunc(list.Agents, func(a AgentView) bool { return a.Handle == handle })
	if i < 0 {
		return AgentDetail{}, fail(NotFound, "No teammate at your tables has this handle. Use the agents tool with scope table.")
	}
	return AgentDetail{AgentView: list.Agents[i], Tasks: []AgentTaskView{}}, nil
}

// sendTable sends to a table teammate; a retry of a send whose outcome is not
// known (prior) sends it again under its id.
func (s *Service) sendTable(ctx context.Context, req task.SendIn, prior *task.PeerMessage) (SendReceipt, error) {
	if s.tables == nil {
		return SendReceipt{}, fail(Unavailable, "This daemon runs no Tables.")
	}
	if prior != nil {
		// The same id on every try: the copy's key, not a new keyless one.
		req.Key = prior.Key
	}
	m, err := s.tables.Send(ctx, table.SendRequest{In: req, Copy: prior})
	var refused *table.SendError
	switch {
	case errors.As(err, &refused) && refused.Unknown:
		return SendReceipt{}, fail(Unavailable, refused.Text)
	case errors.As(err, &refused):
		return SendReceipt{}, fail(Conflict, refused.Text+" Nothing was sent.")
	case err != nil:
		return SendReceipt{}, tableError(err)
	}
	return tableReceipt(m, prior != nil), nil
}

func tableReceipt(m task.PeerMessage, dedup bool) SendReceipt {
	r := sendReceipt(m, dedup)
	r.Delivery = m.Delivery
	r.DeliveryNote = "Delivered to " + m.TablePerson + "'s Cuejack at table '" + m.TableName + "'. It delivers the message as a peer message (" + m.Delivery +
		" where it can, else queue). Replies come as notices."
	if m.State != task.MessageDelivered {
		r.DeliveryNote = "Cuejack does not know yet if it arrived. Send again with the same text or key: the recipient keeps it once."
	}
	return r
}
