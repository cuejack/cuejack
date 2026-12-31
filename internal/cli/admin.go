package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/safehttp"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/harness/integration"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/mcp"
	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/oauth"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/push"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/supervisor"
	"github.com/cuejack/cuejack/internal/task"
)

// referencePrices is the composition root's I/O seam for daemon tests.
var referencePrices = price.Options{}

func init() {
	register(
		command{"admin", "resolve", "Resolve an uncertain task (--task, --generation, --reason; --confirm-stopped)", adminResolve},
		command{"admin", "release-digest", "Release a push digest whose receipt never showed, after confirming its session never got it (--digest, --reason)", adminReleaseDigest},
		command{"admin", "settings", "Show settings, or change them (--enable/--disable PROFILE, --enable-push/--disable-push PLUGIN, --nested-delegation, --keep-executor-sessions, --executor-sleep-after MINUTES, --activity-retention-days DAYS, --keep-awake on-power|off, --price-refresh true|false, --default-mode PROVIDER=MODE, --remote-mcp-port PORT, --open-to-agents on|off)", adminSettings},
		command{"admin", "compact", "Make the ledger file smaller: rebuild it without the space that deleted rows left (VACUUM). The daemon stops all work until it ends, some seconds for a few hundred MB", adminCompact},
		command{"admin", "repo-bases", "Show each repository's default base, which agents set with delegate defaultBase; or clear one (--clear PATH)", adminRepoBases},
		command{"admin", "profile", "Save a runtime profile of the daemon for go tool pprof (--kind cpu|heap|goroutine, --seconds N for cpu, default 30, at most 120; --out FILE)", adminProfile},
		command{"admin", "events", "Read the event log (--task, --after)", adminEvents},
		command{"admin", "push-key", "Import the APNs auth key that sends notifications to your paired phones (--file PATH.p8, --key-id ID, --team-id ID). Prints only the key id", adminPushKey},
		command{"daemon", "serve", "Run the daemon in the foreground (--profiles FILE)", daemonServe},
		command{"daemon", "status", "Check that the daemon answers on the agent socket", daemonStatus},
	)
}

func adminResolve(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin resolve", ownerOnly)
	id := f.String("task", "", "task id")
	generation := f.Int64("generation", -1, "the task's current generation")
	reason := f.String("reason", "", "evidence that the work stopped")
	confirm := f.Bool("confirm-stopped", false, "assert that the work stopped; needed only when the host could not observe its processes")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*id, "task"), need(*reason, "reason")); err != nil {
		return err
	}
	if *generation < 0 {
		return fmt.Errorf("--generation is required")
	}
	c := f.client()
	defer c.Close()
	t, err := c.Resolve(ctx, *id, service.ResolveRequest{Generation: generation, ConfirmStopped: *confirm, Reason: *reason})
	if err != nil {
		return err
	}
	return f.print(t, func(w io.Writer) { fmt.Fprintf(w, "task %s resolved: %s\n", t.ID, state(t)) })
}

// adminReleaseDigest releases a digest that stays sending because its receipt
// never showed; integrate status lists those digests with their ids.
func adminReleaseDigest(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin release-digest", ownerOnly)
	id := f.String("digest", "", "digest id, as integrate status shows it")
	reason := f.String("reason", "", "how you confirmed that the session never received it")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*id, "digest"), need(*reason, "reason")); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	d, err := c.ReleaseDigest(ctx, *id, service.ReleaseDigestRequest{Reason: *reason})
	if err != nil {
		return err
	}
	return f.print(d, func(w io.Writer) {
		fmt.Fprintf(w, "digest %s released (%d notice(s)); those still pending go into the next digest for %s\n", d.ID, d.Notices, d.Originator)
	})
}

// relayMove checks a change of the relay setting to raw:
// while this Mac hosts tables it is refused, or with force done, and the
// answer is a note that the players' codes still point to the old relay.
func relayMove(ctx context.Context, c *local.Client, s service.Settings, raw string, force bool) (string, error) {
	from, to := task.Settings(s).Relay(), task.Settings{RelayURL: raw, DefaultRelay: s.DefaultRelay}.Relay()
	if from == to {
		return "", nil
	}
	l, err := c.Tables(ctx)
	if err != nil {
		return "", err
	}
	hosted := 0
	for _, t := range l.Tables {
		if t.Role == "host" {
			hosted++
		}
	}
	n := fmt.Sprintf("%d tables", hosted)
	if hosted == 1 {
		n = "1 table"
	}
	switch {
	case hosted == 0:
		return "", nil
	case !force:
		return "", fmt.Errorf("you host %s on %s; close them first, or add --force", n, from)
	}
	return fmt.Sprintf("The relay of the %s you host is now %s, but their players' codes still point to %s.", n, to, from), nil
}

// adminSettings shows the settings, or patches the revision it just read, so a
// concurrent change conflicts instead of being overwritten.
func adminSettings(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin settings", ownerOnly)
	refreshPrices := f.String("price-refresh", "", "true (default) checks public reference prices once a day, and early for a new model; false stops requests. This computer only; read when the daemon starts")
	nested := f.String("nested-delegation", "", "true lets executor sessions use the originator tools; false (default) refuses them")
	keep := f.String("keep-executor-sessions", "", "true keeps an executor's harness session when its context closes; false (default) deletes it. A profile or a delegation may choose otherwise")
	sleepAfter := f.Int("executor-sleep-after", -1, "minutes an idle executor with nothing owed keeps its adapter running (default 10); then the adapter stops and the next message wakes it, a few seconds slower. 0 turns this off; at most 10080")
	retention := f.Int("activity-retention-days", -1, "days the activity lines of closed work are kept after it closed (default 7); the daemon deletes older ones at its start and once a day. 0 sets no age; at most 3650. Above 100 MB the oldest go in each case. Tasks, reports, messages and events stay")
	keepAwake := f.String("keep-awake", "", "on-power (default) keeps this Mac from system sleep while the daemon runs and the Mac is on power, so remote control and paired machines keep working; off lets it sleep. The display still sleeps, and a closed lid without an external display still sleeps. macOS only")
	var enable, disable, enablePush, disablePush, defaultModes, leaveOut, leaveKeep list
	f.Var(&enable, "enable", "enable a profile (repeatable)")
	f.Var(&disable, "disable", "disable a profile (repeatable)")
	f.Var(&enablePush, "enable-push", "enable push delivery for an originator plugin, such as codex (repeatable)")
	f.Var(&disablePush, "disable-push", "disable push delivery for an originator plugin; its originators read notices themselves (repeatable)")
	f.Var(&defaultModes, "default-mode", "PROVIDER=MODE: the mode a delegation that names none runs in; PROVIDER= returns to the Cuejack default (repeatable)")
	f.Var(&leaveOut, "hosted-leave-out", leaveOutHelp)
	f.Var(&leaveKeep, "hosted-keep", "HARNESS=plugin:ID or HARNESS=mcp:NAME: take this entry off the leave-out list, so hosted sessions load it again from their next adapter start (repeatable)")
	remotePort := f.Int("remote-mcp-port", -1, "the loopback port of the remote MCP endpoint, 1024 to 65535; 0 turns it off. The daemon reads it when it starts")
	webPort := f.Int("owner-web-port", -1, "the loopback port of the owner web listener, 1024 to 65535; 0 turns it off. The daemon reads it when it starts")
	relayURL := f.String("relay-url", "-", "this computer's relay for its phones, its paired Macs, tables and --open-to-agents: your own, such as wss://relay.example.dev (ws:// only on a loopback host; see cuejack relay --help), or default (also an empty value) for the default, the public Cuejack relay "+task.DefaultRelayURL+". The rooms move to it at once; --open-to-agents reads it when the daemon starts. While this computer hosts tables, a change needs --force")
	force := f.Bool("force", false, "change --relay-url while this computer hosts tables; their players' codes still point to the old relay")
	cloudIngress := f.String("open-to-agents", "", "on opens this computer to agents outside it, such as ChatGPT or Claude: its public URL at the relay (--relay-url) serves the remote MCP endpoint and its OAuth consent, and the row shows the connector URL to paste into the agent; off (default) closes it. The daemon reads it when it starts")
	var webHosts list
	f.Var(&webHosts, "owner-web-host", "a host name the owner web listener accepts, as a paired device names it, such as mac.tailnet.ts.net (repeatable; the list replaces the old one; an empty value clears it)")
	if err := f.parse(args); err != nil {
		return err
	}
	var patch *service.SettingsPatch
	if *refreshPrices != "" || *nested != "" || *keep != "" || *sleepAfter >= 0 || *retention >= 0 || *keepAwake != "" || *remotePort >= 0 || *relayURL != "-" || *cloudIngress != "" || *webPort >= 0 || len(webHosts) > 0 || len(enable)+len(disable)+len(enablePush)+len(disablePush)+len(defaultModes)+len(leaveOut)+len(leaveKeep) > 0 {
		patch = &service.SettingsPatch{Profiles: map[string]bool{}, Originators: map[string]bool{}, DefaultModes: map[string]string{}}
		if *sleepAfter >= 0 {
			patch.ExecutorSleepAfter = sleepAfter
		}
		if *retention >= 0 {
			patch.ActivityRetentionDays = retention
		}
		switch *keepAwake {
		case "":
		case "on-power", "off":
			v := task.KeepAwakeOnPower
			if *keepAwake == "off" {
				v = task.KeepAwakeOff
			}
			patch.KeepAwake = &v
		default:
			return fmt.Errorf("--keep-awake must be on-power or off")
		}
		if *remotePort >= 0 {
			patch.RemoteMCPPort = remotePort
		}
		if *webPort >= 0 {
			patch.OwnerWebPort = webPort
		}
		if *relayURL == "default" {
			*relayURL = ""
		}
		if *relayURL != "-" {
			patch.RelayURL = relayURL
		}
		switch *cloudIngress {
		case "":
		case "on", "off":
			v := *cloudIngress == "on"
			patch.CloudIngress = &v
		default:
			return fmt.Errorf("--open-to-agents must be on or off")
		}
		if len(webHosts) > 0 {
			hosts := []string{}
			for _, h := range webHosts {
				if h != "" {
					hosts = append(hosts, h)
				}
			}
			patch.OwnerWebHosts = &hosts
		}
		// The entries' form is checked before the daemon is asked;
		// the list is edited at the revision read below.
		for _, v := range leaveOut {
			if _, err := parseLeaveOut("hosted-leave-out", v); err != nil {
				return err
			}
		}
		for _, v := range leaveKeep {
			if _, err := parseLeaveOut("hosted-keep", v); err != nil {
				return err
			}
		}
		for _, kv := range defaultModes {
			provider, mode, ok := strings.Cut(kv, "=")
			if !ok || provider == "" {
				return fmt.Errorf("--default-mode takes PROVIDER=MODE (PROVIDER= for the Cuejack default), not %q", kv)
			}
			if _, dup := patch.DefaultModes[provider]; dup {
				return fmt.Errorf("--default-mode names %s twice", provider)
			}
			patch.DefaultModes[provider] = mode
		}
		for _, b := range []struct {
			flag, value string
			to          **bool
		}{{"price-refresh", *refreshPrices, &patch.PriceRefresh}, {"nested-delegation", *nested, &patch.NestedDelegation},
			{"keep-executor-sessions", *keep, &patch.KeepExecutorSessions}} {
			if b.value == "" {
				continue
			}
			v, err := strconv.ParseBool(b.value)
			if err != nil {
				return fmt.Errorf("--%s must be true or false", b.flag)
			}
			*b.to = &v
		}
		for _, l := range []struct {
			kind  string
			names list
			on    bool
			into  map[string]bool
		}{{"profile", enable, true, patch.Profiles}, {"profile", disable, false, patch.Profiles},
			{"plugin", enablePush, true, patch.Originators}, {"plugin", disablePush, false, patch.Originators}} {
			for _, name := range l.names {
				if v, ok := l.into[name]; ok && v != l.on {
					return fmt.Errorf("%s %q is both enabled and disabled", l.kind, name)
				}
				l.into[name] = l.on
			}
		}
	}
	c := f.client()
	defer c.Close()
	s, err := c.Settings(ctx)
	var moved string
	if err == nil && patch != nil && patch.RelayURL != nil {
		moved, err = relayMove(ctx, c, s, *patch.RelayURL, *force)
	}
	if err == nil && patch != nil && len(leaveOut)+len(leaveKeep) > 0 {
		patch.HostedLeaveOut, err = leaveOutPatch(s, leaveOut, leaveKeep)
	}
	if err == nil && patch != nil {
		patch.Revision = &s.Revision
		s, err = c.UpdateSettings(ctx, *patch)
	}
	if err != nil {
		return err
	}
	if len(leaveOut)+len(leaveKeep) > 0 {
		fmt.Fprintln(e.stderr, leaveOutNote)
	}
	if moved != "" {
		fmt.Fprintln(e.stderr, moved)
	}
	// A taken port does not serve; without this read the row says the setting only.
	taken := map[string]string{}
	if !f.json {
		if rt, err := e.runtime(ctx); err == nil {
			for _, p := range rt.PortsTaken {
				taken[p.Setting] = fmt.Sprintf("; port %d: %s", p.Port, portTakenLine(p))
			}
		}
	}
	return f.print(s, func(w io.Writer) {
		tw := table(w)
		row(tw, "revision", fmt.Sprint(s.Revision))
		row(tw, "nested delegation", strconv.FormatBool(s.NestedDelegation))
		row(tw, "keep sessions", strconv.FormatBool(s.KeepExecutorSessions))
		sleep := fmt.Sprintf("after %d minutes idle", task.DefaultExecutorSleepAfter)
		if m := s.ExecutorSleepAfter; m != nil && *m == 0 {
			sleep = "off"
		} else if m != nil {
			sleep = fmt.Sprintf("after %d minutes idle", *m)
		}
		row(tw, "executor sleep", sleep)
		keepActivity := "forever"
		if d := s.ActivityRetention(); d > 0 {
			keepActivity = fmt.Sprintf("%d days after the work closed", d)
		}
		// The limit is not a setting; the kept bytes and the last
		// deletion are in cuejack service status.
		keepActivity += fmt.Sprintf(", at most %d MB of lines (oldest closed work first)", task.ActivityBudget/1_000_000)
		row(tw, "keep activity", keepActivity)
		awake := "on power"
		if s.KeepAwake == task.KeepAwakeOff {
			awake = "off"
		}
		row(tw, "keep awake", awake)
		row(tw, "price refresh", strconv.FormatBool(task.Settings(s).RefreshesPrices())+" (read when the daemon starts)")
		remote := "off"
		if s.RemoteMCPPort != 0 {
			remote = fmt.Sprintf("port %d (read when the daemon starts)", s.RemoteMCPPort)
		}
		row(tw, "remote MCP", remote+taken[service.PortRemoteMCP])
		web := "off"
		if s.OwnerWebPort != 0 {
			web = fmt.Sprintf("port %d (read when the daemon starts)", s.OwnerWebPort)
		}
		row(tw, "owner web", web+taken[service.PortOwnerWeb])
		if len(s.OwnerWebHosts) > 0 {
			row(tw, "owner web hosts", strings.Join(s.OwnerWebHosts, " "))
		}
		relayRow := task.Settings(s).Relay()
		if s.RelayURL == "" {
			relayRow += " (default)"
		}
		row(tw, "relay", relayRow)
		row(tw, "open to agents", cloudIngressRow(e.dir, task.Settings(s).Relay(), s.CloudIngress))
		for _, group := range []struct {
			label string
			m     map[string]bool
		}{{"profile ", s.Profiles}, {"push ", s.Originators}} {
			names := make([]string, 0, len(group.m))
			for name := range group.m {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				row(tw, group.label+name, map[bool]string{true: "enabled", false: "disabled"}[group.m[name]])
			}
		}
		// The composition root knows the plugins' Cuejack defaults.
		config := host.Config{Seeds: e.plugins.Seeds()}
		for _, name := range e.plugins.HostedNames() {
			mode, source := config.DefaultMode(name, s.DefaultModes)
			text := mode + " (" + source + ")"
			if slices.Contains(config.HighPermissionModes(name), mode) {
				text += " " + highPermission
			}
			row(tw, "default mode "+name, text)
		}
		leaveOutRows(tw, s)
		tw.Flush()
	})
}

// adminCompact runs the daemon's VACUUM of the ledger.
func adminCompact(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin compact", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	fmt.Fprintln(e.stderr, "Compacting the ledger. The daemon stops all work until this ends; it needs free disk space of about the ledger's size.")
	out, err := c.Compact(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) {
		fmt.Fprintf(w, "ledger compacted: %.1f MB before, %.1f MB after\n", float64(out.Before)/(1<<20), float64(out.After)/(1<<20))
	})
}

// adminProfile saves a runtime profile of the daemon. The
// daemon writes it; this command saves the bytes.
func adminProfile(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin profile", ownerOnly)
	kind := f.String("kind", service.ProfileCPU, "cpu, heap or goroutine")
	seconds := f.Int("seconds", 0, fmt.Sprintf("seconds of a cpu profile (default %d, at most %d)", service.DefaultProfileSecs, service.MaxProfileSecs))
	out := f.String("out", "", "the file to write (default cuejack-KIND-TIME.pprof in this directory)")
	if err := f.parse(args); err != nil {
		return err
	}
	path := *out
	if path == "" {
		path = fmt.Sprintf("cuejack-%s-%s.pprof", *kind, time.Now().Format("20060102-150405"))
	}
	c := f.client()
	defer c.Close()
	if *kind == service.ProfileCPU {
		n := cmp.Or(*seconds, service.DefaultProfileSecs)
		fmt.Fprintf(e.stderr, "Profiling the daemon's CPU for %d s.\n", n)
	}
	p, err := c.RuntimeProfile(ctx, service.RuntimeProfileRequest{Kind: *kind, Seconds: *seconds})
	if err != nil {
		return err
	}
	// Always 0600, also in place of an existing file, never half-written.
	if err := atomicfile.Write(path, p.Data, 0o600); err != nil {
		return err
	}
	saved := ProfileSaved{Kind: p.Kind, Seconds: p.Seconds, File: path, Bytes: len(p.Data)}
	return f.print(saved, func(w io.Writer) {
		fmt.Fprintf(w, "%s profile saved: %s (%d bytes); read it with: go tool pprof %s\n", p.Kind, path, len(p.Data), path)
	})
}

// ProfileSaved is the JSON view of admin profile.
type ProfileSaved struct {
	Kind    string `json:"kind"`
	Seconds int    `json:"seconds,omitempty"`
	File    string `json:"file"`
	Bytes   int    `json:"bytes"`
}

// adminRepoBases lists the repositories' default bases, or
// clears the one of the repository holding a path.
func adminRepoBases(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin repo-bases", ownerOnly)
	clear := f.String("clear", "", "a path in the repository, or its key as the list shows it: remove its default base")
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	if *clear != "" {
		path, err := filepath.Abs(*clear)
		if err != nil {
			return err
		}
		b, err := c.ClearRepoBase(ctx, service.RepoBaseClearRequest{Path: path})
		if err != nil {
			return err
		}
		return f.print(b, func(w io.Writer) {
			fmt.Fprintf(w, "default base %s of %s cleared\n", oneSafeLine(b.Ref), oneSafeLine(b.Repository))
		})
	}
	list, err := c.RepoBases(ctx)
	if err != nil {
		return err
	}
	return f.print(list, func(w io.Writer) {
		tw := table(w, "REPOSITORY", "BASE", "SET BY", "SET AT")
		for _, b := range list.RepoBases {
			row(tw, oneSafeLine(b.Repository), oneSafeLine(b.Ref), oneSafeLine(b.SetBy), b.SetAt)
		}
		tw.Flush()
	})
}

func adminEvents(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin events", ownerOnly)
	id := f.String("task", "", "only this task's events")
	after := f.Int64("after", 0, "exclusive sequence cursor")
	if err := f.parse(args); err != nil {
		return err
	}
	if *after < 0 {
		return fmt.Errorf("--after must be nonnegative")
	}
	c := f.client()
	defer c.Close()
	list, err := c.Events(ctx, *id, *after)
	if err != nil {
		return err
	}
	return f.print(list, func(w io.Writer) {
		tw := table(w, "SEQ", "TASK", "GEN", "KIND", "DETAIL")
		for _, v := range list {
			row(tw, fmt.Sprint(v.Sequence), v.TaskID, fmt.Sprint(v.Generation), v.Kind, firstLine(v.Detail))
		}
		tw.Flush()
	})
}

func daemonServe(ctx context.Context, e *env, args []string) error {
	f := e.flags("daemon serve", unscoped)
	file := f.String("profiles", "", "executor profiles file ({\"profiles\": [...]}; default <state>/profiles.json)")
	if err := f.parse(args); err != nil {
		return err
	}
	// Take the state directory first: a second daemon that will be refused
	// touches nothing, its log included.
	lock, err := local.LockState(e.dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	// Read before daemonEnvironment, which unsets it for the children.
	underService := os.Getenv(supervisor.ServiceEnv) == "1"
	if underService {
		// Its stdout and stderr are daemon.log: each line gets its time.
		e.stdout, e.stderr = supervisor.Stamped(e.stdout, time.Now), supervisor.Stamped(e.stderr, time.Now)
	}
	// Under the service, stdout is <state>/daemon.log: rotate it before
	// anything is written. A failure is reported, never fatal to the daemon.
	if rotated, err := supervisor.RotateLog(e.dir, "daemon.log"); err != nil {
		fmt.Fprintf(e.stderr, "cannot rotate daemon.log: %v\n", err)
	} else if rotated {
		fmt.Fprintln(e.stderr, "rotated daemon.log to daemon.log.1")
	}
	caffeinate := os.Getenv(awake.CommandEnv)
	environment := daemonEnvironment(ctx, e)
	environment.Build = e.version
	profiles, err := serveProfiles(e.plugins, e.stderr, e.dir, *file)
	if err != nil {
		return err
	}
	binary, err := integration.Self()
	if err != nil {
		return err
	}
	setup := e.setupOptions(binary, underService, environment.Summary)
	if underService {
		ctx, setup.Held = e.followService(ctx)
		var wait func()
		partsCtx, end := context.WithCancel(ctx)
		setup.Updates, wait = e.followParts(partsCtx)
		defer func() { end(); wait() }()
	}
	// One webhook pushes MCP Events and serves their subscriptions (events.md).
	webhook := events.NewWebhook(safehttp.Client{})
	err = local.ServeWithOptions(ctx, e.dir, e.stdout, local.Options{Price: &referencePrices, Profiles: profiles, Log: e.stderr, Webhook: webhook,
		Executor: &executor.Options{Binary: binary}, Harnesses: e.plugins, Cards: ownerview.Cards{Plugins: e.plugins}, Environment: environment, Lock: lock,
		Setup: setup, KeepAwake: &awake.Options{Command: caffeinate},
		MCP: func(svc *service.Service) local.MCPRelay {
			return mcp.NewRelayed(mcp.AgentService(svc), e.plugins, e.version, e.stderr)
		},
		Remote: func(svc *service.Service, port int) http.Handler {
			return mcp.NewRemote(mcp.AgentService(svc), mcp.ServiceTokens(svc), e.plugins, e.version, e.stderr, port).WithWebhook(webhook)
		},
		Ingress: func(svc *service.Service, base string) http.Handler {
			h, err := oauth.Ingress(oauth.Config{Base: base, Service: svc, RelayOperator: relayOperator(base), Log: e.stderr},
				func(tokens mcp.Tokens) *mcp.Remote {
					return mcp.NewIngress(mcp.AgentService(svc), tokens, e.plugins, e.version, e.stderr, base).WithWebhook(webhook)
				})
			if err != nil {
				fmt.Fprintf(e.stderr, "open to agents outside this computer: %v\n", err)
				return http.NotFoundHandler()
			}
			return h
		},
		OwnerWeb: func(svc *service.Service, port int, hosts []string, key *relay.MacKey) http.Handler {
			srv := rc.New(e.plugins, rc.OwnerService(svc), port, hosts)
			srv.SetMacKey(key)
			srv.SetLog(e.stderr)
			svc.SetDeviceChannels(srv)
			return srv
		}})
	if err == nil && context.Cause(ctx) == menubar.ErrReplaced {
		return menubar.ErrReplaced
	}
	return err
}

// cloudIngressRow names the ingress's public MCP URL at relayURL.
// It makes the Mac key if it does not exist yet, as the daemon would.
func cloudIngressRow(dir, relayURL string, on bool) string {
	if !on {
		return "off"
	}
	key, err := relay.LoadOrCreateMacKey(dir)
	if err != nil {
		return "unavailable: " + err.Error()
	}
	return local.IngressBase(relayURL, key) + mcp.RemotePath + " (read when the daemon starts)"
}

// relayOperator is who runs the relay of base, for the consent page:
// task.DefaultRelayOperator for the default relay (task.DefaultRelayURL),
// else unknown ("").
func relayOperator(base string) string {
	b, err := url.Parse(base)
	d, derr := url.Parse(task.DefaultRelayURL)
	if err != nil || derr != nil || b.Host != d.Host {
		return ""
	}
	return task.DefaultRelayOperator
}

// daemonEnvironment gives the daemon the owner's terminal environment. A
// daemon run by hand already has it. Under the service (the unit sets
// CUEJACK_SERVICE=1) the login shell resolves it and this process takes it
// on, so hosts, adapters and every other child inherit it. A failure leaves
// the unit environment, and the log and status say so; no value is printed.
func daemonEnvironment(ctx context.Context, e *env) local.Environment {
	if os.Getenv(supervisor.ServiceEnv) != "1" {
		return local.Environment{Summary: "inherited from the terminal that started the daemon"}
	}
	env, err := supervisor.ApplyShellEnv(ctx, supervisor.ShellTimeout)
	if err != nil {
		fmt.Fprintf(e.stderr, "WARNING: cannot resolve the owner's shell environment; the daemon and its executors have the unit environment only: %v\n", err)
		return local.Environment{Summary: "unit only (shell resolution failed: " + err.Error() + ")"}
	}
	fmt.Fprintf(e.stderr, "environment: %s\n", env.Summary())
	return local.Environment{Summary: env.Summary(), Names: env.Names()}
}

// serveProfiles loads the daemon's profiles from --profiles, else
// <state>/profiles.json, and says what it loaded. Only the default may be
// missing: the daemon still serves notices, approvals and the recovery of
// existing sessions, and says that delegations fail until the file exists.
// The daemon loads the file again when it changes; w hears
// each later load.
func serveProfiles(plugins *harness.Registry, w io.Writer, state, flagValue string) (*host.ProfilesFile, error) {
	path := flagValue
	if path == "" {
		path = filepath.Join(state, "profiles.json")
	}
	profiles, err := host.OpenProfiles(plugins, path, flagValue == "", w)
	if err != nil {
		return nil, err
	}
	config := profiles.Config()
	if config.Digest == host.ProfilesDigest(nil, false) {
		fmt.Fprintf(w, "no profiles file at %s: delegations fail until it exists (cuejack profile create, or write it); the daemon loads it when it appears\n", path)
		return profiles, nil
	}
	fmt.Fprintf(w, "profiles from %s\n", path)
	reportProviders(plugins, w, config)
	reportProfiles(plugins, w, config.Profiles)
	return profiles, nil
}

// reportProviders says which providers a delegation can name, and whether
// the adapter came from the profiles. Their catalogs are read in the
// background after the daemon starts (provider list shows them).
func reportProviders(plugins *harness.Registry, w io.Writer, c host.Config) {
	for _, name := range plugins.HostedNames() {
		h, ok := c.Providers[name]
		if !ok {
			fmt.Fprintf(w, "provider %s: not configured. %s\n", name, c.Underived[name])
			continue
		}
		how := "configured"
		if h.Derived {
			how = "adapter from its profiles, no limits"
		}
		why := "its configuration is not valid"
		if p, ok := c.ProviderProfile(plugins, name); ok {
			why = p.Unavailable()
		}
		if why != "" {
			fmt.Fprintf(w, "provider %s (%s): unavailable: %s\n", name, how, why)
		} else {
			fmt.Fprintf(w, "provider %s (%s): available\n", name, how)
		}
	}
}

// reportProfiles tells the owner at start which profiles the daemon serves, so
// a missing --profiles or a mistyped command path shows in the daemon's
// terminal rather than at the first delegation. Without one it says nothing: a
// provider needs none, and reportProviders has a line for each.
func reportProfiles(plugins *harness.Registry, w io.Writer, profiles []host.Profile) {
	for _, p := range profiles {
		harness := p.Provider
		if harness == "" {
			harness = "generic ACP"
		}
		without := ""
		if names := p.Without(plugins); len(names) > 0 {
			without = ", without " + strings.Join(names, ", ")
		}
		if why := p.Unavailable(); why != "" {
			fmt.Fprintf(w, "profile %s (%s%s): unavailable: %s\n", p.Name, harness, without, why)
		} else {
			fmt.Fprintf(w, "profile %s (%s%s): available\n", p.Name, harness, without)
		}
	}
}

func daemonStatus(ctx context.Context, e *env, args []string) error {
	f := e.flags("daemon status", unscoped)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	h, err := c.Health(ctx)
	if err != nil {
		return err
	}
	return f.print(h, func(w io.Writer) {
		fmt.Fprintf(w, "daemon is running (api %s)\n", h["api"])
		if h["environment"] != "" {
			fmt.Fprintf(w, "environment: %s\n", h["environment"])
		}
	})
}

// pushKeyResult is what admin push-key prints: ids and states only.
type pushKeyResult struct {
	KeyID  string `json:"keyId"`
	TeamID string `json:"teamId"`
	Topic  string `json:"topic"`
	// Daemon is what a running daemon answered to the reload; nil when no
	// daemon answered.
	Daemon *service.PushReload `json:"daemon,omitempty"`
}

// adminPushKey imports the APNs auth key and tells a running daemon to
// read it.
func adminPushKey(ctx context.Context, e *env, args []string) error {
	f := e.flags("admin push-key", ownerOnly)
	path := f.String("file", "", "the .p8 file from the Apple Developer account")
	keyID := f.String("key-id", "", "the key's id (10 characters)")
	teamID := f.String("team-id", "", "your Apple Developer team id (10 characters)")
	topic := f.String("topic", "", "the app's bundle id (default "+push.DefaultTopic+")")
	if err := f.parse(args); err != nil {
		return err
	}
	if err := errors.Join(need(*path, "file"), need(*keyID, "key-id"), need(*teamID, "team-id")); err != nil {
		return err
	}
	pem, err := readKeyFile(*path)
	if err != nil {
		return err
	}
	key, err := push.ImportKey(e.dir, pem, *keyID, *teamID, *topic)
	if err != nil {
		return err
	}
	out := pushKeyResult{KeyID: key.ID(), TeamID: key.Team(), Topic: key.Topic()}
	c := f.client()
	defer c.Close()
	r, err := c.ReloadPush(ctx)
	var refused *service.Error
	switch {
	case err == nil:
		out.Daemon = &r
	case errors.As(err, &refused):
		return err
	}
	return f.print(out, func(w io.Writer) {
		fmt.Fprintf(w, "APNs key %s imported (team %s, topic %s).\n", out.KeyID, out.TeamID, out.Topic)
		fmt.Fprintln(w, pushReloadLine(out.KeyID, out.Daemon))
		fmt.Fprintf(w, "Delete %s now: Cuejack keeps its own copy.\n", *path)
	})
}

// pushReloadLine says what the daemon acknowledged of the imported key
// keyID: that it uses this key only when it read the file
// after the import, holds this key id and is ready. A daemon that has
// not read the file yet is said so, whatever state it had before, and
// without a guess at why.
func pushReloadLine(keyID string, r *service.PushReload) string {
	switch {
	case r == nil:
		return "No daemon answered. It reads the key when it starts."
	case r.State == service.PushOff:
		return "The daemon runs no push worker."
	case !r.Loaded:
		return "The daemon has not read the key yet. It still holds what it had. Check with cuejack service status."
	case r.KeyID == keyID && r.State == service.PushReady:
		return "The daemon uses it now."
	}
	return fmt.Sprintf("The daemon read the key file; its push state is %q. Check with cuejack service status.", r.State)
}

// readKeyFile reads a .p8 file: a regular file of at most
// push.MaxKeyPEM bytes. The error names the path, never the content.
func readKeyFile(path string) ([]byte, error) {
	// A nonblocking open: a FIFO without a writer must not hold the
	// command before the file type is checked.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", path, errors.Unwrap(err))
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > push.MaxKeyPEM {
		return nil, fmt.Errorf("%s is not a key file: it must be a regular file of at most %d bytes", path, push.MaxKeyPEM)
	}
	raw, err := io.ReadAll(io.LimitReader(file, push.MaxKeyPEM+1))
	if err != nil || len(raw) > push.MaxKeyPEM {
		return nil, fmt.Errorf("cannot read %s", path)
	}
	return raw, nil
}
