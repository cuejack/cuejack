package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	tables "github.com/cuejack/cuejack/internal/table"
)

func init() {
	register(
		command{"table", "list", "Show this Cuejack's table identity (owner key fingerprint, relay) and its tables", tableList},
		command{"table", "create", "Make a table you host (NAME, --as, --temporary --expires DURATION)", tableCreate},
		command{"table", "invite", "Make an invitation code to a table you host (TABLE, --once or --reusable, --expires DURATION)", tableInvite},
		command{"table", "join", "Show the table a code invites to; join it with --yes (CODE, --as, --yes)", tableJoin},
		command{"table", "show", "Show a table: host, players, who is connected now, seated sessions, last messages, invitations (TABLE)", tableShow},
		command{"table", "add", "Seat one of your sessions at a table: its agent can talk to the table's other agents (TABLE AGENT)", tableAdd},
		command{"table", "remove", "Take one of your sessions off a table (TABLE AGENT)", tableRemove},
		command{"table", "kick", "Remove a player from a table you host and end its connection (TABLE, --player)", tableKick},
		command{"table", "leave", "Leave a table you joined; its records here are deleted (TABLE)", tableLeave},
		command{"table", "close", "Break up a table you host now; every record of it is deleted here and at each connected player (TABLE)", tableClose},
	)
}

// parseDuration reads a duration such as 90m, 12h or 7d.
func parseDuration(flag, s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	var d time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil {
			return 0, fmt.Errorf("--%s takes a duration such as 90m, 12h or 7d, not %q", flag, s)
		}
		d = time.Duration(n) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return 0, fmt.Errorf("--%s takes a duration such as 90m, 12h or 7d, not %q", flag, s)
		}
	}
	if d < tables.MinDuration || d > tables.MaxDuration {
		return 0, fmt.Errorf("--%s is 1h to 30d", flag)
	}
	return int64(d / time.Second), nil
}

func asFlag(f *flags) *string {
	return f.String("as", service.PersonName(), "your name at the table, which the other people see (default: this account's name)")
}

func tableList(ctx context.Context, e *env, args []string) error {
	f := e.flags("table list", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Tables(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		printIdentity(w, out.Identity)
		if len(out.Tables) == 0 {
			fmt.Fprintln(w, "no tables")
			return
		}
		fmt.Fprintln(w)
		tw := table(w, "TABLE", "NAME", "ROLE", "HOST", "PLAYERS", "ENDS")
		for _, t := range out.Tables {
			connected := 0
			for _, p := range t.Players {
				if p.Connected {
					connected++
				}
			}
			row(tw, t.ID, t.Name, t.Role, t.Host.Name+" "+t.Host.Fingerprint, fmt.Sprintf("%d (%d connected)", len(t.Players), connected), ends(t.ExpiresAt))
		}
		tw.Flush()
	})
}

func printIdentity(w io.Writer, id tables.Identity) {
	fmt.Fprintf(w, "owner key fingerprint %s\n", id.Fingerprint)
	fmt.Fprintf(w, "relay %s (the rooms of the tables you host)\n", id.Relay)
}

func ends(at string) string {
	if at == "" {
		return "durable"
	}
	return at
}

func tableCreate(ctx context.Context, e *env, args []string) error {
	f := e.flags("table create", ownerOnly)
	name := f.idFlag("name", "the table's name, 1 to 40 characters")
	as := asFlag(f)
	temporary := f.Bool("temporary", false, "the table breaks up at its end (--expires); every record of it is deleted then")
	expires := f.String("expires", "", "with --temporary: how long the table lasts, 1h to 30d, such as 2h or 7d")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*name, "name"), need(*as, "as")); err != nil {
		return err
	}
	if *temporary != (*expires != "") {
		return errors.New("--temporary and --expires go together: a temporary table needs its duration")
	}
	seconds, err := parseDuration("expires", *expires)
	if err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	v, err := c.CreateTable(ctx, tables.CreateRequest{Name: *name, As: *as, ExpiresSeconds: seconds})
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) {
		fmt.Fprintf(w, "table %s (%s), you host it as %s, %s\n", v.Name, v.ID, v.Host.Name, endsText(v.ExpiresAt))
		fmt.Fprintf(w, "Invite people with cuejack table invite %s.\n", v.ID)
	})
}

func endsText(at string) string {
	if at == "" {
		return "durable"
	}
	return "breaks up at " + at
}

func tableInvite(ctx context.Context, e *env, args []string) error {
	f := e.flags("table invite", ownerOnly)
	ref := f.idFlag("table", "the table's id or name")
	once := f.Bool("once", false, "the code admits one player (the default)")
	reusable := f.Bool("reusable", false, "the code admits any number of players until it ends")
	expires := f.String("expires", "", "how long the code works, 1h to 30d (default 24h, at most until the table's end)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "table"); err != nil {
		return err
	}
	if *once && *reusable {
		return errors.New("give --once or --reusable, not both")
	}
	seconds, err := parseDuration("expires", *expires)
	if err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	inv, err := c.InviteTable(ctx, *ref, service.TableInviteRequest{Reusable: *reusable, ExpiresSeconds: seconds})
	if err != nil {
		return err
	}
	return f.print(inv, func(w io.Writer) {
		fmt.Fprintf(w, "code %s\n", inv.Code)
		uses := "admits one player"
		if inv.Reusable {
			uses = "admits any number of players"
		}
		fmt.Fprintf(w, "It %s until %s. The code is a password: give it only to the people you invite.\n", uses, inv.ExpiresAt)
		fmt.Fprintln(w, "They run cuejack table join CODE.")
	})
}

func tableJoin(ctx context.Context, e *env, args []string) error {
	f := e.flags("table join", ownerOnly)
	code := f.idFlag("code", "the code that table invite printed")
	as := asFlag(f)
	yes := f.Bool("yes", false, "join now; without it the table, its host and players are shown and nothing is joined")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*code, "code"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	if !*yes {
		v, err := c.PreviewTable(ctx, *code)
		if err != nil {
			return err
		}
		return f.print(v, func(w io.Writer) {
			printTable(w, v)
			fmt.Fprintln(w, "Check the host's fingerprint with the host. Nothing was joined. To join, run the same command with --yes.")
		})
	}
	if err := need(*as, "as"); err != nil {
		return err
	}
	v, err := c.JoinTable(ctx, tables.JoinRequest{Code: *code, As: *as})
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) {
		printTable(w, v)
		fmt.Fprintln(w, "Joined. This Cuejack stays connected to the host while its daemon runs.")
	})
}

func connectedText(p tables.Person) string {
	switch {
	case p.You:
		return "you"
	case p.Connected:
		return "connected"
	}
	return "not connected"
}

func printTable(w io.Writer, v tables.View) {
	fmt.Fprintf(w, "table %s (%s), %s\n", v.Name, v.ID, endsText(v.ExpiresAt))
	fmt.Fprintf(w, "host %s, fingerprint %s, %s\n", v.Host.Name, v.Host.Fingerprint, connectedText(v.Host))
	if v.Link != nil {
		state := "connecting"
		if v.Link.Connected {
			state = "connected since " + v.Link.Since
		}
		if v.Link.Error != "" && !v.Link.Connected {
			state += " (last error: " + v.Link.Error + ")"
		}
		if v.Role == "host" {
			// The host's link is its table's room at the relay.
			if v.Link.Connected {
				state = "open since " + v.Link.Since
			}
			fmt.Fprintf(w, "room at the relay: %s\n", state)
		} else {
			fmt.Fprintf(w, "link to the host: %s\n", state)
		}
	}
	if len(v.Players) == 0 {
		fmt.Fprintln(w, "no players")
	} else {
		tw := table(w, "PLAYER", "FINGERPRINT", "NOW")
		for _, p := range v.Players {
			row(tw, p.Name, p.Fingerprint, connectedText(p))
		}
		tw.Flush()
	}
	if v.Seats != nil {
		if len(v.Seats) == 0 {
			fmt.Fprintln(w, "no seated sessions; seat one with cuejack table add TABLE AGENT")
		} else {
			tw := table(w, "SEAT", "NAME", "PERSON", "HARNESS", "NOW")
			for _, s := range v.Seats {
				person := s.Person
				if s.You {
					person += " (you)"
				}
				row(tw, s.Handle, string(s.Name), person, s.Harness, s.Presence)
			}
			tw.Flush()
		}
	}
	if len(v.Messages) > 0 {
		fmt.Fprintln(w, "last messages:")
		for _, m := range v.Messages {
			fmt.Fprintf(w, "  %s %s -> %s (%s): %s\n", m.At, m.From, m.To, m.State, m.Text)
		}
	}
	for _, i := range v.Invitations {
		uses := "once"
		if i.Reusable {
			uses = fmt.Sprintf("reusable, used %d times", i.Uses)
		}
		fmt.Fprintf(w, "invitation %s: %s, until %s\n", i.ID, uses, i.ExpiresAt)
	}
}

func tableShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("table show", ownerOnly)
	ref := f.idFlag("table", "the table's id or name")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "table"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	v, err := c.ShowTable(ctx, *ref)
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) { printTable(w, v) })
}

func tableKick(ctx context.Context, e *env, args []string) error {
	f := e.flags("table kick", ownerOnly)
	ref := f.idFlag("table", "the table's id or name")
	player := f.String("player", "", "the player's name or fingerprint")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*ref, "table"), need(*player, "player")); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	v, err := c.KickTable(ctx, *ref, *player)
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) {
		fmt.Fprintf(w, "%s is no longer at table %s and no invitation admits them to it again; your other invitations still work.\n", *player, v.Name)
	})
}

func tableLeave(ctx context.Context, e *env, args []string) error {
	f := e.flags("table leave", ownerOnly)
	ref := f.idFlag("table", "the table's id or name")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "table"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.LeaveTable(ctx, *ref)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		fmt.Fprintf(w, "You left table %s; its records here are deleted.\n", out.Name)
		if !out.Told {
			fmt.Fprintf(w, "The host was not told (%s): it still lists you until it removes you or the table ends.\n", out.Error)
		}
	})
}

func tableClose(ctx context.Context, e *env, args []string) error {
	f := e.flags("table close", ownerOnly)
	ref := f.idFlag("table", "the table's id or name")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "table"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	v, err := c.CloseTable(ctx, *ref)
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) {
		fmt.Fprintf(w, "Table %s broke up: its roster and invitations are deleted, and connected players delete their copies.\n", v.Name)
	})
}

func tableSeat(ctx context.Context, e *env, args []string, off bool) error {
	verb := "add"
	if off {
		verb = "remove"
	}
	f := e.flags("table "+verb, ownerOnly)
	ref := f.idFlag("table", "the table's id or name")
	agent := f.idFlag("agent", "the session's roster handle (cuejack agent list shows them)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*ref, "table"), need(*agent, "agent")); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	var v tables.View
	var err error
	if off {
		v, err = c.UnseatTable(ctx, *ref, *agent)
	} else {
		v, err = c.SeatTable(ctx, *ref, *agent)
	}
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) {
		if off {
			fmt.Fprintf(w, "%s is off table %s. Its messages stay until the table ends.\n", *agent, v.Name)
		} else {
			fmt.Fprintf(w, "%s is seated at table %s. The table sees its name, harness and whether it is idle, working or offline, nothing more.\n", *agent, v.Name)
		}
		printTable(w, v)
	})
}

func tableAdd(ctx context.Context, e *env, args []string) error {
	return tableSeat(ctx, e, args, false)
}

func tableRemove(ctx context.Context, e *env, args []string) error {
	return tableSeat(ctx, e, args, true)
}
