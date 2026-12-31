package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func init() {
	register(
		command{"provider", "list", "List providers (models, efforts, modes, owner limits, when read) and profiles", providerList},
		command{"provider", "usage", "Owner only: each provider account's usage windows and the limits seen (--refresh reads at once)", providerUsage},
		command{"session", "adjust", "Change mode, model, effort or speed from the next turn, which applies and verifies it (--context, --mode, --model, --effort, --speed)", sessionAdjust},
		command{"session", "close", "Close a context and its executor session (CONTEXT)", sessionClose},
		command{"session", "view", "Owner only: each agent session's open tasks and the notices given to it, by harness session id (--session, repeatable; none: every session with something to show)", sessionView},
		command{"session", "handoff", "Owner only: continue a session in a new one: the new session (--to: handle or session id) takes the old one's handle, name, tasks, notices and schedules, and the old one (FROM: handle, name or session id) retires", sessionHandoff},
		command{"session", "purge", "Owner only: delete the harness sessions that closed contexts kept although they asked for deletion (--dry-run)", sessionPurge},
	)
}

func providerList(ctx context.Context, e *env, args []string) error {
	f := e.flags("provider list", unscoped)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	list, err := c.Providers(ctx, "")
	if err != nil {
		return err
	}
	return f.print(list, func(w io.Writer) {
		for _, p := range list.Providers {
			showProvider(w, p)
		}
		if len(list.Profiles) == 0 {
			fmt.Fprintln(w, "no profiles; create one with cuejack profile create NAME")
			return
		}
		tw := table(w, "PROFILE", "PROVIDER", "ENABLED", "AVAILABLE", "PREFILL", "MODE", "STEER", "WITHOUT", "PURPOSE")
		for _, p := range list.Profiles {
			available := yes(p.Available)
			if p.Unavailable != "" {
				available = "no: " + p.Unavailable
			}
			row(tw, p.Name, cmp.Or(p.Provider, "generic"), yes(p.Enabled), available, settings(p.Prefill), oneSafeLine(modeText(p.ResolvedMode)), cmp.Or(p.Steer, "unknown"), cmp.Or(strings.Join(p.Without, ","), "-"), firstLine(p.Purpose))
		}
		tw.Flush()
	})
}

// usageWait bounds how long provider usage waits for reads that still run
// after the first snapshot.
const usageWait = 20 * time.Second

// providerUsage prints each provider account's usage as the daemon last
// read it. It waits up to usageWait for reads still running.
func providerUsage(ctx context.Context, e *env, args []string) error {
	f := e.flags("provider usage", ownerOnly)
	refresh := f.Bool("refresh", false, "read every account now (at most every 30 s)")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Status(ctx, service.StatusRequest{Usage: true, RefreshUsage: *refresh})
	if err != nil {
		return err
	}
	until := time.Now().Add(usageWait)
	for reading(out.Usage) && time.Until(until) > time.Second {
		next, err := c.Status(ctx, service.StatusRequest{Usage: true, Since: out.Revision, Wait: min(time.Until(until), service.MaxStatusWait)})
		if err != nil {
			return err
		}
		out = next
	}
	return f.print(struct {
		Usage  []service.UsageView `json:"usage"`
		Limits []service.LimitView `json:"limits"`
	}{out.Usage, out.Limits}, func(w io.Writer) { showUsage(w, out, time.Now()) })
}

func reading(list []service.UsageView) bool {
	for _, u := range list {
		if u.Reading {
			return true
		}
	}
	return false
}

// showUsage prints one row per provider, account and window, a line for
// an account's plan, credits or why it has no reading, then the limits.
func showUsage(w io.Writer, s service.Status, now time.Time) {
	tw := table(w, "PROVIDER", "ACCOUNT", "WINDOW", "USED", "RESETS", "SOURCE", "AGE")
	var notes []string
	for _, u := range s.Usage {
		account := cmp.Or(u.Account, "default")
		if !u.Supported {
			row(tw, u.Provider, "-", "-", "not supported", "", "", "")
			continue
		}
		name := u.Provider + " " + account
		age := "-"
		if at, err := time.Parse(time.RFC3339, u.ObservedAt); err == nil {
			age = shortAge(now.Sub(at))
			if u.Stale {
				age += " (stale)"
			}
		}
		for _, win := range u.Windows {
			used := fmt.Sprintf("%d%%", win.UsedPercent)
			if win.Reset {
				used = "reset"
			}
			row(tw, u.Provider, oneSafeLine(account), oneSafeLine(win.Title()), used, resetTime(win.ResetsAt, now), oneSafeLine(u.Source), age)
		}
		var detail []string
		switch {
		case u.ObservedAt == "":
			text := service.NoUsageReading
			if u.Reading {
				text += " (reading now)"
			}
			row(tw, u.Provider, oneSafeLine(account), "-", text, "", "", "")
			if why, ok := strings.CutPrefix(u.Error, service.NoUsageReading+": "); ok {
				detail = append(detail, why)
			} else if u.Error != "" && u.Error != service.NoUsageReading {
				detail = append(detail, u.Error)
			}
		case len(u.Windows) == 0:
			row(tw, u.Provider, oneSafeLine(account), "-", "no subscription windows", "", oneSafeLine(u.Source), age)
		}
		if u.Plan != "" {
			detail = append(detail, "plan "+u.Plan)
		}
		if c := u.Credits; c != nil {
			switch {
			case c.Unlimited:
				detail = append(detail, "credits unlimited")
			case c.HasCredits:
				detail = append(detail, "credits "+cmp.Or(c.Balance, "yes"))
			default:
				detail = append(detail, "no credits")
			}
		}
		if u.Reached != "" {
			detail = append(detail, "held: "+u.Reached)
		}
		if u.ObservedAt != "" && u.Error != "" {
			detail = append(detail, "the last read failed: "+u.Error)
		}
		// What happens next is the service's state: when a read may start.
		if u.RetryAt != "" {
			detail = append(detail, "a read can start again at "+resetTime(u.RetryAt, now)+", when usage is asked for")
		}
		if len(detail) > 0 {
			notes = append(notes, name+": "+strings.Join(detail, "; "))
		}
	}
	tw.Flush()
	for _, n := range notes {
		fmt.Fprintln(w, oneSafeLine(n))
	}
	fmt.Fprintln(w, "\nlimits seen by Cuejack")
	if len(s.Limits) == 0 {
		fmt.Fprintln(w, "none")
		return
	}
	for _, l := range s.Limits {
		line := l.Provider + " " + limitLine(l)
		if l.ClearedAt != "" {
			by := l.ClearedBy
			if by == "" {
				by = "joined session " + l.ClearedBySession
			}
			line += "; cleared " + l.ClearedAt + " by " + by
		}
		fmt.Fprintln(w, oneSafeLine(line))
	}
}

// resetTime is a reset time in the viewer's zone: the time today, else
// the day and time; "-" when unknown.
func resetTime(at string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil || t.Unix() <= 0 {
		// Missing, unreadable or the epoch: a source's "no reset time".
		return "-"
	}
	t = t.In(now.Location())
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return t.Format("15:04")
	}
	return t.Format("Mon 2 Jan 15:04")
}

// shortAge is a duration in one unit: 40s, 12m, 3h, 2d.
func shortAge(d time.Duration) string {
	d = max(d, 0)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return fmt.Sprintf("%dd", d/(24*time.Hour))
}

// showProvider prints one provider: availability, the owner's defaults and
// limits, and the adapter's catalog with its source and time.
func showProvider(w io.Writer, p service.ProviderView) {
	state := "available"
	if !p.Available {
		state = "unavailable: " + p.Unavailable
	}
	if p.Derived {
		state += " (adapter from profiles)"
	}
	fmt.Fprintf(w, "provider %s: %s\n", p.Name, oneSafeLine(state))
	tw := table(w)
	o := p.Owner
	row(tw, "  owner defaults", settings(o.Defaults))
	row(tw, "  owner limits", "models "+cmp.Or(strings.Join(o.Models, ","), "any")+"; efforts "+cmp.Or(strings.Join(o.Efforts, ","), "any")+
		"; modes "+cmp.Or(strings.Join(o.Modes, ","), "any"))
	a := p.Adapter
	read := "unknown (never read)"
	switch a.Source {
	case service.SourceAdapter:
		read = "read " + a.ProbedAt + " from " + cmp.Or(a.AdapterVersion, "the adapter")
		if a.HarnessVersion != "" {
			read += ", " + a.HarnessVersion
		}
	case service.SourceSeed:
		read = "seed: the provider plugin's own list, until discovery reads the adapter"
	}
	if a.Stale {
		read += "; stale"
	}
	if a.Refreshing {
		read += "; refreshing now"
	}
	if p.DefaultMode != nil {
		row(tw, "  default mode", oneSafeLine(modeText(p.DefaultMode)))
	}
	if sp := p.Speed; sp.Unsupported != "" {
		row(tw, "  speed", oneSafeLine(sp.Unsupported))
	} else if len(sp.Tiers) > 0 {
		row(tw, "  speed", oneSafeLine("tiers "+strings.Join(sp.Tiers, ",")+"; default "+sp.Default+" ("+sp.Source+")"))
	}
	row(tw, "  adapter", oneSafeLine(read))
	row(tw, "  steer", cmp.Or(p.Steer, "unknown")+" (from the last session's adapter)")
	for _, l := range p.Limits {
		row(tw, "  limit", oneSafeLine(limitLine(l)))
	}
	if u := p.Usage; u != nil {
		row(tw, "  usage", oneSafeLine(usageLine(*u)))
	}
	if a.Error != "" {
		row(tw, "  last error", oneSafeLine(a.Error))
	}
	if a.DefaultModel != "" {
		row(tw, "  default model", oneSafeLine(a.DefaultModel))
	}
	for _, m := range a.Models {
		text := cmp.Or(m.Description, m.Name) + "; efforts " + cmp.Or(strings.Join(m.Efforts, ","), "none")
		if m.Source == service.SourceSession {
			efforts := cmp.Or(strings.Join(m.Efforts, ","), "none")
			if m.Efforts == nil {
				efforts = "unknown"
			}
			text = "from the last session at " + m.OfferedAt + "; " + cmp.Or(m.Description, m.Name) + "; efforts " + efforts
		}
		if p.Speed.Unsupported == "" {
			text += "; speeds " + cmp.Or(strings.Join(m.Speeds, ","), "unknown until discovery")
		}
		row(tw, "  model "+oneSafeLine(m.ID), oneSafeLine(text))
	}
	if n := a.SessionModelsLeftOut; n > 0 {
		row(tw, "  models left out", fmt.Sprintf("%d more that the last session offered", n))
	}
	for _, m := range a.Modes {
		text := cmp.Or(m.Description, m.Name)
		if m.HighPermission {
			text = highPermission + " " + text
		}
		row(tw, "  mode "+oneSafeLine(m.ID), oneSafeLine(text))
	}
	tw.Flush()
}

// limitLine is a provider limit in one line: what, where, its state and
// times, and the harness's words.
func limitLine(l service.LimitView) string {
	text := l.Kind + " (" + l.State + ")"
	switch {
	case l.Scope == "model":
		text += " for model " + cmp.Or(l.Model, "unknown")
	case l.Model != "":
		text += " for the account (seen on " + l.Model + ")"
	}
	if l.Account != "" {
		text += "; account " + l.Account
	}
	text += "; seen " + l.SeenAt
	if l.ResetsAt != "" {
		text += "; resets " + l.ResetsAt
	}
	if l.Detail != "" {
		text += "; " + l.Detail
	}
	return text
}

// usageLine is a provider's fullest window, or why there is none.
func usageLine(u service.ProviderUsage) string {
	if u.UsedPercent == nil {
		return u.Note
	}
	text := fmt.Sprintf("%s %d%%", u.Window, *u.UsedPercent)
	if u.ResetsAt != "" {
		text += "; resets " + u.ResetsAt
	}
	return text + "; read " + u.ObservedAt + " (" + u.Age + " ago)"
}

// modeText is a mode with its source and high-permission mark, or why no
// mode resolves; "-" for none.
func modeText(m *service.ModeView) string {
	switch {
	case m == nil:
		return "-"
	case m.Error != "":
		return "refused: " + m.Error
	}
	text := m.Mode + " (" + m.Source + ")"
	if m.HighPermission {
		text += " " + highPermission
	}
	return text
}

func sessionAdjust(ctx context.Context, e *env, args []string) error {
	f := e.flags("session adjust", agentOrOwner)
	id := f.String("context", "", "context id")
	mode := f.String("mode", "", "next-turn mode")
	model := f.String("model", "", "next-turn model")
	effort := f.String("effort", "", "next-turn reasoning effort (thought level)")
	speed := f.String("speed", "", "next-turn speed tier")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "context"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Adjust(ctx, *id, service.AdjustRequest{Originator: f.originator, Mode: *mode, Model: *model, Effort: *effort, Speed: *speed})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		a := out.Adjust
		fmt.Fprintf(w, "context %s: %s (revision %d) %s\n", out.ID, settings(map[string]string{"mode": a.Mode, "model": a.Model, "effort": a.Effort, "speed": a.Speed}),
			out.Adjustment.Revision, out.AdjustStatus)
		fmt.Fprintf(w, "see task show for the outcome; a value the session cannot apply fails that turn's task\n")
	})
}

func sessionClose(ctx context.Context, e *env, args []string) error {
	f := e.flags("session close", agentOrOwner)
	id := f.idFlag("context", "context id")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := need(*id, "context"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.CloseContext(ctx, *id, service.OriginatorRequest{Originator: f.originator})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { closedContext(w, out) })
}

// closedContext prints a closed context: its workspace's cleanup and what
// became of its harness session (session close, task accept --close).
func closedContext(w io.Writer, out service.Context) {
	fmt.Fprintf(w, "context %s closed\n", out.ID)
	switch ws := out.Workspace; {
	case ws == nil:
	case len(ws.Others) > 0:
		fmt.Fprintf(w, "workspace %s stays: used by %s\n", ws.Name, strings.Join(ws.Others, ", "))
	case ws.State == task.WorkspaceRemoved || ws.State == task.WorkspaceKept:
		fmt.Fprintf(w, "workspace %s %s: %s\n", ws.Name, ws.State, oneSafeLine(ws.Detail))
	default:
		fmt.Fprintf(w, "workspace %s: cleanup when the session has ended\n", ws.Name)
	}
	if h := out.HarnessSession; h != nil {
		fmt.Fprintf(w, "harness session %s\n", closedHarnessSession(*h))
	}
}

// closedHarnessSession is what became of a closed context's harness
// session. Close does not wait for the delete.
func closedHarnessSession(h service.HarnessSession) string {
	if h.Outcome() != task.CleanupPending {
		return harnessSession(h)
	}
	if h.Keep != nil && *h.Keep {
		return "pending: kept as the context asks"
	}
	return "pending: the delete runs in the background"
}

// purgeLine is a purged session's outcome (deleted, kept or failed) and
// its line; "" for a deleted one without a cleanup detail.
func purgeLine(r service.PurgeSession, failure string) (outcome, line string) {
	switch {
	case failure != "":
		return "failed", r.SessionID + " failed: " + oneSafeLine(failure)
	case r.Cleanup == task.CleanupDeleted && r.Detail == "":
		return "deleted", ""
	case r.Cleanup == task.CleanupDeleted:
		return "deleted", r.SessionID + " deleted: " + oneSafeLine(r.Detail)
	}
	return "kept", r.SessionID + " kept: " + oneSafeLine(r.Detail)
}

// purgeParallel bounds the delete-only hosts a purge runs at once.
const purgeParallel = 3

// sessionPurge lists the purge candidates with their count and harness
// size per provider and, without --dry-run, deletes each one through the
// daemon's delete-only host.
func sessionHandoff(ctx context.Context, e *env, args []string) error {
	f := e.flags("session handoff", ownerOnly)
	from := f.idFlag("from", "the session to continue: handle, name or session id")
	to := f.String("to", "", "the new session that continues it: handle or session id")
	key := f.String("key", "", "request key; a retry with the same key and sessions returns the recorded answer (default: a new key)")
	if err := f.parse(args); err != nil {
		return err
	}
	if *key == "" {
		*key = task.NewKey()
	}
	if err := need(*from, "from"); err != nil {
		return err
	}
	if err := need(*to, "to"); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.Handoff(ctx, service.HandoffRequest{From: *from, To: *to, Key: *key})
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		who := out.Handle
		if out.Name != "" {
			who += " (" + oneSafeLine(out.Name) + ")"
		}
		fmt.Fprintf(w, "%s session %s now serves %s; session %s is retired  key %s\n", out.Harness, out.To, who, out.From, out.Key)
	})
}

func sessionPurge(ctx context.Context, e *env, args []string) error {
	f := e.flags("session purge", ownerOnly)
	dryRun := f.Bool("dry-run", false, "only print the count and harness size per provider")
	confirm := f.Bool("confirm-stopped", false, "you verified that the processes of these sessions stopped: recorded processes that cannot be checked (an older Cuejack recorded them) no longer block the delete")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	list, err := c.PurgeCandidates(ctx, service.PurgeRequest{})
	if err != nil {
		return err
	}
	type result struct {
		service.PurgeSession
		Error string `json:"error,omitempty"`
	}
	out := struct {
		service.PurgeList
		Results []result `json:"results,omitempty"`
	}{PurgeList: list}
	if !*dryRun {
		out.Results = make([]result, len(list.Sessions))
		sem := make(chan struct{}, purgeParallel)
		var wg sync.WaitGroup
		for i, s := range list.Sessions {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				r, err := c.PurgeSession(ctx, s.SessionID, service.PurgeRequest{ConfirmStopped: *confirm})
				out.Results[i] = result{PurgeSession: r}
				if err != nil {
					out.Results[i] = result{PurgeSession: s, Error: err.Error()}
				}
			}()
		}
		wg.Wait()
	}
	return f.print(out, func(w io.Writer) {
		tw := table(w, "PROVIDER", "SESSIONS", "HARNESS SIZE", "NOT FOUND")
		for _, p := range list.Providers {
			row(tw, generic(p.Provider), fmt.Sprint(p.Count), megabytes(p.Bytes), fmt.Sprint(p.Unknown))
		}
		tw.Flush()
		for _, u := range list.Unconfirmed {
			fmt.Fprintf(w, "%s kept: %s\n", u.SessionID, oneSafeLine(u.Evidence))
		}
		if *dryRun {
			return
		}
		counts := map[string]int{}
		for _, r := range out.Results {
			outcome, line := purgeLine(r.PurgeSession, r.Error)
			counts[outcome]++
			if line != "" {
				fmt.Fprintln(w, line)
			}
		}
		fmt.Fprintf(w, "deleted %d, kept %d, failed %d\n", counts["deleted"], counts["kept"], counts["failed"])
	})
}

// generic names a generic ACP agent's empty provider.
func generic(provider string) string {
	if provider == "" {
		return "generic"
	}
	return provider
}

// megabytes is a size in MB with one decimal.
func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }

func yes(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// settings prints set values as sorted name=value pairs.
func settings(m map[string]string) string {
	var out []string
	for k, v := range m {
		if v != "" {
			out = append(out, k+"="+v)
		}
	}
	sort.Strings(out)
	if out == nil {
		return "-"
	}
	return strings.Join(out, " ")
}

// sessionView reads, per agent session, its open tasks and the notices
// handed to it, on the owner socket.
func sessionView(ctx context.Context, e *env, args []string) error {
	f := e.flags("session view", ownerOnly)
	var sessions list
	f.Var(&sessions, "session", "a harness session id, such as a Claude Code session id or a Codex thread id (repeatable)")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	v, err := c.SessionView(ctx, service.SessionViewRequest{Sessions: sessions})
	if err != nil {
		return err
	}
	return f.print(v, func(w io.Writer) { sessionViewText(w, v) })
}

// sessionViewText is the text form of the session view: a line per
// session. A session's binding is in the last column in the JSON's words:
// a retired one names the session that serves its role now (the end of a
// chain, not the immediate successor, which only the JSON names), with
// the role's handle and name.
func sessionViewText(w io.Writer, v service.SessionView) {
	tw := table(w, "SESSION", "HARNESS", "HANDLE", "STATE", "TASKS", "NOTICES", "NEWEST NOTICE", "BINDING")
	for _, s := range v.Sessions {
		if s.Unknown {
			row(tw, s.SessionID, "-", "-", "unknown", "-", "-", "-", "-")
			continue
		}
		newest := "-"
		if len(s.Notices) > 0 {
			newest = s.Notices[0].Notice.Kind + " " + s.Notices[0].Notice.TaskID
		}
		state := s.State
		if s.Stopped {
			state = "stopped"
		}
		binding := cmp.Or(s.Binding, "-")
		if s.Binding == "retired" && s.ServedBy != "" {
			serves := cmp.Or(s.Handle, "-")
			if s.Name != "" {
				serves += ", " + s.Name
			}
			binding = "retired, role served by " + s.ServedBy + " (" + serves + ")"
		}
		row(tw, cmp.Or(s.SessionID, "-"), cmp.Or(s.Harness, "-"), cmp.Or(s.Handle, "-"), cmp.Or(state, "-"), strconv.Itoa(len(s.Tasks)), strconv.Itoa(len(s.Notices)), newest, binding)
	}
	tw.Flush()
	if v.Omitted > 0 {
		fmt.Fprintf(w, "%d session(s) left out by the size bound\n", v.Omitted)
	}
}
