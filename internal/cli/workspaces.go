package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/worktree"
)

func init() {
	register(
		command{"workspace", "create", "Create a workspace to delegate agents into (NAME, any language; --cwd, --branch, --base, --no-worktree, --key)", workspaceCreate},
		command{"workspace", "list", "List workspaces (--all adds removed and closed ones)", workspaceList},
		command{"workspace", "show", "Read one workspace (WORKSPACE: id, name or display name)", workspaceShow},
		command{"workspace", "close", "Close a workspace no open context uses (WORKSPACE; owner: --force)", workspaceClose},
	)
}

func workspaceCreate(ctx context.Context, e *env, args []string) error {
	f := e.flags("workspace create", agentOrOwner)
	name := f.idFlag("name", "display name, in any language")
	cwd := f.String("cwd", "", "the repository to branch from, or the directory itself with --no-worktree or outside git (default: the current directory)")
	branch := f.String("branch", "", "git branch to create (default: cuejack/ and the name's slug)")
	base := f.String("base", "", "branch or commit the worktree starts from (default: the repository's default base, else cwd's current branch)")
	noWorktree := f.Bool("no-worktree", false, "use cwd itself, not a new git worktree (the default outside git)")
	key := f.String("key", "", "request key; without one, the same request within 10 minutes returns the original")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*name, "name"); err != nil {
		return err
	}
	if *cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		*cwd = wd
	}
	in := service.WorkspaceCreateRequest{Originator: f.originator, Key: *key, Name: *name, Cwd: *cwd, Branch: *branch, Base: *base}
	if *noWorktree {
		in.Worktree = new(bool)
	}
	c := f.client()
	defer c.Close()
	out, err := c.CreateWorkspace(ctx, in)
	if err != nil {
		return recoverable(e, err, *key, "workspace")
	}
	return f.print(out, func(w io.Writer) {
		showWorkspace(w, out.Workspace)
		fmt.Fprintf(w, "key %s\n", out.Key)
		deduplicated(w, out.Deduplicated, "workspace")
	})
}

func workspaceList(ctx context.Context, e *env, args []string) error {
	f := e.flags("workspace list", agentOrOwner)
	all := f.Bool("all", false, "also removed and closed workspaces")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Workspaces(ctx, service.WorkspacesQuery{Originator: f.originator, All: *all})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		if len(out.Workspaces) == 0 {
			fmt.Fprintln(w, "no workspaces")
		} else {
			tw := table(w, "ID", "NAME", "KIND", "STATE", "BRANCH", "CONTEXTS", "PATH")
			for _, ws := range out.Workspaces {
				row(tw, ws.ID, workspaceName(ws), ws.Kind, ws.State, cmp.Or(ws.Branch, "-"), contexts(ws), oneSafeLine(ws.Path))
			}
			tw.Flush()
		}
		showUntracked(w, out.Untracked, out.UntrackedCut)
	})
}

// showUntracked prints the entries no workspace names and the read's cut.
// It offers no command: the owner decides.
func showUntracked(w io.Writer, list []service.Untracked, cut string) {
	if len(list) > 0 {
		fmt.Fprintln(w, "\nuntracked: no workspace names these; Cuejack does not remove them")
	}
	for _, u := range list {
		fmt.Fprintln(w, untrackedLine(u))
	}
	if cut != "" {
		fmt.Fprintf(w, "untracked: the read is incomplete: %s\n", oneSafeLine(cut))
	}
}

// untrackedLine is one entry's facts. A path keeps its bytes: one that
// one safe line would change is printed quoted.
func untrackedLine(u service.Untracked) string {
	path := u.Path
	if oneSafeLine(path) != path {
		path = strconv.Quote(path)
	}
	if u.Unreadable != "" {
		return path + "  unreadable: " + oneSafeLine(u.Unreadable)
	}
	size := sizeText(u.Size)
	if u.SizeNote != "" {
		size = ">= " + size + " (" + oneSafeLine(u.SizeNote) + ")"
	}
	facts := []string{u.Kind, size}
	if !u.ChangedAt.IsZero() {
		facts = append(facts, "changed "+u.ChangedAt.Local().Format("2006-01-02 15:04"))
	}
	switch u.Worktree {
	case worktree.Yes:
		facts = append(facts, "git worktree of "+oneSafeLine(u.Repository))
		switch {
		case u.Detached:
			facts = append(facts, "detached HEAD")
		default:
			facts = append(facts, "branch "+oneSafeLine(u.Branch))
		}
		if u.Locked {
			facts = append(facts, "locked")
		}
		facts = append(facts, fact("merged into "+cmp.Or(oneSafeLine(u.Base), "the base"), u.Merged, u.MergedNote),
			fact("clean", u.Clean, u.CleanNote))
	case worktree.No:
		facts = append(facts, "not a git worktree")
	default:
		facts = append(facts, fact("git worktree", worktree.Unknown, u.WorktreeNote))
	}
	return path + "  " + strings.Join(facts, ", ")
}

// fact is "name: yes", "name: no" or "name: unknown (why)".
func fact(name string, f worktree.Fact, note string) string {
	if f == worktree.Unknown && note != "" {
		return name + ": unknown (" + oneSafeLine(note) + ")"
	}
	return name + ": " + string(cmp.Or(f, worktree.Unknown))
}

func workspaceShow(ctx context.Context, e *env, args []string) error {
	f := e.flags("workspace show", agentOrOwner)
	ref := f.idFlag("workspace", "workspace id, name or display name")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "workspace"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Workspace(ctx, *ref, service.OriginatorRequest{Originator: f.originator})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { showWorkspace(w, out) })
}

func workspaceClose(ctx context.Context, e *env, args []string) error {
	f := e.flags("workspace close", agentOrOwner)
	ref := f.idFlag("workspace", "workspace id, name or display name")
	force := f.Bool("force", false, "owner: remove a kept worktree with the work it keeps (its branch stays unless the base has it)")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*ref, "workspace"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.CloseWorkspace(ctx, *ref, service.WorkspaceCloseRequest{Originator: f.originator, Force: *force})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		showWorkspace(w, out)
		switch {
		case len(out.Others) > 0:
		case out.Force:
			fmt.Fprintln(w, "removal forced: the daemon removes it soon, unless a session opens in it")
		case out.State == "pending" || out.State == "ready" || out.State == "cleaning":
			fmt.Fprintln(w, "cleanup when its sessions have ended")
		}
	})
}

// workspaceName is a workspace's display name with its name (slug).
func workspaceName(ws service.Workspace) string {
	if ws.Title == "" || ws.Title == ws.Name {
		return oneSafeLine(ws.Name)
	}
	return firstLine(oneSafeLine(ws.Title)) + " (" + oneSafeLine(ws.Name) + ")"
}

// contexts is how many open contexts use a workspace, of how many ever did.
func contexts(ws service.Workspace) string {
	return strconv.Itoa(len(ws.Others)) + "/" + strconv.Itoa(ws.Contexts)
}

func showWorkspace(w io.Writer, ws service.Workspace) {
	fmt.Fprintf(w, "workspace %s  %s  %s  %s%s\n", ws.ID, workspaceName(ws), ws.Kind, ws.State, directoryWhy(ws.DirectoryWhy))
	fmt.Fprintf(w, "path %s\n", oneSafeLine(ws.Path))
	if ws.Branch != "" {
		fmt.Fprintf(w, "branch %s from %s (%s)%s\n", oneSafeLine(ws.Branch), oneSafeLine(ws.Base), shortCommit(ws.BaseCommit), baseSource(ws.BaseSource))
	}
	if ws.Detail != "" {
		fmt.Fprintf(w, "detail %s\n", oneSafeLine(ws.Detail))
	}
	if n := ws.CleanupNow; n != nil && len(n.Sessions) > 0 {
		fmt.Fprintf(w, "a session is open in it now: %s\n", oneSafeLine(worktree.SessionAdvice(n.Sessions)))
	}
	if ws.Setup != "" {
		fmt.Fprintf(w, "setup %s\n", oneSafeLine(ws.Setup))
	}
	if len(ws.Others) > 0 {
		fmt.Fprintf(w, "used by %s\n", strings.Join(ws.Others, ", "))
	}
	if ws.CreatedBy != "" {
		fmt.Fprintf(w, "created by %s\n", oneSafeLine(ws.CreatedBy))
	}
}

// sizeText is a byte count in kB, MB or GB (powers of 1000).
func sizeText(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f kB", float64(n)/1e3)
}
