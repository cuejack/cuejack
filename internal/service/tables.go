package service

import (
	"context"
	"errors"
	"os/user"
	"strings"

	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
)

// SetTables gives the service the daemon's Tables runtime.
func (s *Service) SetTables(rt *table.Runtime) {
	s.tables = rt
	rt.SetLocal(s)
}

// TableInviteRequest makes an invitation to a hosted table.
type TableInviteRequest = table.InviteRequest

// TableKickRequest names the player a host takes out of a table.
type TableKickRequest struct {
	Player string `json:"player"`
}

// TableCodeRequest carries an invitation code for a preview.
type TableCodeRequest struct {
	Code string `json:"code"`
}

// tablesFor checks that the caller is the owner and the daemon runs Tables.
func (s *Service) tablesFor(role Role, operation string) (*table.Runtime, error) {
	if err := require(role, Owner, operation); err != nil {
		return nil, err
	}
	if s.tables == nil {
		return nil, fail(Unavailable, "this daemon runs no Tables")
	}
	return s.tables, nil
}

// tableError maps a Tables error to the service's codes.
func tableError(err error) error {
	var e *table.Error
	if !errors.As(err, &e) {
		return translate(err, messages{})
	}
	code := map[table.Kind]Code{table.Invalid: InvalidArgument, table.NotFound: NotFound, table.Conflict: Conflict, table.Unavailable: Unavailable}[e.Kind]
	if code == "" {
		code = Internal
	}
	return fail(code, e.Message)
}

func tableCall[T any](s *Service, role Role, operation string, f func(*table.Runtime) (T, error)) (T, error) {
	rt, err := s.tablesFor(role, operation)
	if err != nil {
		var zero T
		return zero, err
	}
	out, err := f(rt)
	if err != nil {
		var zero T
		return zero, tableError(err)
	}
	return out, nil
}

// Tables lists this Cuejack's tables and its table identity.
func (s *Service) Tables(ctx context.Context, role Role) (table.List, error) {
	return tableCall(s, role, "reading tables", func(rt *table.Runtime) (table.List, error) { return rt.List(ctx) })
}

// CreateTable makes a table this Cuejack hosts.
func (s *Service) CreateTable(ctx context.Context, role Role, in table.CreateRequest) (table.View, error) {
	return tableCall(s, role, "creating a table", func(rt *table.Runtime) (table.View, error) { return rt.Create(ctx, in) })
}

// ShowTable reads one table by id or name.
func (s *Service) ShowTable(ctx context.Context, role Role, ref string) (table.View, error) {
	return tableCall(s, role, "reading a table", func(rt *table.Runtime) (table.View, error) { return rt.Show(ctx, ref) })
}

// InviteTable makes an invitation code to a hosted table.
func (s *Service) InviteTable(ctx context.Context, role Role, ref string, in TableInviteRequest) (table.Invitation, error) {
	return tableCall(s, role, "inviting to a table", func(rt *table.Runtime) (table.Invitation, error) { return rt.Invite(ctx, ref, in) })
}

// KickTable takes a player out of a hosted table.
func (s *Service) KickTable(ctx context.Context, role Role, ref string, in TableKickRequest) (table.View, error) {
	return tableCall(s, role, "removing a player", func(rt *table.Runtime) (table.View, error) { return rt.Kick(ctx, ref, in.Player) })
}

// CloseTable breaks up a hosted table.
func (s *Service) CloseTable(ctx context.Context, role Role, ref string) (table.View, error) {
	return tableCall(s, role, "closing a table", func(rt *table.Runtime) (table.View, error) { return rt.Close(ctx, ref) })
}

// PreviewTable shows the table a code invites to, without joining.
func (s *Service) PreviewTable(ctx context.Context, role Role, in TableCodeRequest) (table.View, error) {
	return tableCall(s, role, "reading an invitation", func(rt *table.Runtime) (table.View, error) { return rt.Preview(ctx, in.Code) })
}

// JoinTable joins the table a code invites to.
func (s *Service) JoinTable(ctx context.Context, role Role, in table.JoinRequest) (table.View, error) {
	return tableCall(s, role, "joining a table", func(rt *table.Runtime) (table.View, error) { return rt.Join(ctx, in) })
}

// LeaveTable leaves a joined table.
func (s *Service) LeaveTable(ctx context.Context, role Role, ref string) (table.LeaveResult, error) {
	return tableCall(s, role, "leaving a table", func(rt *table.Runtime) (table.LeaveResult, error) { return rt.Leave(ctx, ref) })
}

// PersonName is the default name at a table: the account's full name,
// else its login name; "" when neither is a display name.
func PersonName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	for _, name := range []string{strings.TrimSpace(u.Name), u.Username} {
		if task.DisplayNameValid(name) {
			return name
		}
	}
	return ""
}

// statusMessages is how many of a table's newest messages the status carries.
const statusMessages = 5

// StatusTables is this Cuejack's tables in the owner's status: each as `table
// show` reads it, with its newest statusMessages messages.
type StatusTables struct {
	// Fingerprint is this Cuejack's owner key.
	Fingerprint string       `json:"fingerprint"`
	Tables      []table.View `json:"tables"`
}

// statusTables reads the tables for the status; nil without Tables or
// without a table, so such a status is the one another machine views.
func (s *Service) statusTables(ctx context.Context) (*StatusTables, error) {
	if s.tables == nil {
		return nil, nil
	}
	list, err := s.tables.Overview(ctx, statusMessages)
	if err != nil || len(list.Tables) == 0 {
		return nil, err
	}
	return &StatusTables{Fingerprint: list.Identity.Fingerprint, Tables: list.Tables}, nil
}
