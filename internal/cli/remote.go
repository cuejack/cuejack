package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/cuejack/cuejack/internal/service"
)

func init() {
	register(
		command{"remote", "grant", "Grant one application access to the remote MCP endpoint and print its token once (--name)", remoteGrant},
		command{"remote", "list", "List the grants of the remote MCP endpoint", remoteList},
		command{"remote", "revoke", "Revoke a grant for good: its token stops and its conversations leave (GRANT)", remoteRevoke},
		command{"remote", "connections", "List the agents' connection requests that wait for you", remoteConnections},
		command{"remote", "approve", "Approve an agent's connection request by the code its browser page shows (CODE; --all-macs, --risky)", remoteApprove},
		command{"remote", "deny", "Deny an agent's connection request (CODE)", remoteDeny},
		command{"remote", "scope", "Change what a connected agent can do (GRANT; --all-macs on|off, --risky ask|agents|never)", remoteScope},
	)
}

const riskyUsage = "Risky steps: ask (approvals go to you; no mode that skips them), agents (the default: it answers its executors' approvals; no mode that skips them), never (modes that skip approvals are allowed)"

func remoteConnections(ctx context.Context, e *env, args []string) error {
	f := e.flags("remote connections", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Connections(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if len(out.Connections) == 0 {
			fmt.Fprintln(w, "no connection requests wait")
			return
		}
		tw := table(w, "CODE", "CLIENT", "ANSWER TO", "EXPIRES")
		for _, k := range out.Connections {
			row(tw, k.Code, safeText(k.Client), orDash(safeText(k.ClientHost)), k.ExpiresAt)
		}
		tw.Flush()
		fmt.Fprintln(w, "Compare the code with the browser page, then run cuejack remote approve CODE or deny CODE.")
	})
}

func remoteApprove(ctx context.Context, e *env, args []string) error {
	return remoteDecide(ctx, e, args, true)
}

func remoteDeny(ctx context.Context, e *env, args []string) error {
	return remoteDecide(ctx, e, args, false)
}

func remoteDecide(ctx context.Context, e *env, args []string, approve bool) error {
	name := "remote deny"
	if approve {
		name = "remote approve"
	}
	f := e.flags(name, ownerOnly)
	code := f.idFlag("code", "the code the browser page shows, such as K7Q-49M")
	var allMacs *bool
	var risky *string
	if approve {
		allMacs = f.Bool("all-macs", true, "let it delegate to and reach your paired Macs; --all-macs=false keeps it on this computer")
		risky = f.String("risky", "agents", riskyUsage)
	}
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*code, "code"); err != nil {
		return err
	}
	in := service.ConnectionDecision{Approve: approve}
	if approve {
		in.AllMacs, in.Risky = allMacs, *risky
	}
	c := f.client()
	defer c.Close()
	k, err := c.DecideConnection(ctx, *code, in)
	if err != nil {
		return err
	}
	return f.print(k, func(w io.Writer) {
		if !approve {
			fmt.Fprintf(w, "denied %s (%s); its browser page says so\n", k.Code, safeText(k.Client))
			return
		}
		fmt.Fprintf(w, "approved %s (%s): %s\n", k.Code, safeText(k.Client), scopeLine(k.AllMacs, k.Risky))
		fmt.Fprintln(w, "Its browser page continues by itself. cuejack remote list shows the grant once the agent connects.")
	})
}

func remoteScope(ctx context.Context, e *env, args []string) error {
	f := e.flags("remote scope", ownerOnly)
	id := f.idFlag("grant", "the grant id")
	allMacs := f.String("all-macs", "", "on or off: whether it may delegate to and reach your paired Macs")
	risky := f.String("risky", "", riskyUsage)
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "grant"); err != nil {
		return err
	}
	if *allMacs != "" && *allMacs != "on" && *allMacs != "off" {
		return errors.New("--all-macs is on or off")
	}
	if *allMacs == "" && *risky == "" {
		return errors.New("give --all-macs, --risky or both")
	}
	c := f.client()
	defer c.Close()
	list, err := c.Grants(ctx)
	if err != nil {
		return err
	}
	in := service.GrantScopeRequest{}
	found := false
	for _, g := range list.Grants {
		if g.ID == *id {
			in, found = service.GrantScopeRequest{AllMacs: g.AllMacs, Risky: g.Risky}, true
		}
	}
	if !found {
		return errors.New("no grant has the id " + *id + "; cuejack remote list shows them")
	}
	if *allMacs != "" {
		in.AllMacs = *allMacs == "on"
	}
	if *risky != "" {
		in.Risky = *risky
	}
	g, err := c.SetGrantScope(ctx, *id, in)
	if err != nil {
		return err
	}
	return f.print(g, func(w io.Writer) {
		fmt.Fprintf(w, "grant %s (%s): %s\n", g.ID, safeText(g.Name), scopeLine(g.AllMacs, g.Risky))
	})
}

// scopeLine is a grant's scope in a few words.
func scopeLine(allMacs bool, risky string) string {
	macs := "this computer only"
	if allMacs {
		macs = "all my Macs"
	}
	words := map[string]string{"ask": "risky steps: ask me", "agents": "risky steps: its agents decide", "never": "risky steps: never ask"}[risky]
	return macs + ", " + words
}

func remoteGrant(ctx context.Context, e *env, args []string) error {
	f := e.flags("remote grant", ownerOnly)
	name := f.String("name", "", "a name for the application or installation, such as chatgpt-work")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*name, "name"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	g, err := c.CreateGrant(ctx, service.GrantRequest{Name: *name})
	if err != nil {
		return err
	}
	return f.print(g, func(w io.Writer) {
		fmt.Fprintf(w, "grant %s (%s)\n", g.ID, g.Name)
		fmt.Fprintf(w, "token %s\n", g.Token)
		fmt.Fprintln(w, "The token is shown only now; Cuejack keeps only its hash. Send it as Authorization: Bearer.")
	})
}

func remoteList(ctx context.Context, e *env, args []string) error {
	f := e.flags("remote list", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Grants(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if len(out.Grants) == 0 {
			fmt.Fprintln(w, "no grants")
			return
		}
		tw := table(w, "GRANT", "NAME", "STATE", "SCOPE", "CREATED", "LAST USED")
		for _, g := range out.Grants {
			row(tw, g.ID, safeText(g.Name), grantState(g), scopeLine(g.AllMacs, g.Risky), g.CreatedAt, orDash(g.UsedAt))
		}
		tw.Flush()
	})
}

func remoteRevoke(ctx context.Context, e *env, args []string) error {
	f := e.flags("remote revoke", ownerOnly)
	id := f.idFlag("grant", "the grant id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "grant"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	g, err := c.RevokeGrant(ctx, *id)
	if err != nil {
		return err
	}
	return f.print(g, func(w io.Writer) {
		fmt.Fprintf(w, "grant %s (%s) revoked at %s; %d conversation(s) left\n", g.ID, safeText(g.Name), g.RevokedAt, g.Left)
		fmt.Fprintln(w, "Tasks it delegated keep running; cancel them if they must stop.")
	})
}

func grantState(g service.RemoteGrant) string {
	if g.RevokedAt != "" {
		return "revoked " + g.RevokedAt
	}
	return "active"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
