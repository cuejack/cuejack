package menubar

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
)

// tableAction runs a Tables section action. Join shows the preview
// before it joins; close and leave read the table again and ask
// first.
func (c *Controller) tableAction(ctx context.Context, a Action, ui UI) error {
	person := c.person()
	switch a.Action {
	case "table-create":
		if person == "" {
			return errors.New("Cuejack does not know your name; make the table with cuejack table create --as NAME")
		}
		_, err := c.Client.CreateTable(ctx, table.CreateRequest{Name: a.Text, As: person, ExpiresSeconds: *a.Seconds})
		return err
	case "table-join":
		if person == "" {
			return errors.New("Cuejack does not know your name; join with cuejack table join --as NAME")
		}
		v, err := c.Client.PreviewTable(ctx, a.Text)
		if err != nil {
			return err
		}
		if !ask(ui, joinSheet(v, person, time.Now())) {
			return nil
		}
		_, err = c.Client.JoinTable(ctx, table.JoinRequest{Code: a.Text, As: person})
		return err
	case "table-invite":
		inv, err := c.Client.InviteTable(ctx, a.ID, service.TableInviteRequest{})
		if err != nil {
			return err
		}
		c.invitation = &InvitationView{TableID: a.ID, Table: inv.Table, Code: inv.Code, ExpiresAt: inv.ExpiresAt, QR: qrRows(inv.Code)}
		c.Model.Invitation = c.invitation
		return nil
	case "table-seat":
		_, err := c.Client.SeatTable(ctx, a.ID, a.Agent)
		return err
	}
	v, err := c.Client.ShowTable(ctx, a.ID)
	if err != nil {
		return err
	}
	if host := v.Role == "host"; host != (a.Action == "table-close") {
		return errors.New("this table changed; refresh the list")
	}
	if a.Action == "table-close" {
		if !ask(ui, closeTableSheet(v)) {
			return nil
		}
		_, err = c.Client.CloseTable(ctx, v.ID)
		return err
	}
	if !ask(ui, leaveTableSheet(v)) {
		return nil
	}
	left, err := c.Client.LeaveTable(ctx, v.ID)
	if err == nil && !left.Told {
		err = fmt.Errorf("you left %q on this Mac, but its host was not told: %s", left.Name, left.Error)
	}
	return err
}

// groupFingerprint is a fingerprint in blocks of four: "3f9a 21c0 ...".
func groupFingerprint(f string) string {
	var parts []string
	for len(f) > 4 {
		parts, f = append(parts, f[:4]), f[4:]
	}
	return strings.Join(append(parts, f), " ")
}

// liveInvitation is the invitation view while its code works.
func (c *Controller) liveInvitation(now time.Time) *InvitationView {
	if c.invitation == nil {
		return nil
	}
	if at, err := time.Parse(time.RFC3339Nano, c.invitation.ExpiresAt); err != nil || !now.Before(at) {
		c.invitation = nil
	}
	return c.invitation
}

// person is the default name at a table: the account's; tests replace it.
func (c *Controller) person() string {
	if c.tablePerson != nil {
		return c.tablePerson()
	}
	return service.PersonName()
}
