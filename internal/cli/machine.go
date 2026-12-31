package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(
		command{"machine", "invite", "Make a one-time code (10 minutes) that lets another machine pair with this one (--name, --project DIR, --no-view; no project is view only); the code names this machine's federation room at its relay", machineInvite},
		command{"machine", "add", "Pair with the machine whose code you give, both ways; shows the code's details until you add --yes (CODE, --name, --project DIR)", machineAdd},
		command{"machine", "list", "Show this machine's federation identity, the machines it granted and the machines it paired with", machineList},
		command{"machine", "display-name", "Set the name the menu bar shows for this machine or a paired one (NAME, --machine, --clear); presentation only, pairing names do not change", machineDisplayName},
		command{"machine", "address", "Show or change the direct addresses you type for a paired machine (NAME, --add URL, --remove URL); they race before the addresses it advertises, from the next channel on", machineAddress},
		command{"machine", "revoke", "Revoke a machine grant for good and end the pairing with that machine both ways (GRANT or NAME)", machineRevoke},
		command{"machine", "remove", "End a pairing both ways: revoke this machine's grant to it and delete the credential (NAME or PAIRING)", machineRemove},
		command{"machine", "release", "End the quarantine of a declared restore", machineRelease},
		command{"machine", "use-mine", "Set a setting that sync changed back to this machine's value, on every paired machine (KEY, as machine list shows it)", machineUseMine},
		command{"machine", "dismiss", "Remove a setting that sync changed from the list; its value stays (KEY, as machine list shows it)", machineDismiss},
		command{"admin", "restore", "With the daemon stopped, put a ledger backup back (BACKUP), or declare one put back by other means (--declare); federation stays in quarantine until machine release", adminRestore},
	)
}

func machineInvite(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine invite", ownerOnly)
	name := f.String("name", "", "what this machine calls the invited one, such as mini")
	var projects list
	f.Var(&projects, "project", "a directory on this machine the invited one may delegate in (repeatable; default: none, view only)")
	noView := f.Bool("no-view", false, "do not let the invited machine read this machine's tasks and agents")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*name, "name"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	inv, err := c.InviteMachine(ctx, service.InviteRequest{Name: *name, Projects: projects, NoView: *noView})
	if err != nil {
		return err
	}
	return f.print(inv, func(w io.Writer) {
		fmt.Fprintf(w, "code %s\n", inv.Code)
		fmt.Fprintf(w, "for %s through %s, valid until %s\n", inv.Name, inv.Relay, inv.ExpiresAt)
		for _, p := range inv.Scopes.Projects {
			fmt.Fprintf(w, "project %s\n", p)
		}
		if inv.Scopes.View {
			fmt.Fprintf(w, "view: %s may read every task and agent on this machine\n", inv.Name)
		}
		fmt.Fprintln(w, "The code is a password and works once. Run cuejack machine add CODE on the other machine.")
	})
}

func machineAdd(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine add", ownerOnly)
	code := f.idFlag("code", "the code that machine invite printed")
	name := f.String("name", "", "what this machine calls the other one (default: the name in the code)")
	yes := f.Bool("yes", false, "pair now; without it the code's details are shown and nothing is sent")
	var projects list
	f.Var(&projects, "project", "a directory on this machine the other one may delegate in (repeatable; default: none, view only)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*code, "code"); err != nil {
		return err
	}
	parsed, err := federation.ParseCode(*code)
	if err != nil {
		return err
	}
	if !*yes {
		fmt.Fprintf(e.stdout, "machine %s (%s) through %s\n", parsed.Name, parsed.MachineID, parsed.Relay)
		for _, p := range parsed.Projects {
			fmt.Fprintf(e.stdout, "project %s\n", p)
		}
		if parsed.View {
			fmt.Fprintln(e.stdout, "view: this machine may read every task and agent on that machine")
		}
		fmt.Fprintln(e.stdout, "That machine pairs back with the view scope of this machine", map[bool]string{true: "and no project.", false: "and the projects you give."}[len(projects) == 0])
		fmt.Fprintln(e.stdout, "Nothing was sent. To pair, run the same command with --yes.")
		return nil
	}
	c := f.client()
	defer c.Close()
	m, err := c.AddMachine(ctx, service.AddMachineRequest{Code: *code, Name: *name, Projects: projects})
	if err != nil {
		return err
	}
	return f.print(m, func(w io.Writer) {
		fmt.Fprintf(w, "machine %s (%s): %s", m.Name, m.MachineID, m.State)
		if m.Reason != "" {
			fmt.Fprintf(w, " (%s)", m.Reason)
		}
		fmt.Fprintln(w)
		if m.State == "failed" {
			fmt.Fprintln(w, "Ask that machine's owner for a new code.")
		}
		if m.State == "active" {
			fmt.Fprintln(w, "That machine is asked to pair back in the background; cuejack machine list shows the direction.")
		}
	})
}

func machineList(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine list", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Machines(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		id := out.Identity
		fmt.Fprintf(w, "this machine %s (%s), history %s\n", id.MachineID, id.DisplayName, id.Epoch)
		if id.Pin != "" {
			fmt.Fprintf(w, "Mac key %s\n", id.Pin)
		}
		if id.RestoredAt != "" {
			fmt.Fprintf(w, "QUARANTINE: the ledger was restored at %s; run cuejack machine release when its links may work again\n", id.RestoredAt)
		}
		if len(out.Granted) > 0 {
			fmt.Fprintln(w)
			tw := table(w, "GRANT", "NAME", "MACHINE", "STATE", "PROJECTS", "VIEW", "LAST USED")
			for _, g := range out.Granted {
				state := "active"
				if g.RevokedAt != "" {
					state = "revoked " + g.RevokedAt
				}
				row(tw, g.ID, g.Name, g.MachineID, state, strings.Join(g.Scopes.Projects, " "), fmt.Sprint(g.Scopes.View), orDash(g.UsedAt))
			}
			tw.Flush()
		}
		if len(out.Paired) > 0 {
			fmt.Fprintln(w)
			tw := table(w, "PAIRING", "NAME", "DISPLAY NAME", "MACHINE", "RELAY", "STATE", "DIRECTION", "LAST ERROR")
			for _, m := range out.Paired {
				state := m.State
				if m.Reason != "" {
					state += " (" + m.Reason + ")"
				}
				row(tw, m.PairingID, m.Name, m.DisplayName, m.MachineID, relayOf(m.Address), state, orDash(m.Direction), orDash(firstLine(m.LastError)))
			}
			tw.Flush()
			for _, m := range out.Paired {
				if m.FilesWait != nil {
					fmt.Fprintf(w, "%s: %s\n", m.Name, m.FilesWait.Text)
				}
			}
			for _, m := range out.Paired {
				if m.Why != "" {
					fmt.Fprintf(w, "%s: %s: %s\n", m.Name, m.Direction, m.Why)
				}
			}
			for _, m := range out.Paired {
				if len(m.TypedAddresses)+len(m.LearnedAddresses) > 0 {
					fmt.Fprintf(w, "%s: addresses: typed %s; learned %s\n", m.Name, addressList(typedTexts(m.TypedAddresses, m.UnusableAddresses)), addressList(m.LearnedAddresses))
				}
			}
			for _, m := range out.Paired {
				if m.OwnerSync != nil {
					fmt.Fprintf(w, "%s: owner settings %s\n", m.Name, m.OwnerSync.Text)
				}
			}
		}
		ownerConflicts(w, out.OwnerConflicts)
	})
}

// relayOf is the relay of a pairing's room URL; an address of the TLS
// transport stays as it is.
func relayOf(address string) string {
	base, _, _ := strings.Cut(address, "/v1/table/")
	return base
}

// ownerConflicts lists the settings that sync changed, with
// the key that use-mine and dismiss take.
func ownerConflicts(w io.Writer, conflicts []service.OwnerConflict) {
	if len(conflicts) == 0 {
		return
	}
	noun := "settings"
	if len(conflicts) == 1 {
		noun = "setting"
	}
	fmt.Fprintf(w, "\n%d %s changed by sync (cuejack machine use-mine KEY or dismiss KEY):\n", len(conflicts), noun)
	for _, c := range conflicts {
		fmt.Fprintf(w, "%s: %s -> %s from %s at %s (%s)\n", c.Setting, ownerValue(c.Mine), ownerValue(c.Theirs), c.From, c.At, c.Key)
	}
}

func machineDisplayName(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine display-name", ownerOnly)
	name := f.idFlag("name", "the display name: 1 to 40 characters on one line")
	machine := f.String("machine", "", "a pairing name, pairing id or machine id from machine list (default: this machine)")
	clear := f.Bool("clear", false, "clear the display name: this machine shows its host name, a paired one its pairing name")
	if err := f.parse(args); err != nil {
		return err
	}
	if (*name == "") == !*clear {
		return fmt.Errorf("give either a name or --clear")
	}
	c := f.client()
	defer c.Close()
	out, err := c.SetMachineName(ctx, service.MachineNameRequest{Machine: *machine, Name: *name})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		how := "its name now"
		if !out.Set {
			how = "the default name"
		}
		fmt.Fprintf(w, "machine %s shows as %q (%s)\n", out.MachineID, out.DisplayName, how)
	})
}

// machineAddress shows or changes the typed direct addresses of a paired
// machine.
func machineAddress(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine address", ownerOnly)
	ref := f.idFlag("machine", "the machine name or pairing id")
	add := f.String("add", "", "an address to add at the end: wss://host or wss://host:port")
	dial := f.String("dial", "", "with --add: the IP address to connect to in place of the address's name")
	remove := f.String("remove", "", "an address to remove")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "machine"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.MachineAddress(ctx, *ref, service.MachineAddressRequest{Add: *add, Dial: *dial, Remove: *remove})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		fmt.Fprintf(w, "machine %s: typed addresses (%d of %d), tried first in this order:\n", out.Name, len(out.Typed), task.MaxTyped)
		for _, a := range typedTexts(out.Typed, out.Unusable) {
			fmt.Fprintf(w, "  %s\n", a)
		}
		if len(out.Unusable) > 0 {
			fmt.Fprintln(w, "An entry marked (not valid) is not an address and is never tried. Remove it with --remove and its text.")
		}
		fmt.Fprintf(w, "learned addresses: %s\n", addressList(out.Learned))
		if p := out.PinChange; p != nil && p.To == "" {
			fmt.Fprintf(w, "Removed the dial IP %s of %s: it connects by its name now.\n", p.From, p.URL)
		} else if p != nil {
			fmt.Fprintf(w, "Replaced the dial IP %s of %s with %s.\n", p.From, p.URL, p.To)
		}
		if *add != "" || *remove != "" {
			fmt.Fprintln(w, "The change applies when the next channel to the machine opens. A live channel keeps its route.")
		}
	})
}

// typedTexts is the typed addresses as shown.
func typedTexts(typed []federation.TypedAddress, unusable []string) []string {
	out := make([]string, len(typed))
	for i, a := range typed {
		out[i] = a.URL
		if a.Dial != "" {
			out[i] += " (dial " + a.Dial + ")"
		}
		if slices.Contains(unusable, a.URL) {
			out[i] += " (not valid)"
		}
	}
	return out
}

// addressList is a list of addresses on one line; none is "none".
func addressList(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}

func machineRevoke(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine revoke", ownerOnly)
	ref := f.idFlag("grant", "the grant id, or the name of one active machine grant")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "grant"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	g, err := c.RevokeMachine(ctx, *ref)
	if err != nil {
		return err
	}
	return f.print(g, func(w io.Writer) {
		fmt.Fprintf(w, "grant %s (%s) revoked at %s; its next request is refused, which ends that machine's side too. This machine's pairing with it is removed. Work it started keeps running.\n", g.ID, g.Name, g.RevokedAt)
	})
}

func machineRemove(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine remove", ownerOnly)
	ref := f.idFlag("machine", "the machine name or pairing id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "machine"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	m, err := c.RemoveMachine(ctx, *ref)
	if err != nil {
		return err
	}
	return f.print(m, func(w io.Writer) {
		fmt.Fprintf(w, "machine %s (pairing %s) removed; its credential is deleted and this machine's grant to it is revoked. Its next call is refused, which ends its side too.\n", m.Name, m.PairingID)
	})
}

func machineRelease(ctx context.Context, e *env, args []string) error {
	f := e.flags("machine release", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	id, err := c.ReleaseRestore(ctx)
	if err != nil {
		return err
	}
	return f.print(id, func(w io.Writer) {
		fmt.Fprintf(w, "quarantine ended; this machine's history is %s\n", id.Epoch)
	})
}

func machineUseMine(ctx context.Context, e *env, args []string) error {
	return machineConflict(ctx, e, args, "machine use-mine", true)
}

func machineDismiss(ctx context.Context, e *env, args []string) error {
	return machineConflict(ctx, e, args, "machine dismiss", false)
}

// machineConflict ends one entry of the settings that sync changed.
func machineConflict(ctx context.Context, e *env, args []string, name string, useMine bool) error {
	f := e.flags(name, ownerOnly)
	key := f.idFlag("key", "the setting's key, as machine list shows it")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*key, "key"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.ResolveOwnerConflict(ctx, service.OwnerConflictRequest{Key: *key, UseMine: useMine})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if useMine {
			fmt.Fprintln(w, "this machine's value is set again; paired machines take it at their next sync")
		} else {
			fmt.Fprintln(w, "dismissed; the value stays")
		}
		ownerConflicts(w, out.OwnerConflicts)
	})
}

// ownerValue shows an owner setting's value; none is the default.
func ownerValue(raw json.RawMessage) string {
	if raw == nil {
		return "(not set)"
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strconv.Quote(text)
	}
	return string(raw)
}

// adminRestore works on the state directory with the daemon stopped.
func adminRestore(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin restore", unscoped)
	backup := f.idFlag("backup", "the ledger backup file to put back")
	declare := f.Bool("declare", false, "declare that the current ledger was put back by other means")
	if err := f.parse(args); err != nil {
		return err
	}
	if (*backup == "") == !*declare {
		return fmt.Errorf("give either a backup file or --declare")
	}
	restore := func() (task.Identity, error) {
		if *declare {
			return local.DeclareRestore(ctx, e.dir)
		}
		return local.Restore(ctx, e.dir, *backup)
	}
	id, err := restore()
	if err != nil {
		return err
	}
	out := service.MachineIdentity{MachineID: id.MachineID, Epoch: id.Epoch, RestoredAt: id.RestoredAt}
	return f.print(out, func(w io.Writer) {
		fmt.Fprintln(w, "restore declared: federation is in quarantine with a new history; requests of the old history are refused.")
		fmt.Fprintln(w, "Start the daemon, check its work, then run cuejack machine release.")
	})
}
