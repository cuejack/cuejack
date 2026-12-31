package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/claude"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/local"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

var fixtureProfile = host.Profile{Name: "fake", Purpose: "fixture", Permissions: host.PermissionsRelay,
	Adapter: host.AdapterCommand{Command: []string{"/bin/sh"}}, Adjust: host.Adjustments{Models: []string{"small"}}}

// fresh is a migrated ledger, built once per test process by task.Open.
var fresh = testenv.NewTemplate(func(path string) error {
	s, err := task.Open(path)
	if err != nil {
		return err
	}
	return s.Close()
})

// freshPath puts a copy of a fresh ledger, with its own machine identity,
// at path and returns path.
func freshPath(t testing.TB, path string) string {
	t.Helper()
	fresh.CopyLedger(t, path)
	return path
}

// stateDir is a short private directory, so its socket paths fit sun_path,
// with a copy of a fresh ledger for the daemon to open.
func stateDir(t *testing.T) string {
	dir, err := os.MkdirTemp("/tmp", "cj-mcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testenv.RemoveTree(dir) })
	fresh.Copy(t, filepath.Join(dir, "tasks.db"))
	return dir
}

// startDaemon serves dir without executor sessions until the test ends or
// the returned stop is called.
func startDaemon(t *testing.T, dir string) (stop func()) {
	return startDaemonWith(t, dir, plugins)
}

// startDaemonWith serves dir with the given originator plugins.
func startDaemonWith(t *testing.T, dir string, plugins *harness.Registry) (stop func()) {
	t.Helper()
	return serveDaemon(t, dir, local.Options{Config: host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), Harnesses: plugins})
}

// daemonCommits makes the daemon of dir commit, after a test wrote to its
// ledger with a store of its own: the daemon is the only writer of its ledger,
// so its waits hear its own commits alone.
func daemonCommits(dir string) error {
	c := local.NewClient(dir, service.Owner)
	defer c.Close()
	s, err := c.Settings(context.Background())
	if err == nil {
		_, err = c.UpdateSettings(context.Background(), service.SettingsPatch{Revision: &s.Revision, Orbit: new(true)})
	}
	return err
}

// serveDaemon serves dir with opts; the originator servers of the tests
// reach its service in process (daemons).
func serveDaemon(t *testing.T, dir string, opts local.Options) (stop func()) {
	t.Helper()
	opts.MCP = func(svc *service.Service) local.MCPRelay { daemons.Store(dir, svc); return nil }
	end := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return local.ServeWithOptions(ctx, dir, ready, opts) })
	return func() { _ = end() }
}

// ledger opens a second connection to the daemon's ledger, to put executor
// observations (approvals, reports) in place as the executor driver would.
func ledger(t *testing.T, dir string) *task.Store {
	s, err := task.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// daemons holds each test daemon's service by state directory: the
// originator tools run in process on it, as a relay session runs them.
var daemons sync.Map

// agentOf is the agent-role service of the daemon serving dir.
func agentOf(t *testing.T, dir string) Service {
	t.Helper()
	svc, ok := daemons.Load(dir)
	if !ok {
		t.Fatalf("no daemon serves %s", dir)
	}
	return AgentService(svc.(*service.Service))
}

// serveOriginator serves the originator tools of binder b on c over r and
// w, as a relay session serves them, the era reports going to report.
func serveOriginator(ctx context.Context, r io.Reader, w io.Writer, c Service, b Binder, version string, log io.Writer,
	report func(context.Context, service.MCPRequest) error) error {
	reports := newEras(ctx, report)
	defer reports.stop()
	return Serve(ctx, r, w, originatorServer(ctx, c, b, version, newOnceLog(log), reports))
}

// recordOn sends era reports to c.
func recordOn(c Service) func(context.Context, service.MCPRequest) error {
	return func(ctx context.Context, in service.MCPRequest) error {
		_, err := c.RecordMCP(ctx, in)
		return err
	}
}

// serveTools is serveOriginator with the era reports going to c.
func serveTools(ctx context.Context, r io.Reader, w io.Writer, c Service, b Binder, log io.Writer) error {
	return serveOriginator(ctx, r, w, c, b, "test", log, recordOn(c))
}

// originatorPeer serves the originator tools over pipes on the daemon of dir.
func originatorPeer(t *testing.T, dir string, b Binder) *acp.Peer {
	return originatorPeerLog(t, dir, b, io.Discard)
}

// originatorPeerLog is originatorPeer with the server's diagnostics in log.
func originatorPeerLog(t *testing.T, dir string, b Binder, log io.Writer) *acp.Peer {
	c := agentOf(t, dir)
	return peerOf(t, c, b, log, recordOn(c))
}

// peerOf serves the originator tools of binder b on c over pipes, the era
// reports going to report.
func peerOf(t *testing.T, c Service, b Binder, log io.Writer, report func(context.Context, service.MCPRequest) error) *acp.Peer {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		_ = serveOriginator(ctx, inR, outW, c, b, "test", log, report)
		outW.Close()
	}()
	t.Cleanup(func() { stop(); inW.Close() })
	return acp.NewPeer(outR, inW, nil)
}

type toolResult struct {
	Text       string
	IsError    bool
	Structured map[string]any
}

// code is the service code of an error result.
func (r toolResult) code() string {
	e, _ := r.Structured["error"].(map[string]any)
	c, _ := e["code"].(string)
	return c
}

func use(t *testing.T, p *acp.Peer, name string, args any, meta any) toolResult {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	out := call(t, p, "tools/call", params)
	r := toolResult{Text: out["content"].([]any)[0].(map[string]any)["text"].(string)}
	r.IsError, _ = out["isError"].(bool)
	r.Structured, _ = out["structuredContent"].(map[string]any)
	return r
}

func ok(t *testing.T, r toolResult) map[string]any {
	t.Helper()
	if r.IsError {
		t.Fatalf("tool error: %s", r.Text)
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(r.Text), &fromText); err != nil || len(fromText) != len(r.Structured) {
		t.Fatalf("text does not mirror the structured content: %s", r.Text)
	}
	return r.Structured
}

func fails(t *testing.T, r toolResult, code service.Code) {
	t.Helper()
	if !r.IsError || r.code() != string(code) || !strings.HasPrefix(r.Text, string(code)+": ") {
		t.Fatalf("want %s, got %v %q", code, r.IsError, r.Text)
	}
}

var toolNames = []string{"accept", "agents", "cancel", "claim", "delegate", "no_reply_needed", "notices", "providers", "report", "respond", "send", "task", "tasks", "usage"}

// checkSchema checks the subset of JSON Schema the tools use: an object with
// typed, described properties, closed to others, whose required names exist.
func checkSchema(t *testing.T, name string, s map[string]any) {
	t.Helper()
	props, _ := s["properties"].(map[string]any)
	if s["type"] != "object" || props == nil || s["additionalProperties"] != false {
		t.Fatalf("%s: schema %v", name, s)
	}
	for p, v := range props {
		d := v.(map[string]any)
		desc, _ := d["description"].(string)
		switch d["type"] {
		case "string", "boolean", "object":
		case "integer":
			if d["minimum"] == nil || d["maximum"] == nil {
				t.Fatalf("%s.%s: unbounded integer", name, p)
			}
		case "array":
			// A list of strings, or of objects the service decodes
			// strictly (delegate's members).
			if items, _ := d["items"].(map[string]any); items["type"] != "string" && items["type"] != "object" {
				t.Fatalf("%s.%s: items %v", name, p, d["items"])
			}
		default:
			t.Fatalf("%s.%s: type %v", name, p, d["type"])
		}
		if desc == "" {
			t.Fatalf("%s.%s: no description", name, p)
		}
	}
	if req, ok := s["required"]; ok {
		for _, r := range req.([]any) {
			if props[r.(string)] == nil {
				t.Fatalf("%s: required %v is not a property", name, r)
			}
		}
	}
}

// Every tool over stdio: initialize, a valid schema, its happy path and a
// typed error carrying the service code.
func TestOriginatorToolsOverStdio(t *testing.T) {
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	hello := call(t, p, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if hello["serverInfo"].(map[string]any)["name"] != "cuejack" || !strings.Contains(hello["instructions"].(string), "Delegate a task") {
		t.Fatalf("initialize = %v", hello)
	}
	var names []string
	descs, args := map[string]string{}, map[string]map[string]string{}
	for _, v := range call(t, p, "tools/list", nil)["tools"].([]any) {
		tool := v.(map[string]any)
		name := tool["name"].(string)
		if tool["description"] == "" {
			t.Fatalf("%s has no description", name)
		}
		checkSchema(t, name, tool["inputSchema"].(map[string]any))
		names = append(names, name)
		descs[name], args[name] = tool["description"].(string), map[string]string{}
		for arg, prop := range tool["inputSchema"].(map[string]any)["properties"].(map[string]any) {
			args[name][arg], _ = prop.(map[string]any)["description"].(string)
		}
	}
	// A message to a busy agent steers by default; the tool text says so,
	// and how to wait instead.
	if !strings.Contains(descs["send"], "in its running turn, or in a new turn if none runs.") ||
		!strings.Contains(args["send"]["delivery"], "steer (default): into the running turn; it can stop current output. queue: after that turn.") {
		t.Fatal(descs["send"], args["send"])
	}
	// The tool text states the bound of referenced reports.
	if !strings.Contains(args["delegate"]["referenceTaskIds"], "go with the brief, 16 KiB in all.") {
		t.Fatal(args["delegate"]["referenceTaskIds"])
	}
	// Agents in one workspace take turns: the tool text says it (decision).
	if !strings.Contains(args["delegate"]["workspace"], "Agents in one workspace must not edit at once.") ||
		!strings.Contains(args["delegate"]["workspace"], "a reviewer in its worker's.") {
		t.Fatal(args["delegate"])
	}
	// Pulled notices need an ack, a pushed digest none.
	if !strings.Contains(args["notices"]["ack"], "A pushed digest needs no ack.") {
		t.Fatal(args["notices"])
	}
	// tasks with all lists newest first, and the tool text says it.
	if args["tasks"]["all"] != "Also accepted and canceled tasks. Lists newest first." {
		t.Fatal(args["tasks"])
	}
	sort.Strings(names)
	if !slices.Equal(names, toolNames) {
		t.Fatalf("tools = %v", names)
	}
	work := repo(t)

	// providers: the compact list by default; no provider is set up and
	// nothing was read.
	cat := ok(t, use(t, p, "providers", nil, nil))
	if profiles := cat["profiles"].([]any); profiles[0].(map[string]any)["name"] != "fake" {
		t.Fatalf("profiles = %v", profiles)
	}
	if ps := cat["providers"].([]any); len(ps) != 2 || ps[0].(map[string]any)["name"] != "claude" ||
		ps[0].(map[string]any)["available"] != false || ps[0].(map[string]any)["adapter"] != nil || ps[0].(map[string]any)["owner"] != nil ||
		!strings.Contains(cat["next"].(string), "provider") {
		t.Fatalf("providers = %v", cat)
	}
	// A generic profile has no resolved mode and no speed.
	if f := cat["profiles"].([]any)[0].(map[string]any); f["mode"] != nil || f["speed"] != nil || f["available"] != true || f["steer"] == nil {
		t.Fatalf("profile = %v", f)
	}
	// provider: that provider in full, each value with its source, and
	// only fields that help an agent choose: no configured or derived.
	full := ok(t, use(t, p, "providers", map[string]any{"provider": "claude"}, nil))
	if ps := full["providers"].([]any); len(ps) != 1 || ps[0].(map[string]any)["adapter"].(map[string]any)["source"] != "unknown" ||
		ps[0].(map[string]any)["owner"].(map[string]any)["source"] != "owner" || ps[0].(map[string]any)["configured"] != nil ||
		len(full["profiles"].([]any)) != 0 {
		t.Fatalf("providers claude = %v", full)
	}
	if r := use(t, p, "providers", map[string]any{"provider": "gemini"}, nil); !r.IsError || !strings.Contains(r.Text, "unknown provider gemini. Providers: claude, codex.") {
		t.Fatalf("providers gemini = %s", r.Text)
	}
	// A call that names neither a provider nor a profile is refused with both lists.
	if r := use(t, p, "delegate", map[string]any{"cwd": work, "brief": "b"}, nil); !strings.Contains(r.Text, "delegate needs a provider or a profile. Providers: none. Profiles: fake (generic).") {
		t.Fatalf("delegate without a provider or profile = %s", r.Text)
	}
	// delegate, with a generated key
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": work, "brief": "first task"}, nil))
	taskID, contextID := d["taskId"].(string), d["contextId"].(string)
	if wt, _ := d["workspace"].(map[string]any); wt == nil || wt["name"] != "first-task" || wt["branch"] != "cuejack/first-task" || wt["path"] == "" || wt["id"] == "" ||
		!regexp.MustCompile(`^main [0-9a-f]{12} \(current branch\)$`).MatchString(fmt.Sprint(wt["base"])) || len(wt) != 5 {
		t.Fatalf("delegate workspace = %v", d["workspace"])
	}
	if taskID == "" || contextID == "" || d["key"] == "" || d["state"] != task.Submitted {
		t.Fatalf("delegate = %v", d)
	}
	// Nothing was requested or resolved for a generic profile: no options.
	for _, k := range []string{"options", "requested", "resolved", "brief", "cwd"} {
		if _, has := d[k]; has {
			t.Fatalf("delegate carries %s: %v", k, d)
		}
	}
	fails(t, use(t, p, "delegate", map[string]any{"profile": "nope", "cwd": work, "brief": "b"}, nil), service.InvalidArgument)
	// A provider without a launch configuration says why.
	if r := use(t, p, "delegate", map[string]any{"provider": "codex", "cwd": work, "brief": "b"}, nil); !strings.Contains(r.Text, "provider codex is not configured") {
		t.Fatalf("delegate to an unconfigured provider = %s", r.Text)
	}
	for args, want := range map[string]map[string]any{
		"argument brief has the wrong type":            {"brief": 7},
		"argument referenceTaskIds has the wrong type": {"brief": "b", "referenceTaskIds": "task_x"},
		"unknown argument \"colour\"":                  {"brief": "b", "colour": "red"},
	} {
		r := use(t, p, "delegate", want, nil)
		if fails(t, r, service.InvalidArgument); !strings.Contains(r.Text, args) {
			t.Fatalf("want %q in %q", args, r.Text)
		}
	}
	// tasks: compact, with no brief or binding
	r := use(t, p, "tasks", map[string]any{}, nil)
	if list := ok(t, r)["tasks"].([]any); len(list) != 1 || list[0].(map[string]any)["taskId"] != taskID {
		t.Fatalf("tasks = %v", list)
	}
	for _, leak := range []string{"first task", `"originator"`, `"me"`} {
		if strings.Contains(r.Text, leak) {
			t.Fatalf("tasks shows %s: %s", leak, r.Text)
		}
	}
	// tasks takes no state; reason finds what waits.
	if r := use(t, p, "tasks", map[string]any{"state": task.Working}, nil); !strings.Contains(r.Text, "unknown argument") {
		t.Fatalf("tasks state = %v", r.Text)
	}
	// task
	if detail := ok(t, use(t, p, "task", map[string]any{"taskId": taskID, "activity": 5}, nil)); detail["brief"] != nil || detail["briefBytes"] != 10.0 {
		t.Fatalf("task = %v", detail)
	}
	fails(t, use(t, p, "task", map[string]any{"taskId": "task_missing"}, nil), service.NotFound)
	fails(t, use(t, p, "task", map[string]any{}, nil), service.InvalidArgument)
	// send to a task
	m := ok(t, use(t, p, "send", map[string]any{"to": taskID, "text": "also this"}, nil))
	if m["messageId"] == "" || m["key"] == "" || m["taskId"] != taskID {
		t.Fatalf("message = %v", m)
	}
	fails(t, use(t, p, "send", map[string]any{"to": "task_" + strings.Repeat("0", 32), "text": "x"}, nil), service.NotFound)
	fails(t, use(t, p, "send", map[string]any{"to": taskID, "text": "x", "delivery": task.Reject}, nil), service.InvalidArgument)
	fails(t, use(t, p, "send", map[string]any{"to": taskID}, nil), service.InvalidArgument)

	// An executor asks for approval; it reaches the originator as a notice.
	c, _ := store.Context(context.Background(), contextID)
	store.SetIncarnation(context.Background(), c.SessionID, "inc_test")
	a, err := store.NextAttempt(context.Background(), c.SessionID, func(task.Framing) string { return "b" })
	if err != nil || a == nil {
		t.Fatal(err)
	}
	options, _ := json.Marshal([]map[string]string{{"optionId": "allow", "kind": "allow_once"},
		{"optionId": "allow-with-updates", "kind": "allow_always"}, {"optionId": "reject", "kind": "reject_once"}})
	if err := store.Import(context.Background(), c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1},
		{Kind: task.ObsApproval, Turn: 1, Approval: &task.ObservedApproval{HostID: "apr_1", Options: options}}}); err != nil {
		t.Fatal(err)
	}
	// notices: a digest of one line per notice
	digest := ok(t, use(t, p, "notices", map[string]any{"waitSeconds": 1}, nil))["notices"].([]any)
	if len(digest) != 1 {
		t.Fatalf("notices = %v", digest)
	}
	n := digest[0].(map[string]any)
	approvalID := n["approvalId"].(string)
	if n["kind"] != "approval" || n["taskId"] != taskID || n["id"] == "" || approvalID == "" {
		t.Fatalf("notice = %v", n)
	}
	// The entry names the one-time options, never the owner's persistent one.
	if n["options"] != "one-time options: allow (allow), reject (reject)" {
		t.Fatalf("options = %v", n["options"])
	}
	for k := range n {
		if !slices.Contains([]string{"id", "taskId", "executor", "profile", "kind", "outcome", "approvalId", "summary", "options", "next"}, k) {
			t.Fatalf("digest entry carries %s", k)
		}
	}
	// The task's line names the approval to decide and what to do.
	if l := ok(t, use(t, p, "tasks", nil, nil))["tasks"].([]any)[0].(map[string]any); l["reason"] != task.ReasonApproval ||
		l["approvalId"] != approvalID || l["next"] != delivery.Next(task.NoticeApproval) || n["next"] != l["next"] {
		t.Fatalf("tasks line = %v", l)
	}
	fails(t, use(t, p, "notices", map[string]any{"waitSeconds": 99}, nil), service.InvalidArgument)
	// task shows the waiting request in full, without the executor's raw
	// request; respond decides it.
	read := ok(t, use(t, p, "task", map[string]any{"taskId": taskID}, nil))
	ap, _ := read["approval"].(map[string]any)
	if read["approvalId"] != approvalID || ap["approvalId"] != approvalID || ap["request"] != nil || ap["state"] != "pending" {
		t.Fatalf("task approval = %v", read)
	}
	// The persistent option is listed, marked owner-only, and refused.
	listed := ap["options"].([]any)
	if len(listed) != 3 || listed[1].(map[string]any)["ownerOnly"] != true || listed[0].(map[string]any)["ownerOnly"] != nil ||
		listed[2].(map[string]any)["ownerOnly"] != nil {
		t.Fatalf("options = %v", listed)
	}
	refused := use(t, p, "respond", map[string]any{"approvalId": approvalID, "optionId": "allow-with-updates", "reason": "always"}, nil)
	fails(t, refused, service.PermissionDenied)
	if !strings.Contains(refused.Text, "owner-only") {
		t.Fatalf("refusal = %v", refused)
	}
	fails(t, use(t, p, "respond", map[string]any{"approvalId": "apr_missing", "optionId": "allow", "reason": "x"}, nil), service.NotFound)
	fails(t, use(t, p, "respond", map[string]any{"approvalId": approvalID, "reason": "neither"}, nil), service.InvalidArgument)
	fails(t, use(t, p, "respond", map[string]any{"reason": "no id"}, nil), service.InvalidArgument)
	fails(t, use(t, p, "respond", map[string]any{"approvalId": approvalID, "questionId": "q_1", "optionId": "allow", "reason": "both"}, nil), service.InvalidArgument)
	fails(t, use(t, p, "respond", map[string]any{"approvalId": approvalID, "decline": true, "reason": "a question's"}, nil), service.InvalidArgument)
	if dec := ok(t, use(t, p, "respond", map[string]any{"approvalId": approvalID, "optionId": "allow"}, nil)); dec["decision"] != "allow" || dec["state"] == nil || len(dec) != 4 {
		t.Fatalf("respond = %v", dec)
	}
	if read := ok(t, use(t, p, "task", map[string]any{"taskId": taskID}, nil)); read["approval"] != nil || read["approvalId"] != nil {
		t.Fatalf("task after respond = %v", read)
	}
	// ack
	// ack: notices takes the handled ids; with none left, it says nothing more.
	if after := ok(t, use(t, p, "notices", map[string]any{"ack": []string{n["id"].(string)}}, nil)); len(after["notices"].([]any)) != 0 ||
		after["next"] != nil || after["note"] != nil {
		t.Fatalf("notices after ack = %v", after)
	}
	fails(t, use(t, p, "notices", map[string]any{"ack": []string{"ntc_missing"}}, nil), service.NotFound)
	// task with waitSeconds returns at the task's next step, with its line
	// when it asks for activity.
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = store.Import(context.Background(), c.SessionID, 2, 3, []task.Observation{{Kind: task.ObsActivity, Turn: 1, Line: "tool: next step"}})
		_ = daemonCommits(dir)
	}()
	began := time.Now()
	waited := ok(t, use(t, p, "task", map[string]any{"taskId": taskID, "waitSeconds": 10, "activity": 5}, nil))
	if time.Since(began) > 5*time.Second || !strings.Contains(fmt.Sprint(waited["activity"]), "tool: next step") {
		t.Fatalf("task after waiting %s = %v", time.Since(began), waited["activity"])
	}
	fails(t, use(t, p, "task", map[string]any{"taskId": taskID, "waitSeconds": 31}, nil), service.InvalidArgument)
	// accept needs a report: the task's line says so.
	early := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{taskID}}, nil))
	if l := early["tasks"].([]any)[0].(map[string]any); !strings.HasPrefix(fmt.Sprint(l["error"]), "conflict: ") || early["contexts"] != nil {
		t.Fatalf("accept before a report = %v", early)
	}
	if err := store.Import(context.Background(), c.SessionID, 3, 4, []task.Observation{{Kind: task.ObsReport, AttemptID: a.ID,
		Report: &task.ObservedReport{Outcome: "succeeded", Summary: "all done\nwith details"}}}); err != nil {
		t.Fatal(err)
	}
	if acc := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{taskID}}, nil)); acc["tasks"].([]any)[0].(map[string]any)["outcome"] != service.Accepted ||
		len(acc) != 1 {
		t.Fatalf("accept = %v", acc)
	}
	fails(t, use(t, p, "accept", map[string]any{"taskId": taskID}, nil), service.InvalidArgument)
	// The profile's adapter reported its capabilities: providers keeps the
	// derived steer and leaves the raw capabilities to the owner.
	if err := store.Import(context.Background(), c.SessionID, 4, 5, []task.Observation{{Kind: task.ObsCapabilities,
		Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)}}); err != nil {
		t.Fatal(err)
	}
	if f := ok(t, use(t, p, "providers", nil, nil))["profiles"].([]any)[0].(map[string]any); f["capabilities"] != nil || f["steer"] != "supported" {
		t.Fatalf("profile = %v", f)
	}
	// cancel
	other := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": work, "brief": "second"}, nil))
	if cn := ok(t, use(t, p, "cancel", map[string]any{"taskId": other["taskId"]}, nil)); cn["state"] != task.Canceled || cn["workspace"] != nil {
		t.Fatalf("cancel = %v", cn)
	}
	// accept with close also closes the context of a task that ended
	// without a report: nothing to accept, but the context closes, and
	// nothing of it stays that its line would name.
	none := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{other["taskId"].(string)}, "close": true}, nil))
	if l := none["tasks"].([]any)[0].(map[string]any); !strings.HasPrefix(fmt.Sprint(l["error"]), "conflict: The task ended without a report") {
		t.Fatalf("accept canceled = %v", none)
	}
	if cl := none["contexts"].([]any)[0].(map[string]any); cl["closed"] != true || cl["contextId"] != other["contextId"] || len(cl) != 2 {
		t.Fatalf("accept canceled contexts = %v", none)
	}
	// Without close, a task without a report is a conflict line and nothing closes.
	if l := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{other["taskId"].(string)}}, nil)); l["contexts"] != nil {
		t.Fatalf("accept without close = %v", l)
	}
	// accept with taskIds and close: one line per id, then the close of each
	// context of an accepted task. taskID was accepted before; accepting it
	// again with close closes its context.
	many := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{taskID, "tsk_missing"}, "close": true}, nil))
	lines := many["tasks"].([]any)
	if len(lines) != 2 || lines[0].(map[string]any)["outcome"] != service.AlreadyAccepted ||
		!strings.HasPrefix(fmt.Sprint(lines[1].(map[string]any)["error"]), "not_found: ") {
		t.Fatalf("accept many = %v", many)
	}
	if cs := many["contexts"].([]any); len(cs) != 1 || cs[0].(map[string]any)["closed"] != true {
		t.Fatalf("accept many contexts = %v", cs)
	}
	fails(t, use(t, p, "accept", map[string]any{"close": true}, nil), service.InvalidArgument)
	// unknown tool is a protocol error
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Call(ctx, "tools/call", map[string]any{"name": "steal"}, nil); err == nil {
		t.Fatal("an unknown tool was called")
	}
}

// Codex binds each call to _meta.threadId; a subagent shares the root's
// sessionId but gets its own tasks. A call without threadId is refused.
func TestCodexBindsThreadID(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, &codex.Binder{})
	work := repo(t)
	parent := map[string]any{"threadId": "thr-parent", "sessionId": "thr-parent", "windowId": "thr-parent:0"}
	sub := map[string]any{"threadId": "thr-sub", "sessionId": "thr-parent", "windowId": "thr-sub:0"}
	mine := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": work, "brief": "parent's"}, parent))
	theirs := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": work, "brief": "subagent's"}, sub))
	ids := func(meta any) []string {
		var out []string
		for _, v := range ok(t, use(t, p, "tasks", nil, meta))["tasks"].([]any) {
			out = append(out, v.(map[string]any)["taskId"].(string))
		}
		return out
	}
	if got := ids(parent); !slices.Equal(got, []string{mine["taskId"].(string)}) {
		t.Fatalf("parent sees %v", got)
	}
	if got := ids(sub); !slices.Equal(got, []string{theirs["taskId"].(string)}) {
		t.Fatalf("subagent sees %v", got)
	}
	fails(t, use(t, p, "task", map[string]any{"taskId": mine["taskId"]}, sub), service.NotFound)
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	all, err := owner.Tasks(context.Background(), service.TasksQuery{All: true})
	if err != nil {
		t.Fatal(err)
	}
	bound := map[string]string{}
	for _, tk := range all.Tasks {
		bound[tk.ID] = tk.Originator
	}
	if bound[mine["taskId"].(string)] != "codex:thr-parent" || bound[theirs["taskId"].(string)] != "codex:thr-sub" {
		t.Fatalf("bindings = %v", bound)
	}
	r := use(t, p, "tasks", nil, map[string]any{"sessionId": "thr-parent"})
	fails(t, r, service.PermissionDenied)
	if !strings.Contains(r.Text, "threadId") {
		t.Fatal(r.Text)
	}
	fails(t, use(t, p, "providers", nil, nil), service.PermissionDenied)
}

// An explicit originator binds every call, whatever the client's _meta says.
func TestExplicitOriginator(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("pi:session-1"))
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b"}, map[string]any{"threadId": "ignored"}))
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	tk, err := owner.Task(context.Background(), d["taskId"].(string), service.TaskQuery{})
	if err != nil || tk.Originator != "pi:session-1" {
		t.Fatalf("originator = %q %v", tk.Originator, err)
	}
}

// A Claude-mode server binds each call to the session id the Mod wrote into

// liveness is the daemon's liveness read as a binder takes it: the session
// resolves first (relay.go).
func liveness(c Service) func(context.Context, string) (harness.Live, error) {
	return func(ctx context.Context, id string) (harness.Live, error) {
		role, err := c.Resolve(ctx, id)
		if err != nil {
			return harness.Live{}, err
		}
		l, err := c.Liveness(ctx, role)
		return harness.Live{Live: l.Live, Reason: l.Reason}, err
	}
}

// The Claude binder serves only a live session that its Mod named; otherwise
// it fails closed and says what to check. Other clients reject the
// session_id argument as unknown.
func TestClaudeBindsLiveSessions(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(claudePull{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	p := originatorPeer(t, dir, claude.Binder{CallSession: agentOf(t, dir).TakeCallSession, Liveness: liveness(agentOf(t, dir))})
	// The Mod registers and releases its waiter on the agent socket.
	mod := local.NewClient(dir, service.Agent)
	defer mod.Close()
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
	if n := len(call(t, p, "tools/list", nil)["tools"].([]any)); n != len(toolNames) {
		t.Fatalf("%d tools", n)
	}
	work := repo(t)
	brief := func(session string) map[string]any {
		args := map[string]any{"brief": "b", "profile": "fake", "cwd": work}
		if session != "" {
			args[claude.SessionField] = session
		}
		return args
	}
	// No Mod: every tool fails closed and names what to check.
	for _, name := range toolNames {
		r := use(t, p, name, brief(""), map[string]any{"claudecode/toolUseId": "toolu_1"})
		fails(t, r, service.PermissionDenied)
		if !strings.Contains(r.Text, "Mod did not name it") || !strings.Contains(r.Text, "claude plugin list") {
			t.Fatal(r.Text)
		}
	}
	// A session id no Mod registered.
	r := use(t, p, "delegate", brief("s1"), nil)
	fails(t, r, service.PermissionDenied)
	if !strings.Contains(r.Text, "session s1 has no live Cuejack Mod") || !strings.Contains(r.Text, "ever registered") {
		t.Fatal(r.Text)
	}
	// A live session: the call is bound to it and the field never reaches
	// the tool's strict decode.
	if _, err := mod.RegisterWaiter(context.Background(), service.WaiterRequest{Originator: "claude:s1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	// The Mod names the call's session before it comes.
	name := func(id, session string) error {
		return mod.Call(context.Background(), "POST", "/v1/calls", service.CallSessionRequest{Call: id, Session: session}, &struct{}{})
	}
	if err := name("toolu_2", "claude:s1"); err != nil {
		t.Fatal(err)
	}
	d := ok(t, use(t, p, "delegate", brief(""), map[string]any{"claudecode/toolUseId": "toolu_2"}))
	// The pair is used once.
	fails(t, use(t, p, "tasks", map[string]any{}, map[string]any{"claudecode/toolUseId": "toolu_2"}), service.PermissionDenied)
	// A Mod loaded before this build writes the session into the arguments.
	ok(t, use(t, p, "tasks", map[string]any{claude.SessionField: "s1"}, nil))
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	tk, err := owner.Task(context.Background(), d["taskId"].(string), service.TaskQuery{})
	if err != nil || tk.Originator != "claude:s1" {
		t.Fatalf("originator = %q %v", tk.Originator, err)
	}
	fails(t, use(t, p, "tasks", map[string]any{claude.SessionField: "s1", "bogus": 1}, nil), service.InvalidArgument)
	// After the session releases its waiter (/clear or exit), calls fail closed.
	if _, err := mod.ReleaseWaiter(context.Background(), service.WaiterRequest{Originator: "claude:s1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	r = use(t, p, "tasks", map[string]any{claude.SessionField: "s1"}, nil)
	fails(t, r, service.PermissionDenied)
	if !strings.Contains(r.Text, "released") {
		t.Fatal(r.Text)
	}
	// Another client never accepts the injected field.
	explicit := originatorPeer(t, dir, Explicit("me"))
	fails(t, use(t, explicit, "tasks", map[string]any{claude.SessionField: "s1"}, nil), service.InvalidArgument)
}

// claim moves a task's originator role to the caller: its notices, reads and
// control.
func TestClaimToolMovesTheRole(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	old := originatorPeer(t, dir, Explicit("old"))
	fork := originatorPeer(t, dir, Explicit("fork"))
	d := ok(t, use(t, old, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "work"}, nil))
	id := d["taskId"].(string)
	fails(t, use(t, fork, "task", map[string]any{"taskId": id}, nil), service.NotFound)
	got := ok(t, use(t, fork, "claim", map[string]any{"taskIds": []string{id}}, nil))
	claimed := got["claimed"].([]any)[0].(map[string]any)
	if claimed["taskId"] != id || claimed["routeVersion"].(float64) != 2 {
		t.Fatalf("claim = %v", got)
	}
	ok(t, use(t, fork, "task", map[string]any{"taskId": id}, nil))
	fails(t, use(t, old, "task", map[string]any{"taskId": id}, nil), service.NotFound)
	fails(t, use(t, old, "cancel", map[string]any{"taskId": id, "reason": "x"}, nil), service.NotFound)
	ok(t, use(t, fork, "cancel", map[string]any{"taskId": id, "reason": "mine now"}, nil))
	fails(t, use(t, fork, "claim", map[string]any{"taskIds": []string{"task_unknown"}}, nil), service.NotFound)
}

// claudePull registers the "claude" prefix as a pull plugin, as the daemon's
// composition root does with the Claude plugin.
type claudePull struct{}

func (claudePull) Name() string                       { return "claude" }
func (claudePull) Kind() harness.Kind                 { return harness.Pull }
func (claudePull) CheckAddress(json.RawMessage) error { return fmt.Errorf("no address") }

// no_reply_needed changes nothing and says one short thing: that the user
// wrote, when the session's own report says so.
func TestNoReplyNeeded(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(claudePull{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	ctx := context.Background()
	mod := local.NewClient(dir, service.Agent)
	defer mod.Close()
	if _, err := mod.RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:s1", Waiter: "w1"}); err != nil {
		t.Fatal(err)
	}
	p := originatorPeer(t, dir, Explicit("claude:s1"))
	answers := func(want string) {
		t.Helper()
		if r := use(t, p, delivery.NoReplyTool, map[string]any{"note": "sent to review"}, nil); r.IsError != (want != "Noted.") || r.Text != want || r.Structured != nil {
			t.Fatalf("%+v, want %q", r, want)
		}
	}
	answers("Noted.") // no report yet
	const wrote = "Not ended. Answer what your user wrote, or else tell them in short what happened."
	for i, c := range []struct{ activity, want string }{
		{`{"turnId":"t1","state":"working","asked":true}`, wrote},
		{`{"turnId":"t2","state":"working","asked":false}`, "Noted."},
		{`{"turnId":"t2","state":"idle","asked":true}`, "Noted."},
		{`{"turnId":"t3","state":"working","asked":true}`, wrote},
	} {
		in := service.ObserveRequest{Originator: "claude:s1", Waiter: "w1", Seq: int64(i + 1), Activity: json.RawMessage(c.activity)}
		if err := mod.Call(ctx, "POST", "/v1/agents/observe", in, &struct{}{}); err != nil {
			t.Fatal(err)
		}
		answers(c.want)
	}
	// Another load of the session: the old one's report says nothing of its turn.
	if _, err := mod.RegisterWaiter(ctx, service.WaiterRequest{Originator: "claude:s1", Waiter: "w2"}); err != nil {
		t.Fatal(err)
	}
	answers("Noted.")
	if r := use(t, p, delivery.NoReplyTool, map[string]any{"note": strings.Repeat("字", MaxNoReplyNote)}, nil); r.IsError {
		t.Fatalf("%+v", r)
	}
	fails(t, use(t, p, delivery.NoReplyTool, map[string]any{"note": strings.Repeat("字", MaxNoReplyNote+1)}, nil), service.InvalidArgument)
	fails(t, use(t, p, delivery.NoReplyTool, map[string]any{"reason": "x"}, nil), service.InvalidArgument)

	// Every client that delegates has the tool, Claude Code from the start; an
	// executor that may delegate has not.
	listed := func(b Binder) map[string]any {
		for _, v := range call(t, originatorPeer(t, dir, b), "tools/list", nil)["tools"].([]any) {
			if tool := v.(map[string]any); tool["name"] == delivery.NoReplyTool {
				return tool
			}
		}
		return nil
	}
	for _, b := range []Binder{Explicit("me"), &codex.Binder{}, &Joined{}} {
		if tool := listed(b); tool == nil || tool["_meta"].(map[string]any)["anthropic/alwaysLoad"] != true {
			t.Fatalf("%T: %v", b, tool)
		}
	}
	if tool := listed(Nested{Inner: Explicit("me"), Allowed: func(context.Context) (bool, error) { return true, nil }}); tool != nil {
		t.Fatal("an executor sees", tool)
	}
}

func TestFailureSaysHowToRetry(t *testing.T) {
	t.Parallel()
	down := &service.Error{Code: service.Unavailable, Message: "down"}
	for _, c := range []struct {
		err  error
		want string
	}{
		{retry{err: down, key: "k1"}, "unavailable: down (to retry, call again with key k1)"},
		{retry{err: down}, "unavailable: down (to retry, repeat the identical call within 10 minutes; it returns the original if this one was recorded)"},
		{retry{err: &service.Error{Code: service.Internal, Message: "x"}, values: true}, "internal: x (to retry, call again with the same values; a repeat is recorded once)"},
		{retry{err: &service.Error{Code: service.Conflict, Message: "used"}, key: "k1"}, "conflict: used"},
	} {
		r := failure(c.err)
		if r.Text != c.want || !r.IsError {
			t.Errorf("failure(%v) = %q, want %q", c.err, r.Text, c.want)
		}
		var rt retry
		if errors.As(c.err, &rt) && rt.key != "" && r.Structured.(map[string]any)["error"].(map[string]any)["key"] != rt.key {
			t.Errorf("the caller's key is not in the error: %v", r.Structured)
		}
	}
}

// A delegate or message whose reply was lost is repeated without a key and
// returns the original, marked deduplicated (across a daemon restart:
// TestClientRepeatsLostReplies in local). A caller's key is returned on
// errors; a different key is new work.
func TestRequestKeyRetry(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	work := repo(t)
	args := map[string]any{"profile": "fake", "cwd": work, "brief": "once"}
	first := ok(t, use(t, p, "delegate", args, nil))
	if first["key"] == "" || first["deduplicated"] != nil {
		t.Fatalf("first = %v", first)
	}
	// The reply to first was lost; the agent repeats the call.
	again := ok(t, use(t, p, "delegate", args, nil))
	if again["taskId"] != first["taskId"] || again["key"] != first["key"] || again["deduplicated"] != true {
		t.Fatalf("lost reply repeated: %v then %v", first, again)
	}
	// The returned key repeats too; a different key is a second task.
	args["key"] = first["key"]
	if same := ok(t, use(t, p, "delegate", args, nil)); same["taskId"] != first["taskId"] {
		t.Fatalf("same key: %v", same)
	}
	args["key"] = "another"
	if second := ok(t, use(t, p, "delegate", args, nil)); second["taskId"] == first["taskId"] || second["deduplicated"] != nil {
		t.Fatalf("a new key: %v", second)
	}
	args["brief"] = "different"
	r := use(t, p, "delegate", args, nil)
	if fails(t, r, service.Conflict); r.Structured["error"].(map[string]any)["key"] != "another" {
		t.Fatalf("the caller's key is not in the error: %v", r.Structured)
	}
	// send to a task: a lost reply repeated without a key is the same message.
	msg := map[string]any{"to": first["taskId"], "text": "more"}
	m1 := ok(t, use(t, p, "send", msg, nil))
	m2 := ok(t, use(t, p, "send", msg, nil))
	if m2["messageId"] != m1["messageId"] || m2["key"] != m1["key"] || m2["deduplicated"] != true {
		t.Fatalf("lost message reply: %v then %v", m1, m2)
	}
	msg["key"] = "mine"
	if m3 := ok(t, use(t, p, "send", msg, nil)); m3["messageId"] == m1["messageId"] {
		t.Fatalf("a new message key: %v", m3)
	}
}

func TestTasksToolPages(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	work := repo(t)
	var first string
	for i := range 101 {
		d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": work, "brief": fmt.Sprintf("task %d", i)}, nil))
		if i == 0 {
			first = d["taskId"].(string)
		}
	}
	ok(t, use(t, p, "cancel", map[string]any{"taskId": first, "reason": "not needed"}, nil))
	count := func(args map[string]any) (n, pages int) {
		for {
			page := ok(t, use(t, p, "tasks", args, nil))
			n, pages = n+len(page["tasks"].([]any)), pages+1
			next, _ := page["nextCursor"].(string)
			if next == "" {
				return n, pages
			}
			args["cursor"] = next
		}
	}
	if n, pages := count(map[string]any{}); n != 100 || pages != 100/tasksPage {
		t.Fatalf("open: %d tasks on %d pages", n, pages)
	}
	if n, pages := count(map[string]any{"all": true}); n != 101 || pages != 100/tasksPage+1 {
		t.Fatalf("all: %d tasks on %d pages", n, pages)
	}
	fails(t, use(t, p, "tasks", map[string]any{"cursor": "bogus"}, nil), service.InvalidArgument)
}

func TestTasksBranchesView(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	if got := ok(t, use(t, p, "tasks", map[string]any{"view": "branches"}, nil)); len(got["branches"].([]any)) != 0 {
		t.Fatalf("empty = %v", got)
	}
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "Fix it", "worktree": false}, nil))
	got := ok(t, use(t, p, "tasks", map[string]any{"view": "branches"}, nil))
	b := got["branches"].([]any)
	if len(b) != 1 {
		t.Fatalf("branches = %v", got)
	}
	tk := b[0].(map[string]any)["tasks"].([]any)[0].(map[string]any)
	if tk["taskId"] != d["taskId"] || tk["contextId"] != d["contextId"] || tk["title"] != "Fix it" || tk["waitsFor"] == "" {
		t.Fatalf("task = %v", tk)
	}
	fails(t, use(t, p, "tasks", map[string]any{"view": "branches", "all": true}, nil), service.InvalidArgument)
	fails(t, use(t, p, "tasks", map[string]any{"view": "runs"}, nil), service.InvalidArgument)
}

// A Codex thread's first call registers the CODEX_HOME this server was
// configured with as its delivery address; with none known, nothing is
// registered and the calls still work.
func TestCodexRegistersDeliveryAddress(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	register := func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := c.RegisterOriginator(ctx, service.RegisterRequest{Originator: id, Address: address})
		return err
	}
	p := originatorPeer(t, dir, &codex.Binder{Home: "/codex/home", Register: register})
	ok(t, use(t, p, "tasks", nil, map[string]any{"threadId": "thr-1"}))
	ok(t, use(t, p, "tasks", nil, map[string]any{"threadId": "thr-1"}))
	unknown := originatorPeer(t, dir, &codex.Binder{Register: register})
	ok(t, use(t, unknown, "tasks", nil, map[string]any{"threadId": "thr-2"}))
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	page, err := owner.Originators(context.Background(), "codex", "")
	if err != nil || len(page.Originators) != 1 {
		t.Fatalf("originators = %+v, %v", page, err)
	}
	if r := page.Originators[0]; r.Originator != "codex:thr-1" || string(r.Address) != `{"codexHome":"/codex/home"}` || r.Kind != "push" {
		t.Fatalf("registration = %+v", r)
	}
	// A thread its Codex hosts outside the shared app-server is told at
	// delegate and notices, plainly, instead of waiting silently.
	var probed []string
	probe := func(_ context.Context, thread string) error {
		probed = append(probed, thread)
		return errors.New("the shared Codex app-server has not loaded the thread")
	}
	embedded := originatorPeer(t, dir, &codex.Binder{Home: "/codex/home", Register: register, Probe: probe})
	d := ok(t, use(t, embedded, "delegate", map[string]any{"profile": "fake", "cwd": t.TempDir(), "brief": "b", "worktree": false},
		map[string]any{"threadId": "thr-3"}))
	if why, _ := d["pushDelivery"].(string); !strings.HasPrefix(why, "Direct control is unavailable: the shared Codex app-server") || !strings.Contains(why, "queued-wake status are unverified") {
		t.Fatalf("delegate = %v", d)
	}
	n := ok(t, use(t, embedded, "notices", nil, map[string]any{"threadId": "thr-3"}))
	if why, _ := n["pushDelivery"].(string); !strings.Contains(why, "has not loaded the thread") || strings.Join(probed, ",") != "thr-3,thr-3" {
		t.Fatalf("notices = %v (probed %v)", n, probed)
	}
	// With nested delegation allowed, the executor's Codex binder is wrapped:
	// its diagnostics still reach the result.
	inc, _ := executorSession(t, dir, "orch")
	nested := originatorPeer(t, dir, Nested{Inner: &codex.Binder{Home: "/codex/home", Register: register, Probe: probe},
		Allowed: func(context.Context) (bool, error) { return true, nil }, Incarnation: inc})
	nd := ok(t, use(t, nested, "delegate", map[string]any{"profile": "fake", "cwd": t.TempDir(), "brief": "nested", "worktree": false},
		map[string]any{"threadId": "thr-5"}))
	nn := ok(t, use(t, nested, "notices", nil, map[string]any{"threadId": "thr-5"}))
	if !strings.Contains(fmt.Sprint(nd["pushDelivery"]), "has not loaded the thread") || !strings.Contains(fmt.Sprint(nn["pushDelivery"]), "has not loaded the thread") {
		t.Fatalf("nested delegate = %v, notices = %v", nd, nn)
	}
	if b := (Nested{Inner: Explicit("me")}); b.PushDelivery(context.Background(), "me") != "" {
		t.Fatal("a binder without push diagnostics gained some")
	}
	reachable := originatorPeer(t, dir, &codex.Binder{Home: "/codex/home", Register: register, Probe: func(context.Context, string) error { return nil }})
	if d := ok(t, use(t, reachable, "delegate", map[string]any{"profile": "fake", "cwd": t.TempDir(), "brief": "b2", "worktree": false},
		map[string]any{"threadId": "thr-4"})); d["pushDelivery"] != nil {
		t.Fatalf("reachable delegate = %v", d)
	}
	if n := ok(t, use(t, unknown, "notices", nil, map[string]any{"threadId": "thr-2"})); !strings.Contains(fmt.Sprint(n["pushDelivery"]), "does not know its CODEX_HOME") {
		t.Fatalf("notices without a Codex home = %v", n)
	}
	// A daemon without the plugin refuses the address; the call still works.
	bare := stateDir(t)
	startDaemonWith(t, bare, nil)
	bc := agentOf(t, bare)
	var log strings.Builder
	p = originatorPeer(t, bare, &codex.Binder{Home: "/codex/home", Log: &log, Register: func(ctx context.Context, id string, a json.RawMessage) error {
		_, err := bc.RegisterOriginator(ctx, service.RegisterRequest{Originator: id, Address: a})
		return err
	}})
	ok(t, use(t, p, "tasks", nil, map[string]any{"threadId": "thr-1"}))
	if !strings.Contains(log.String(), "no delivery plugin") {
		t.Fatalf("log = %q", log.String())
	}
}

// Inside an executor session every originator tool is refused until the
// owner allows nested delegation; tools/list still answers.
func TestNestedDelegationIsRefused(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	c := agentOf(t, dir)
	allowed := func(ctx context.Context) (bool, error) {
		s, err := c.Settings(ctx)
		return s.NestedDelegation, err
	}
	// Nested delegation is off when the server starts: it lists no tools and
	// gives no instructions, in both eras, and says why on stderr.
	var log strings.Builder
	p := originatorPeerLog(t, dir, Nested{Inner: Explicit("me"), Allowed: allowed}, &log)
	hello := call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
	discover := call(t, p, "server/discover", map[string]any{"_meta": modernMeta("Claude Code")})
	if hello["instructions"] != nil || discover["instructions"] != nil {
		t.Fatalf("instructions in an executor: %v %v", hello, discover)
	}
	for _, params := range []any{nil, map[string]any{"_meta": modernMeta("Claude Code")}} {
		if tools, ok := call(t, p, "tools/list", params)["tools"].([]any); !ok || len(tools) != 0 {
			t.Fatalf("tools/list %v = %v", params, tools)
		}
	}
	if !strings.Contains(log.String(), "no originator tools are listed: this is an executor session and nested delegation is off") {
		t.Fatalf("log = %q", log.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Call(ctx, "tools/call", map[string]any{"name": "delegate", "arguments": map[string]any{"brief": "b"}}, nil); err == nil {
		t.Fatal("a hidden tool was called")
	}
	owner := local.NewClient(dir, service.Owner)
	defer owner.Close()
	setNested := func(on bool) {
		t.Helper()
		s, err := owner.Settings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := owner.UpdateSettings(context.Background(), service.SettingsPatch{Revision: &s.Revision, NestedDelegation: &on}); err != nil {
			t.Fatal(err)
		}
	}
	// The owner's switch applies to servers that start after it.
	setNested(true)
	inc, _ := executorSession(t, dir, "orch")
	p = originatorPeer(t, dir, Nested{Inner: Explicit("me"), Allowed: allowed, Incarnation: inc})
	if n := len(call(t, p, "tools/list", nil)["tools"].([]any)); n != len(toolNames)-1 { // all but no_reply_needed
		t.Fatalf("%d tools", n)
	}
	ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "nested"}, nil))
	// Turned off again, every call of a running server is refused at once.
	setNested(false)
	for _, name := range toolNames {
		if name == delivery.NoReplyTool {
			continue
		}
		r := use(t, p, name, map[string]any{"brief": "b", "profile": "fake", "cwd": t.TempDir()}, nil)
		fails(t, r, service.PermissionDenied)
		// It names the way on and no command that turns the guard off.
		if !strings.Contains(r.Text, "nested delegation is disabled") || !strings.Contains(r.Text, "task_done") ||
			strings.Contains(r.Text, "cuejack admin") || strings.Contains(r.Text, "--nested-delegation") {
			t.Fatal(r.Text)
		}
	}
	// The parent task of the executor session, and the nested one.
	if all, err := owner.Tasks(context.Background(), service.TasksQuery{All: true}); err != nil || len(all.Tasks) != 2 {
		t.Fatalf("tasks = %v %v", all, err)
	}
	// An unreachable daemon hides the tools and refuses calls, rather than allows.
	unreadable := func(ctx context.Context) (bool, error) {
		cc := local.NewClient(stateDir(t), service.Agent)
		defer cc.Close()
		s, err := cc.Settings(ctx)
		return s.NestedDelegation, err
	}
	if why := (Nested{Inner: Explicit("me"), Allowed: unreadable}).Hidden(context.Background()); !strings.Contains(why, "cannot be read") {
		t.Fatalf("hidden = %q", why)
	}
	gone := originatorPeer(t, dir, Nested{Inner: Explicit("me"), Allowed: unreadable})
	if tools := call(t, gone, "tools/list", nil)["tools"].([]any); len(tools) != 0 {
		t.Fatal(tools)
	}
	if _, _, err := (Nested{Inner: Explicit("me"), Allowed: unreadable}).Bind(context.Background(), harness.Call{}); err == nil {
		t.Fatal("an unreadable setting allowed a call")
	}
}

// repo is a temporary git repository with one commit on main, so delegations
// resolve their default worktree. Git runs with a fixed identity and no signing.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=fixture", "-c", "user.email=fixture@invalid", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// A Codex thread joins the roster at its first call, once. The agents tool
// lists it compactly as unverifiable while no app-server answers (absence
// is not death), never with its thread id; agent reads one by handle.
func TestCodexThreadJoinsTheRoster(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	joins := 0
	join := func(ctx context.Context, id string, address json.RawMessage) error {
		joins++
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}
	p := originatorPeer(t, dir, &codex.Binder{Home: "/codex/home", Join: join})
	meta := map[string]any{"threadId": "thr-1"}
	r := use(t, p, "agents", nil, meta)
	fails(t, r, service.InvalidArgument)
	if !strings.Contains(r.Text, "scope machine") {
		t.Fatal(r.Text)
	}
	list := ok(t, use(t, p, "agents", map[string]any{"scope": "all"}, meta))
	agents := list["agents"].([]any)
	if joins != 1 || len(agents) != 1 || list["scope"] != "all" || list["notCovered"] == nil {
		t.Fatalf("joins %d, list %v", joins, list)
	}
	a := agents[0].(map[string]any)
	handle, _ := a["handle"].(string)
	if !strings.HasPrefix(handle, "codex-cli-") || a["status"] != task.StatusUnverifiable || a["you"] != true || a["name"] != task.Nickname(handle) ||
		a["kind"] != task.KindSession {
		t.Fatal(a)
	}
	work := t.TempDir()
	if in := ok(t, use(t, p, "agents", map[string]any{"cwd": work}, meta)); len(in["agents"].([]any)) != 0 {
		t.Fatal("another workspace lists the thread", in)
	}
	d := use(t, p, "agents", map[string]any{"agent": handle}, meta)
	shown := ok(t, d)
	if shown["handle"] != handle || shown["status"] != task.StatusUnverifiable || strings.Contains(d.Text, "thr-1") {
		t.Fatal(d.Text)
	}
	fails(t, use(t, p, "agents", map[string]any{"agent": "nobody", "scope": "machine"}, meta), service.NotFound)
	fails(t, use(t, p, "agents", map[string]any{"agent": handle, "gone": true}, meta), service.InvalidArgument)
}

// send: a message whose reply was lost is repeated by the model after its
// MCP server reconnected (and the daemon restarted); the identical call
// returns the original receipt, and so does the same key. The recipient's
// notices carry the full multi-line text and the sender's handle.
func TestSendRetryAfterReconnect(t *testing.T) {
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	stop := startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	join := func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}
	connect := func() *acp.Peer {
		p := originatorPeer(t, dir, &codex.Binder{Join: join})
		call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
		return p
	}
	a, b := map[string]any{"threadId": "thr-a"}, map[string]any{"threadId": "thr-b"}
	p := connect()
	handle := func(meta map[string]any) string {
		for _, x := range ok(t, use(t, p, "agents", map[string]any{"scope": "machine"}, meta))["agents"].([]any) {
			if x := x.(map[string]any); x["you"] == true {
				return x["handle"].(string)
			}
		}
		t.Fatal("not on the roster", meta)
		return ""
	}
	from, to := handle(a), handle(b)
	text := "Line one.\n\nLine three, with \"quotes\" and a tab:\tend.\n"
	args := map[string]any{"to": to, "text": text}
	first := ok(t, use(t, p, "send", args, a))
	if first["status"] != task.MessageQueued || first["to"] != to || first["deduplicated"] != nil || first["key"] == "" {
		t.Fatal(first)
	}
	// The reply was lost; the MCP server reconnects and the daemon restarts.
	stop()
	startDaemonWith(t, dir, plugins)
	p = connect()
	again := ok(t, use(t, p, "send", args, a))
	if again["messageId"] != first["messageId"] || again["key"] != first["key"] || again["thread"] != first["thread"] || again["deduplicated"] != true {
		t.Fatalf("lost reply repeated: %v then %v", first, again)
	}
	args["key"] = "send-key"
	keyed := ok(t, use(t, p, "send", args, a))
	p = connect()
	if same := ok(t, use(t, p, "send", args, a)); same["messageId"] != keyed["messageId"] || keyed["messageId"] == first["messageId"] {
		t.Fatalf("same key: %v then %v", keyed, same)
	}
	got := ok(t, use(t, p, "notices", nil, b))["notices"].([]any)
	if len(got) != 2 {
		t.Fatal(got)
	}
	n := got[0].(map[string]any)
	if n["kind"] != task.NoticeMessage || n["text"] != text || n["from"] != from || n["messageId"] != first["messageId"] ||
		n["thread"] != first["thread"] || n["taskId"] != nil {
		t.Fatal(n)
	}
	// A reply joins the thread and counts the second hop.
	reply := ok(t, use(t, p, "send", map[string]any{"to": from, "text": "ok", "replyTo": n["messageId"]}, b))
	if reply["thread"] != first["thread"] || reply["hop"] != float64(2) {
		t.Fatal(reply)
	}
	// No turn Cuejack can see: an interrupt falls back to queue, and says so.
	q := ok(t, use(t, p, "send", map[string]any{"to": to, "text": "x", "delivery": "interrupt"}, a))
	if q["delivery"] != task.DeliveryQueue || !strings.Contains(q["deliveryNote"].(string), "queued") {
		t.Fatal(q)
	}
	fails(t, use(t, p, "send", map[string]any{"to": to, "text": "x", "delivery": "later"}, a), service.InvalidArgument)
}

// A peer task over MCP: delegate with to, its lost reply repeated after a
// reconnect and a daemon restart returns the original task; the peer reads
// the task in its notices, reports, and a report repeated after a restart
// keeps the first.
func TestPeerTaskRetryAfterReconnect(t *testing.T) {
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	stop := startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	join := func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}
	connect := func() *acp.Peer {
		p := originatorPeer(t, dir, &codex.Binder{Join: join})
		call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
		return p
	}
	lead, peer := map[string]any{"threadId": "thr-lead"}, map[string]any{"threadId": "thr-peer"}
	p := connect()
	handle := func(meta map[string]any) string {
		for _, x := range ok(t, use(t, p, "agents", map[string]any{"scope": "machine"}, meta))["agents"].([]any) {
			if x := x.(map[string]any); x["you"] == true {
				return x["handle"].(string)
			}
		}
		t.Fatal("not on the roster", meta)
		return ""
	}
	_, hp := handle(lead), handle(peer)
	args := map[string]any{"to": hp, "brief": "check the tests\nand report"}
	first := ok(t, use(t, p, "delegate", args, lead))
	if first["assignee"] != hp || first["state"] != task.Submitted {
		t.Fatal(first)
	}
	stop()
	stop = startDaemonWith(t, dir, plugins)
	p = connect()
	again := ok(t, use(t, p, "delegate", args, lead))
	if again["taskId"] != first["taskId"] || again["deduplicated"] != true {
		t.Fatalf("lost reply repeated: %v then %v", first, again)
	}
	got := ok(t, use(t, p, "notices", nil, peer))["notices"].([]any)
	if len(got) != 1 {
		t.Fatal(got)
	}
	n := got[0].(map[string]any)
	if n["kind"] != task.NoticeAssigned || n["taskId"] != first["taskId"] || n["text"] != "check the tests\nand report" || n["attemptId"] == nil {
		t.Fatal(n)
	}
	// The peer's task list names the attempt to answer with, and how.
	if l := ok(t, use(t, p, "tasks", map[string]any{"assigned": true}, peer))["tasks"].([]any)[0].(map[string]any); l["attemptId"] != n["attemptId"] ||
		l["next"] != delivery.Next(task.NoticeAssigned) || n["next"] != l["next"] {
		t.Fatal("assigned line", l)
	}
	ok(t, use(t, p, "notices", map[string]any{"ack": []string{n["id"].(string)}}, peer))
	rep := map[string]any{"taskId": n["taskId"], "attemptId": n["attemptId"], "outcome": "succeeded", "summary": "all green"}
	r := ok(t, use(t, p, "report", rep, peer))
	if r["state"] != task.Completed || r["recorded"] != true {
		t.Fatal(r)
	}
	stop()
	startDaemonWith(t, dir, plugins)
	p = connect()
	if r := ok(t, use(t, p, "report", rep, peer)); r["recorded"] != false || r["state"] != task.Completed {
		t.Fatal("a repeated report keeps the first", r)
	}
	// The lead reads the result; a stranger cannot report.
	if got := ok(t, use(t, p, "notices", nil, lead))["notices"].([]any); len(got) != 1 || got[0].(map[string]any)["kind"] != task.NoticeResult {
		t.Fatal(got)
	}
	fails(t, use(t, p, "report", rep, lead), service.NotFound)
	// A decline after the report changes nothing.
	late := map[string]any{"taskId": n["taskId"], "attemptId": n["attemptId"], "outcome": "declined", "summary": "too late"}
	if r := ok(t, use(t, p, "report", late, peer)); r["applied"] == true || r["state"] != task.Completed {
		t.Fatal("a decline after a report", r)
	}
	// report with outcome declined refuses a task before any report; it
	// takes only taskId, attemptId and summary (the reason).
	second := ok(t, use(t, p, "delegate", map[string]any{"to": hp, "brief": "another"}, lead))
	var attempt any
	for _, x := range ok(t, use(t, p, "notices", nil, peer))["notices"].([]any) {
		if x := x.(map[string]any); x["taskId"] == second["taskId"] {
			attempt = x["attemptId"]
		}
	}
	decline := map[string]any{"taskId": second["taskId"], "attemptId": attempt, "outcome": "declined", "summary": "not my repository"}
	fails(t, use(t, p, "report", map[string]any{"taskId": second["taskId"], "attemptId": attempt, "outcome": "declined", "summary": "x",
		"branch": "main"}, peer), service.InvalidArgument)
	if r := ok(t, use(t, p, "report", decline, peer)); r["state"] != task.Rejected || r["applied"] != true {
		t.Fatal("decline", r)
	}
	// The lead closes the declined task's context with accept: there is no
	// report to accept, but the context closes.
	acc := ok(t, use(t, p, "accept", map[string]any{"taskIds": []string{second["taskId"].(string)}, "close": true}, lead))
	if cs := acc["contexts"].([]any); len(cs) != 1 || cs[0].(map[string]any)["closed"] != true {
		t.Fatal("accept a declined task with close", acc)
	}
}

func TestTaskToolIsCompact(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	brief := strings.Repeat("Change the parser so that it accepts the new form. ", 60)
	src := repo(t)
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": src, "brief": brief}, nil))
	taskID := d["taskId"].(string)
	ctx := context.Background()
	c, _ := store.Context(ctx, d["contextId"].(string))
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	compose := func(task.Framing) string { return "b" }
	a, _ := store.NextAttempt(ctx, c.SessionID, compose)
	ran := map[string]string{"mode": "bypassPermissions", "model": "opus", "effort": "medium", "speed": "normal"}
	if err := store.Import(ctx, c.SessionID, 0, 3, []task.Observation{{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1, Line: "turn started",
		Launch: &task.ObservedLaunch{Before: ran, Applied: ran, Targets: ran}, Settings: &task.ObservedSettings{Effective: ran, ModelName: "Opus 5.5"}},
		{Kind: task.ObsTurnEnd, Turn: 1, Line: "turn ended: end_turn"}, {Kind: task.ObsIdle, AttemptID: a.ID, Line: "idle"}}); err != nil {
		t.Fatal(err)
	}
	steer := "Also cover the error path. " + strings.Repeat("Keep the old form working and say which tests cover it. ", 12)
	ok(t, use(t, p, "send", map[string]any{"to": taskID, "text": steer}, nil))
	b, _ := store.NextAttempt(ctx, c.SessionID, compose)
	obs := []task.Observation{{Kind: task.ObsPrompt, AttemptID: b.ID, Turn: 2, Line: "turn started"},
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "failed", Summary: "first try\nmore detail", Late: true}}}
	for i := range 15 {
		obs = append(obs, task.Observation{Kind: task.ObsActivity, Turn: 2, Line: fmt.Sprintf("tool: go test -count=1 -run '^TestParser' ./internal/parser/case%d (completed)", i)})
	}
	sentence := "I read the parser and the tests, and I will now change the grammar so that the new form is accepted."
	for i, part := 0, 0; i < len(sentence); i, part = i+7, part+1 {
		chunk := sentence[i:min(i+7, len(sentence))]
		raw, err := host.EncodeEntry(host.Entry{Kind: "message", Text: chunk, Cont: part > 0})
		if err != nil {
			t.Fatal(err)
		}
		obs = append(obs, task.Observation{Kind: task.ObsActivity, Turn: 2, Line: host.OneLine("message: "+chunk, host.LineLimit), Entry: raw})
	}
	summary := "Changed the parser to accept the new form.\n" + strings.Repeat("Details of the change and the tests that cover it. ", 20)
	obs = append(obs, task.Observation{Kind: task.ObsReport, AttemptID: b.ID, Line: "report: succeeded",
		Report: &task.ObservedReport{Outcome: "succeeded", Summary: summary, Branch: "cuejack/x", Commits: []string{"abc123 parser: accept the new form", "def456 tests"},
			Checks: []string{"make check", "make test", "make race"}}},
		task.Observation{Kind: task.ObsTurnEnd, Turn: 2, StopReason: "end_turn", Line: "turn ended: end_turn"})
	if err := store.Import(ctx, c.SessionID, 3, int64(3+len(obs)), obs); err != nil {
		t.Fatal(err)
	}
	// The worktree is ready with its branch: the read gives the head now.
	branch := d["workspace"].(map[string]any)["branch"].(string)
	if out, err := exec.Command("git", "-C", src, "branch", branch).CombinedOutput(); err != nil {
		t.Fatalf("git branch: %v %s", err, out)
	}
	if err := store.WorkspaceReady(ctx, c.ID, src+"/.git/worktrees/x", 2, "", "copied .env", task.Setup{}); err != nil {
		t.Fatal(err)
	}
	head, err := exec.Command("git", "-C", src, "rev-parse", branch).Output()
	if err != nil {
		t.Fatal(err)
	}
	r := use(t, p, "task", map[string]any{"taskId": taskID, "detail": true}, nil)
	got := ok(t, r)
	// The read delivered the notice of that report: the late one of the first
	// attempt is the only one left for an automatic route.
	pending, err := store.ReadNotices(ctx, "me", nil, task.ReadOptions{Automatic: true})
	if err != nil || slices.ContainsFunc(pending, func(n task.Notice) bool { return n.AttemptID == b.ID }) {
		t.Fatalf("pending after the read = %+v %v", pending, err)
	}
	// The second read repeats the report: its state and summary line;
	// wholeReport shows it whole again.
	compact := use(t, p, "task", map[string]any{"taskId": taskID}, nil)
	short := ok(t, compact)
	again := short
	if cut, _ := again["reportCut"].(map[string]any); cut == nil || cut["shownAt"] == nil || cut["next"] != reportNext ||
		again["report"].(map[string]any)["summary"] != "Changed the parser to accept the new form. …" {
		t.Fatalf("repeated read = %v", again)
	}
	// The whole report of a task with nothing else to say comes alone.
	whole := ok(t, use(t, p, "task", map[string]any{"taskId": taskID, "wholeReport": true}, nil))
	if len(whole) != 4 || whole["taskId"] != taskID || whole["contextId"] != got["contextId"] || whole["state"] != task.Completed ||
		strings.Count(fmt.Sprint(whole["report"]), "Details of the change") != 20 {
		t.Fatalf("whole report = %v", whole)
	}
	t.Logf("task read: %d bytes, with detail %d bytes", len(compact.Text), len(r.Text))
	for _, v := range []map[string]any{got, short} {
		if v["brief"] != nil || v["briefBytes"] != float64(len(brief)) || v["state"] != task.Completed {
			t.Fatalf("task = %v", v)
		}
	}
	// Without detail: no message text, activity, options or turn settings.
	msgs := short["messages"].([]any)
	if len(msgs) != 1 || msgs[0].(map[string]any)["text"] != nil || msgs[0].(map[string]any)["state"] != "sent" ||
		short["activity"] != nil || short["options"] != nil || strings.Contains(compact.Text, "settings") || strings.Contains(compact.Text, "Keep the old form") {
		t.Fatalf("compact task = %s", compact.Text)
	}
	if w := short["workspace"].(map[string]any); w["path"] == nil || w["branch"] != branch || w["head"] != strings.TrimSpace(string(head)) || w["include"] != "copied .env" || w["baseCommit"] != nil || got["workspace"].(map[string]any)["baseCommit"] == nil {
		t.Fatalf("compact workspace = %v", w)
	}
	if last := short["attempts"].([]any)[1].(map[string]any); last["phase"] != task.PhaseEnded || last["stopReason"] != "end_turn" {
		t.Fatalf("compact attempt = %v", last)
	}
	if len(compact.Text)*2 > len(r.Text) {
		t.Fatalf("the compact read takes %d bytes, the detailed %d", len(compact.Text), len(r.Text))
	}
	if got["messages"].([]any)[0].(map[string]any)["text"] != steer || got["options"] == nil || !strings.Contains(r.Text, `"modelName":"Opus 5.5"`) {
		t.Fatalf("task with detail = %s", r.Text)
	}
	attempts := got["attempts"].([]any)
	if first := attempts[0].(map[string]any)["report"]; fmt.Sprint(first) != "map[late:true outcome:failed summary:first try …]" {
		t.Fatalf("earlier attempt's report = %v", first)
	}
	if attempts[1].(map[string]any)["report"] != nil {
		t.Fatalf("the current attempt repeats the task's report: %v", attempts[1])
	}
	want := "message: " + sentence
	if lines := fmt.Sprint(got["activity"]); strings.Count(lines, "message:") != 1 || !strings.Contains(lines, want) {
		t.Fatalf("activity = %s", lines)
	}
	if full := ok(t, use(t, p, "task", map[string]any{"taskId": taskID, "brief": true}, nil)); full["brief"] != brief {
		t.Fatalf("task with brief = %v", full["brief"])
	}
}

func TestNoticesNameTheReplyRoute(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	plugins, err := harness.NewRegistry(codex.Plugin{})
	if err != nil {
		t.Fatal(err)
	}
	startDaemonWith(t, dir, plugins)
	c := agentOf(t, dir)
	join := func(ctx context.Context, id string, address json.RawMessage) error {
		_, err := c.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
		return err
	}
	p := originatorPeer(t, dir, &codex.Binder{Join: join})
	call(t, p, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
	lead, other := map[string]any{"threadId": "thr-lead"}, map[string]any{"threadId": "thr-other"}
	handles := func(meta map[string]any) (you, executor string) {
		for _, x := range ok(t, use(t, p, "agents", map[string]any{"scope": "machine"}, meta))["agents"].([]any) {
			x := x.(map[string]any)
			switch {
			case x["you"] == true:
				you = x["handle"].(string)
			case x["kind"] == task.KindExecutor:
				executor = x["handle"].(string)
			}
		}
		return you, executor
	}
	hl, _ := handles(lead)
	handles(other)
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "work"}, lead))
	_, exe := handles(lead)
	if exe == "" {
		t.Fatal("no executor on the roster")
	}
	// The executor's send, as the import binds it.
	s := ledger(t, dir)
	if _, _, err := s.Send(t.Context(), task.SendIn{Sender: exe, To: hl, Recipient: hl, Key: "sibling:s1", Body: "from the executor"}); err != nil {
		t.Fatal(err)
	}
	ok(t, use(t, p, "send", map[string]any{"to": hl, "text": "from a session"}, other))
	var result map[string]any
	read := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		result = ok(t, use(t, p, "notices", nil, lead))
		for _, x := range result["notices"].([]any) {
			x := x.(map[string]any)
			if x["kind"] == task.NoticeMessage {
				out[x["text"].(string)] = x
			}
		}
		return out
	}
	got := read()
	if n := got["from the executor"]; n["fromTask"] != d["taskId"] || n["fromContext"] != d["contextId"] || n["from"] != exe ||
		n["next"] != fmt.Sprintf("Reply: mcp__cuejack__send with to %q and text.", d["taskId"]) {
		t.Fatal("executor sender", n)
	}
	if n := got["from a session"]; n == nil || n["fromTask"] != nil || n["fromContext"] != nil ||
		n["next"] != fmt.Sprintf("Reply: mcp__cuejack__send with to %q and replyTo %q.", n["from"], n["messageId"]) ||
		n["reply"].(map[string]any)["tool"] != "mcp__cuejack__send" {
		t.Fatal("session sender", n)
	}
	// What a pushed digest says once beside its entries, a pull says too.
	if result["note"] != delivery.AgentNote || result["next"] != ackNext || result["tableNote"] != nil {
		t.Fatal("notices result", result)
	}
	// A table teammate's message carries the table's note.
	tb, err := s.CreateTable(t.Context(), task.Table{Name: "t", HostKey: strings.Repeat("a", 64), HostName: "Robin", SelfName: "Robin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SeatAgent(t.Context(), tb.ID, hl, time.Now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReceiveTableMessage(t.Context(), task.TableInbound{Table: tb.ID, Sender: "table:x", WireID: "msg_1", Thread: "thr_" + strings.Repeat("b", 32),
		Recipient: hl, Body: "from a teammate", Delivery: task.DeliveryQueue, Party: task.TableParty{Handle: "claude-cli-aaaaaa#bbbbbbbb", Person: "Alice"}}, time.Now); err != nil {
		t.Fatal(err)
	}
	if n := read()["from a teammate"]; n == nil || result["tableNote"] != delivery.TableNote {
		t.Fatal("table notices result", result)
	}
	ok(t, use(t, p, "cancel", map[string]any{"taskId": d["taskId"], "reason": "not needed"}, lead))
	if n := read()["from the executor"]; n["fromTask"] != nil || n["fromContext"] != d["contextId"] ||
		n["next"] != fmt.Sprintf("Reply: mcp__cuejack__delegate with contextId %q. The sender is that context's executor, and its task ended.", d["contextId"]) {
		t.Fatal("executor sender whose task ended", n)
	}
	// A refusal because the task ended carries its next call typed in the
	// structured error, beside the words.
	r := use(t, p, "send", map[string]any{"to": d["taskId"], "text": "more"}, lead)
	fails(t, r, service.Conflict)
	if next, _ := r.Structured["error"].(map[string]any)["next"].(map[string]any); next["tool"] != "delegate" ||
		fmt.Sprint(next["arguments"]) != fmt.Sprint(map[string]any{"contextId": d["contextId"], "referenceTaskIds": []any{d["taskId"]}}) {
		t.Fatal("refusal next", r.Structured)
	}
}

// A pulled notice carries, as next, the line a pushed digest says for its
// kind; both come from one source (delivery.Next).
func TestPulledNoticesCarryTheDigestGuidance(t *testing.T) {
	t.Parallel()
	kinds := []string{task.NoticeResult, task.NoticeUpdate, task.NoticeInterrupted, task.NoticeResolved,
		task.NoticeApproval, task.NoticeUncertain, task.NoticeAssigned, task.NoticeUndeliverable}
	for _, kind := range kinds {
		next := noticeItem(service.Notice{ID: "ntc_1", Kind: kind, TaskID: "task_1"}, nil).Next
		pushed := delivery.Tools(nil).Text(task.Digest{ID: "dgt_1", Notices: []task.Notice{{ID: "ntc_1", Kind: kind, TaskID: "task_1"}}})
		if next == "" || !strings.Contains(pushed, next) {
			t.Errorf("%s: next %q is not in the digest:\n%s", kind, next, pushed)
		}
	}
	// Accept is offered only for a notice that carries its task's report
	// (CarriesReport, from the notice's query), the same in push and pull;
	// every other result or update is history.
	for _, c := range []struct {
		kind    string
		carries bool
	}{{task.NoticeResult, true}, {task.NoticeUpdate, true}, {task.NoticeResult, false}, {task.NoticeUpdate, false}} {
		next := noticeItem(service.Notice{ID: "ntc_1", Kind: c.kind, TaskID: "task_1", CarriesReport: c.carries}, nil).Next
		pushed := delivery.Tools(nil).Text(task.Digest{ID: "dgt_1", Notices: []task.Notice{{ID: "ntc_1", Kind: c.kind, TaskID: "task_1", CarriesReport: c.carries}}})
		if next == "" || !strings.Contains(pushed, next) || strings.Contains(next, "accept a good report") != c.carries ||
			strings.Contains(pushed, "accept a good report") != c.carries {
			t.Errorf("%s carrying the report %v: next %q, digest:\n%s", c.kind, c.carries, next, pushed)
		}
	}
	// A notice imported from a paired machine names it.
	if n := noticeItem(service.Notice{Kind: task.NoticeApproval, TaskID: "task_1", Summary: "command: ls\ncwd: /w"}, nil); n.Summary != "command: ls · cwd: /w" {
		t.Errorf("an approval's fields: %q", n.Summary)
	}
	if n := noticeItem(service.Notice{Kind: task.NoticeResult, TaskID: "task_1", Machine: "b"}, nil); n.Machine != "b" {
		t.Errorf("imported notice: %+v", n)
	}
	// An idle notice states its facts, as its digest entry, and has no next;
	// a listed no-report task's next is none: its facts are in the task
	// view's reasonDetail.
	detail := task.IdleDetail(task.IdleView{Background: 1})
	for _, d := range []string{detail, ""} {
		n := noticeItem(service.Notice{Kind: task.NoticeIdle, TaskID: "task_1", Detail: d}, nil)
		pushed := delivery.Tools(nil).Text(task.Digest{ID: "dgt_1", Notices: []task.Notice{{Kind: task.NoticeIdle, TaskID: "task_1", Detail: d}}})
		if n.Next != "" || n.Detail != task.IdleText(d) || !strings.Contains(pushed, n.Detail) || !strings.HasSuffix(n.Detail, task.IdleMessage) {
			t.Errorf("idle %q: %+v", d, n)
		}
		tk := service.Task{ID: "task_1", State: task.InputRequired, Reason: task.ReasonNoReport, ReasonDetail: d}
		if l := nextStep(line(tk), tk, false); l.Next != "" {
			t.Errorf("listed no-report task %q: next %q", d, l.Next)
		}
	}
}

func TestPulledMessageCarriesTheSpelledReply(t *testing.T) {
	t.Parallel()
	tools := delivery.Tools(func(tool string) string { return "mcp__fake_cuejack__" + tool })
	sent := task.PeerMessage{ID: "msg_1", From: "claude-impl-1", FromTask: "tsk_1", FromContext: "ctx_1"}
	n := service.Notice{ID: "ntc_1", Kind: task.NoticeMessage, Message: &service.PeerMessage{MessageID: "msg_1",
		Metadata: service.PeerMetadata{From: "claude-impl-1", FromTask: "tsk_1", FromContext: "ctx_1", Reply: delivery.ReplyAction(sent)}}}
	got := noticeItem(n, tools)
	if got.Reply == nil || !reflect.DeepEqual(*got.Reply, delivery.Action{Tool: "mcp__fake_cuejack__send", Arguments: delivery.ActionArgs{To: "tsk_1"}}) {
		t.Fatalf("reply %+v", got.Reply)
	}
	pushed := tools.Text(task.Digest{ID: "dgt_1", Notices: []task.Notice{{ID: "ntc_1", Kind: task.NoticeMessage,
		Message: &sent}}})
	if got.Next != `Reply: mcp__fake_cuejack__send with to "tsk_1".` || !strings.Contains(pushed, got.Next) {
		t.Fatalf("next %q, digest:\n%s", got.Next, pushed)
	}
	// A schedule's message shows the reply its metadata selected, and none
	// when it has none.
	routed := task.PeerMessage{ID: "msg_2", From: "schedule:sch_1", Schedule: "sch_1", ReplyHandle: "claude-cli-1"}
	n.Message.Metadata = service.PeerMetadata{Schedule: &service.PeerSchedule{Name: "daily", ReplyTo: "claude-cli-1"}, Reply: delivery.ReplyAction(routed)}
	if got := noticeItem(n, tools); got.Reply == nil || !reflect.DeepEqual(*got.Reply, delivery.Action{Tool: "mcp__fake_cuejack__send", Arguments: delivery.ActionArgs{To: "claude-cli-1"}}) ||
		!strings.HasSuffix(got.Next, `Reply: mcp__fake_cuejack__send with to "claude-cli-1" (the session that holds the schedule).`) {
		t.Fatalf("schedule reply %+v", got)
	}
	n.Message.Metadata = service.PeerMetadata{Schedule: &service.PeerSchedule{Name: "daily"}}
	if got := noticeItem(n, tools); got.Reply != nil || !strings.HasSuffix(got.Next, "Nothing replies to it.") {
		t.Fatalf("a schedule without a route has a reply: %+v", got)
	}
}

// The delegate result names the options the task runs with (the settings
// in effect with the targets on top; the targets until the session
// reports) with the source of each, and the requested options only where
// they differ from those.
func TestDelegateResultIsCompact(t *testing.T) {
	t.Parallel()
	resolved := map[string]string{"mode": "default", "model": "opus-4", "effort": "high"}
	sources := map[string]string{"mode": "owner setting", "model": "profile", "effort": "profile"}
	got := delegation(service.Task{ID: "task_1", ContextID: "ctx_1", Key: "k", State: task.Submitted, Provider: "claude",
		Workspace: &service.Workspace{ID: "wsp_1", Name: "x", Repo: "/r", Path: "/w", Branch: "cuejack/x", Base: "main", BaseCommit: "abc", State: task.WorkspacePending},
		Options: &service.TaskOptions{Requested: map[string]string{"model": "opus"}, HighPermission: true,
			Context: &service.ContextOptions{Resolved: resolved, Status: service.OptionsPending, Sources: sources}}})
	if w := got.Workspace; w == nil || w.Name != "x" || w.Path != "/w" || w.Branch != "cuejack/x" || w.State != "" || w.UsedBy != nil || got.Options["model"] != "opus-4" ||
		got.Sources["mode"] != "owner setting" || !got.HighPermission || got.Requested["model"] != "opus" {
		t.Fatalf("delegate = %+v", got)
	}
	// A request the resolution kept is not repeated; a setting the session
	// reports beside the targets is shown with its source.
	got = delegation(service.Task{ID: "task_1", Options: &service.TaskOptions{Requested: map[string]string{"model": "opus-4"},
		Context: &service.ContextOptions{Resolved: map[string]string{"model": "opus-4"}, Effective: map[string]string{"mode": "plan", "model": "opus-4", "effort": "high"},
			Sources: map[string]string{"model": "call", "mode": "harness default", "effort": "harness default"}, Status: service.OptionsApplied}}})
	if got.Requested != nil || got.Options["mode"] != "plan" || got.Sources["mode"] != "harness default" || got.Sources["model"] != "call" {
		t.Fatalf("delegate = %+v", got)
	}
}

func TestDelegateResultNamesCutReferences(t *testing.T) {
	t.Parallel()
	if got := delegation(service.Task{ID: "task_1"}); got.ReferencesCut != nil {
		t.Fatal(got.ReferencesCut)
	}
	got := delegation(service.Task{ID: "task_1", ReferenceCuts: []service.ReferenceCut{{TaskID: "task_r", Bytes: 20000, Sent: 16300}}})
	if !slices.Equal(got.ReferencesCut, []string{"task_r: its report has 20000 bytes; the brief carries the first 16300.", cutAdvice}) {
		t.Fatal(got.ReferencesCut)
	}
	// A reference without a report yet, alone: no advice.
	got = delegation(service.Task{ID: "task_1", ReferencesWaiting: []string{"task_w", "task_x"}})
	if !slices.Equal(got.ReferencesCut, []string{"No report yet from task_w, task_x: its cut is not known, and the shares named here can get smaller when it comes."}) {
		t.Fatal(got.ReferencesCut)
	}
	got = delegation(service.Task{ID: "task_1", ReferenceCutsNotRepeated: true})
	if !slices.Equal(got.ReferencesCut, []string{"A repeat does not name the cut references; the first answer did."}) {
		t.Fatal(got.ReferencesCut)
	}
}

func TestDelegateResultNamesNewerTask(t *testing.T) {
	t.Parallel()
	if got := delegation(service.Task{ID: "task_1"}); got.NewerTask != "" {
		t.Fatal(got.NewerTask)
	}
	got := delegation(service.Task{ID: "task_1", NewerTask: &service.NewerTask{TaskID: "task_f", State: "working"}})
	if got.NewerTask != "To review task_f (working in this workspace, newer than every task you reference), cancel "+
		"task_1 and delegate again with task_f in referenceTaskIds." {
		t.Fatal(got.NewerTask)
	}
}

func TestTaskViewShowsOptionsOnce(t *testing.T) {
	t.Parallel()
	same := map[string]string{"mode": "bypassPermissions", "model": "opus", "effort": "high"}
	d := service.TaskDetail{Task: service.Task{ID: "task_1", HighPermission: true, Options: &service.TaskOptions{Requested: map[string]string{},
		Ran:     &service.TurnSettings{Effective: same},
		Context: &service.ContextOptions{Resolved: same, Effective: same, Status: service.OptionsApplied, Sources: map[string]string{"mode": "owner setting"}}, HighPermission: true}},
		Attempts:   []service.Attempt{{ID: "att_1", Settings: &service.TurnSettings{Effective: same}}},
		Adjustment: &service.Adjustment{Effective: same}}
	raw, _ := json.Marshal(detail(d, false, true, true))
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	o := got["options"].(map[string]any)
	if fmt.Sprint(o) != "map[context:map[effective:map[effort:high mode:bypassPermissions model:opus] sources:map[mode:owner setting] status:applied]]" ||
		got["adjustment"] != nil || got["highPermission"] != true || strings.Count(string(raw), "highPermission") != 1 ||
		!strings.Contains(string(raw), `"settings":{"effective":{"effort":"high","mode":"bypassPermissions","model":"opus"}}`) {
		t.Fatalf("task view = %s", raw)
	}
	// Where they differ, each is shown; an asked adjustment is shown.
	d.Options.Requested, d.Options.Context.Effective = map[string]string{"model": "fable"}, map[string]string{"mode": "plan", "model": "opus", "effort": "high"}
	d.Adjustment.Revision, d.Adjustment.Effective = 1, d.Options.Context.Effective
	v := detail(d, false, true, true)
	if v.Options.Requested["model"] != "fable" || v.Options.Context.Resolved["mode"] != "bypassPermissions" || v.Options.Context.Effective["mode"] != "plan" || v.Adjustment == nil {
		t.Fatalf("task view = %+v", v)
	}
	// Before the session reports, the resolved options are shown.
	d.Options.Context.Effective, d.Options.Requested, d.Adjustment = nil, nil, nil
	if v := detail(d, false, true, true); v.Options.Context.Resolved["model"] != "opus" || v.Options.Context.Effective != nil || v.Options.Requested != nil {
		t.Fatalf("task view = %+v", v.Options)
	}
}

// After the adapter's recovery, a new setup records newer settings on the
// context without an adjust: the task view shows those as the context's,
// with what they left unconfirmed, and no adjustment block, since it adds
// nothing.
func TestTaskViewShowsTheSettingsInEffectNow(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	store := ledger(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "work", "model": "fake-a"}, nil))
	ctx := context.Background()
	c, _ := store.Context(ctx, d["contextId"].(string))
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	first := map[string]string{"model": "fake-a"}
	if err := store.Import(ctx, c.SessionID, 0, 1, []task.Observation{{Kind: task.ObsConfig,
		Launch: &task.ObservedLaunch{Before: first, Applied: first, Targets: first}}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SettingsInEffect(ctx, c.ID, first, nil, nil); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]any {
		return ok(t, use(t, p, "task", map[string]any{"taskId": d["taskId"], "detail": true}, nil))
	}
	if v := read(); fmt.Sprint(v["options"].(map[string]any)["context"].(map[string]any)["effective"]) != "map[model:fake-a]" || v["adjustment"] != nil {
		t.Fatalf("after the launch: options %v, adjustment %v", v["options"], v["adjustment"])
	}
	// The adapter restarted and the restored session reports another model.
	if err := store.SettingsInEffect(ctx, c.ID, map[string]string{"model": "fake-b"}, []string{"model"}, nil); err != nil {
		t.Fatal(err)
	}
	v := read()
	o := v["options"].(map[string]any)
	co := o["context"].(map[string]any)
	if fmt.Sprint(co["effective"]) != "map[model:fake-b]" || fmt.Sprint(co["unverified"]) != "[model]" || fmt.Sprint(o["requested"]) != "map[model:fake-a]" ||
		v["adjustment"] != nil {
		t.Fatalf("after recovery: options %v, adjustment %v", o, v["adjustment"])
	}
}

func TestDelegateOutsideGitWorksInCwd(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	plain := t.TempDir()
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": plain, "brief": "Write notes"}, nil))
	if w := d["workspace"].(map[string]any); w["kind"] != task.DirectoryKind || w["why"] != service.NotInGit || w["path"] != plain {
		t.Fatalf("delegate workspace = %v", w)
	}
	if w := ok(t, use(t, p, "task", map[string]any{"taskId": d["taskId"]}, nil))["workspace"].(map[string]any); w["kind"] != task.DirectoryKind {
		t.Fatalf("task workspace = %v", w)
	}
	fails(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": plain, "brief": "b", "worktree": true}, nil), service.InvalidArgument)
}

func TestDelegateSaysWhoSharesTheWorkspace(t *testing.T) {
	t.Parallel()
	w := &service.Workspace{ID: "wsp_1", Name: "feature", Path: "/w", Branch: "cuejack/feature", State: task.WorkspaceReady, Others: []string{"ctx_1"}}
	if got := delegation(service.Task{ID: "task_2", ContextID: "ctx_2", Workspace: w}).Workspace; fmt.Sprint(got.UsedBy) != "[ctx_1]" || got.Detail != sharedNote {
		t.Fatalf("delegate workspace = %+v", got)
	}
	w.Others = nil
	if got := delegation(service.Task{ID: "task_1", ContextID: "ctx_1", Workspace: w}).Workspace; got.UsedBy != nil || got.Detail != "" {
		t.Fatalf("delegate workspace = %+v", got)
	}
}

func TestDelegateCutsALongTitle(t *testing.T) {
	t.Parallel()
	dir := stateDir(t)
	startDaemon(t, dir)
	p := originatorPeer(t, dir, Explicit("me"))
	long := strings.Repeat("words ", 40)
	d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b", "title": long}, nil))
	want := strings.TrimRight(strings.Repeat("words ", 26), " ") + "…"
	if d["titleCut"] != want {
		t.Fatalf("delegate = %v", d)
	}
	if d := ok(t, use(t, p, "delegate", map[string]any{"profile": "fake", "cwd": repo(t), "brief": "b", "title": "short"}, nil)); d["titleCut"] != nil {
		t.Fatalf("delegate = %v", d)
	}
	if got, cut := cutTitle(strings.Repeat("字", 161)); !cut || len([]rune(got)) != task.MaxTitle {
		t.Fatalf("%q", got)
	}
}

func TestCloseSaysWhoKeepsTheWorkspace(t *testing.T) {
	t.Parallel()
	w := &service.Workspace{ID: "wsp_1", Name: "feature", Path: "/w", Branch: "cuejack/feature", State: task.WorkspaceReady, Others: []string{"ctx_2"}}
	got := closed(service.Context{ID: "ctx_1", Closed: true, Workspace: w})["workspace"].(*workspaceLine)
	if got.State != "in use" || fmt.Sprint(got.UsedBy) != "[ctx_2]" || got.Name != "feature" {
		t.Fatalf("close = %+v", got)
	}
	w.Others, w.State, w.Detail = nil, task.WorkspaceKept, "kept: 1 uncommitted file"
	if got := closed(service.Context{ID: "ctx_1", Closed: true, Workspace: w})["workspace"].(*workspaceLine); got.State != task.WorkspaceKept || got.UsedBy != nil {
		t.Fatalf("close = %+v", got)
	}
}

func TestCancelSaysWhatTheCleanupKeeps(t *testing.T) {
	t.Parallel()
	w := &service.Workspace{Name: "feature", Path: "/w", Branch: "cuejack/feature", State: task.WorkspaceReady,
		CleanupNow: &service.Cleanup{Detail: "kept: 1 uncommitted file", OwnerForce: true}}
	tk := service.Task{ID: "tsk_1", ContextID: "ctx_1", State: task.Working, CancelRequested: true, Workspace: w,
		Closing: &service.ContextClose{Context: service.Context{ID: "ctx_1"}, OpenTaskIDs: []string{"tsk_1"}}}
	raw, _ := json.Marshal(cancellation(tk))
	for _, want := range []string{`"cleanupNow":"kept: 1 uncommitted file"`, `cuejack workspace close feature --force`,
		`"context":{"closed":false,"contextId":"ctx_1","next":"` + stoppingNext + `","openTaskIds":["tsk_1"]}`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("cancel = %s, want %s", raw, want)
		}
	}
	// Another open task keeps the context too.
	tk.Closing.OpenTaskIDs = []string{"tsk_0", "tsk_1"}
	if got := cancellation(tk).Context["next"]; got != keptNext {
		t.Fatalf("next = %v", got)
	}
	// Closed: the context's line carries the workspace, once.
	tk.State, tk.Closing = task.Canceled, &service.ContextClose{Context: service.Context{ID: "ctx_1", Closed: true, Workspace: w}}
	got := cancellation(tk)
	if got.Workspace != nil || got.Context["closed"] != true {
		t.Fatalf("cancel = %+v", got)
	}
	if line := got.Context["workspace"].(*workspaceLine); line.State != "cleanup pending" || line.CleanupNow != w.CleanupNow.Detail ||
		!strings.Contains(line.Next, "Only the owner") {
		t.Fatalf("close = %+v", line)
	}
	// A kept result the ledger records names the owner's way, without a
	// preview detail.
	w.State, w.Detail, w.CleanupNow = task.WorkspaceKept, "kept: 1 uncommitted file", &service.Cleanup{OwnerForce: true}
	if line := closed(service.Context{ID: "ctx_1", Closed: true, Workspace: w})["workspace"].(*workspaceLine); line.State != task.WorkspaceKept ||
		line.CleanupNow != "" || !strings.Contains(line.Next, "cuejack workspace close feature --force") {
		t.Fatalf("close = %+v", line)
	}
	// A removal names no owner step.
	w.State, w.CleanupNow = task.WorkspaceReady, &service.Cleanup{Removed: true, Detail: "would be removed; branch cuejack/feature would be deleted"}
	if line := closed(service.Context{ID: "ctx_1", Closed: true, Workspace: w}); len(line) != 2 {
		t.Fatalf("close = %+v", line)
	}
	// The branch of a removed worktree stays for its commits.
	w.CleanupNow.BranchKept = "kept: 2 commits not in the base"
	if line := closed(service.Context{ID: "ctx_1", Closed: true, Workspace: w})["workspace"].(*workspaceLine); line.Branch != w.Branch ||
		line.Detail != "branch kept: 2 commits not in the base" || line.Path != "" {
		t.Fatalf("close = %+v", line)
	}
	// Also when the cleanup is done.
	w.State = task.WorkspaceRemoved
	if line := closed(service.Context{ID: "ctx_1", Closed: true, Workspace: w}); line["workspace"] == nil {
		t.Fatalf("close = %+v", line)
	}
}

func TestAcceptSaysWhatKeepsAContext(t *testing.T) {
	t.Parallel()
	got := acceptances(service.Acceptances{
		Tasks: []service.Acceptance{{TaskID: "tsk_1", Outcome: service.Accepted},
			{TaskID: "tsk_2", Error: &service.Error{Code: service.Conflict, Message: "no report"}}},
		Contexts: []service.ContextClose{{Context: service.Context{ID: "ctx_1"}, OpenTaskIDs: []string{"tsk_2"}},
			{Context: service.Context{ID: "ctx_2"}, Error: &service.Error{Code: service.NotFound, Message: "context not found"}},
			// A workspace that a later line of this call gives.
			{Context: service.Context{ID: "ctx_3", Closed: true}, WorkspaceWith: "ctx_4"}},
	})
	raw, _ := json.Marshal(got)
	const want = `{"contexts":[{"closed":false,"contextId":"ctx_1","next":"` + keptNext + `","openTaskIds":["tsk_2"]},` +
		`{"contextId":"ctx_2","error":"not_found: context not found"},` +
		`{"closed":true,"contextId":"ctx_3"}],` +
		`"tasks":[{"outcome":"accepted","taskId":"tsk_1"},{"error":"conflict: no report","taskId":"tsk_2"}]}`
	if string(raw) != want {
		t.Fatalf("accept = %s", raw)
	}
}

// The tool list is sent with every request by some clients, so its size is a
// cost on every turn: it stays within a budget, and the key's contract is
// said in each key argument. How to retry after a failure is the error's to
// say (TestFailureSaysHowToRetry).
func TestOriginatorToolsStayShort(t *testing.T) {
	t.Parallel()
	tools := OriginatorTools(nil, Explicit("me"))
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("originator tools: %d/12600 bytes", len(raw))
	if len(raw) > 12600 {
		t.Fatalf("the originator tools take %d bytes, over the 12600 budget", len(raw))
	}
	// Join mode adds join and leave and a handle to every other tool.
	joined, err := json.Marshal(OriginatorTools(nil, &Joined{}))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("join tools: %d/15700 bytes", len(joined))
	if len(joined) > 15700 {
		t.Fatalf("the join mode tools take %d bytes, over the 15700 budget", len(joined))
	}
	const contract = "The same key and arguments return the original. New work: a new key."
	for _, tool := range tools {
		switch tool.Name {
		case "delegate", "send":
			if key := tool.InputSchema["properties"].(map[string]any)["key"].(map[string]any); key["description"] != contract {
				t.Fatalf("%s key: %v", tool.Name, key)
			}
		}
	}
}

// taskReadAt is a ledger and its service without a daemon, with one task
// in a directory workspace, for task views built from ledger states.
func taskReadAt(t *testing.T) (*task.Store, *service.Service, service.Task) {
	t.Helper()
	store := ledger(t, stateDir(t))
	svc := service.New(store, host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), nil)
	no := false
	tk, err := svc.Delegate(context.Background(), service.Agent, service.DelegateRequest{Originator: "orig", Key: "first", Profile: "fake",
		Brief: "work", Cwd: t.TempDir(), Worktree: &no})
	if err != nil {
		t.Fatal(err)
	}
	return store, svc, tk
}

// A failed adjustment that blocks the context shows in the default task
// view with how to go on: a later task in the context would otherwise sit
// submitted with no reason shown.
func TestTaskViewShowsABlockedAdjustment(t *testing.T) {
	t.Parallel()
	store, svc, tk := taskReadAt(t)
	ctx := context.Background()
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	first, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	adj, err := svc.Adjust(ctx, service.Agent, tk.ContextID, service.AdjustRequest{Originator: "orig", Model: "small"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AdjustAnswered(ctx, tk.ContextID, adj.Adjustment.Revision, "model no longer available"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkUnsent(ctx, first.ID, "model no longer available. "+task.AdjustHeld); err != nil {
		t.Fatal(err)
	}
	next, err := svc.Delegate(ctx, service.Agent, service.DelegateRequest{Originator: "orig", Key: "next", ContextID: tk.ContextID, Brief: "next"})
	if err != nil {
		t.Fatal(err)
	}
	if a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" }); err != nil || a != nil {
		t.Fatalf("a blocked context started %+v, %v", a, err)
	}
	d, err := svc.Task(ctx, service.Agent, next.ID, service.TaskQuery{Originator: "orig"})
	if err != nil {
		t.Fatal(err)
	}
	v := detail(d, false, false, false)
	if a := v.Adjustment; a == nil || !a.Blocking || a.Error != "model no longer available" || a.Next != task.AdjustHeld || v.Options != nil {
		t.Fatalf("compact view of a blocked context = %+v", v.Adjustment)
	}
}

// A steer whose outcome is unknown keeps that outcome and its note in the
// default task view, without the message text: its state alone (sent)
// would read as delivered.
func TestTaskViewShowsAnUnknownSteer(t *testing.T) {
	t.Parallel()
	store, svc, tk := taskReadAt(t)
	svc.SetSteerWait(time.Millisecond) // no host answers here
	ctx := context.Background()
	c, _ := store.Context(ctx, tk.ContextID)
	store.SetIncarnation(ctx, c.SessionID, "inc_test")
	a, err := store.NextAttempt(ctx, c.SessionID, func(task.Framing) string { return "work" })
	if err != nil || a == nil {
		t.Fatal(a, err)
	}
	if err := store.Import(ctx, c.SessionID, 0, 2, []task.Observation{{Kind: task.ObsCapabilities, Capabilities: json.RawMessage(`{"_meta":{"steering":{"supported":true}}}`)},
		{Kind: task.ObsPrompt, AttemptID: a.ID, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	m, err := svc.Message(ctx, service.Agent, tk.ID, service.MessageRequest{Originator: "orig", Key: "s", Text: "stop deleting the old path", Delivery: task.DeliverySteer})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Import(ctx, c.SessionID, 2, 3, []task.Observation{{Kind: task.ObsSteer, AttemptID: a.ID,
		Steer: &task.ObservedSteer{MessageID: m.ID, Outcome: task.SteerUnknown, Reason: "adapter reply was lost"}}}); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Task(ctx, service.Agent, tk.ID, service.TaskQuery{Originator: "orig"})
	if err != nil {
		t.Fatal(err)
	}
	msgs, ok := detail(d, false, false, false).Messages.([]messageState)
	if !ok || len(msgs) != 1 || msgs[0].State != "sent" || msgs[0].Steer != task.SteerUnknown || msgs[0].DeliveryNote == "" {
		t.Fatalf("compact messages = %+v", msgs)
	}
	raw, _ := json.Marshal(msgs)
	if strings.Contains(string(raw), "stop deleting") {
		t.Fatalf("the compact view carries the text: %s", raw)
	}
}

// The task tool lists the task's sends without detail too, with their text: a
// watcher's findings are its interim results.
func TestTaskViewListsSends(t *testing.T) {
	t.Parallel()
	d := service.TaskDetail{Task: service.Task{ID: "task_1", State: task.Working}, SendCount: 3,
		Sends: []service.Send{{MessageID: "msg_1", AttemptID: "att_1", To: "claude-cli-aaaaaa", Text: "CI failed on main", State: "delivered", At: "2026-10-26T10:00:00Z"}}}
	for _, full := range []bool{false, true} {
		b, err := json.Marshal(detail(d, false, full, false))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"sends":[{"messageId":"msg_1","attemptId":"att_1","to":"claude-cli-aaaaaa","text":"CI failed on main","state":"delivered","at":"2026-10-26T10:00:00Z"}],"sendCount":3`) {
			t.Fatalf("detail %v: %s", full, b)
		}
	}
	d.Sends, d.SendCount = nil, 0
	if b, _ := json.Marshal(detail(d, false, false, false)); strings.Contains(string(b), "send") {
		t.Fatalf("a task without sends: %s", b)
	}
}

func TestTaskViewShowsRoutine(t *testing.T) {
	t.Parallel()
	d := service.TaskDetail{Task: service.Task{ID: "task_1", State: task.Working, Waiting: "Next run at 15:00 (routine 'mail').",
		Routine: &service.RoutineView{ScheduleID: "sch_1", Name: "mail", State: task.ScheduleActive, Cadence: "every 1h", Zone: "UTC",
			NextRun: "2026-10-26T15:00:00Z", Runs: 3, LastRun: &service.ScheduleOccurrence{Due: "2026-10-26T14:00:00Z", Outcome: task.Admitted, Run: 3,
				Settled: "settled", CreatedAt: "2026-10-26T14:00:00Z"}}}}
	for _, full := range []bool{false, true} {
		b, err := json.Marshal(detail(d, false, full, false))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"waiting":"Next run at 15:00 (routine 'mail')."`) ||
			!strings.Contains(string(b), `"routine":{"scheduleId":"sch_1","name":"mail","state":"active","cadence":"every 1h","tz":"UTC","nextRun":"2026-10-26T15:00:00Z","runs":3,"lastRun":{"due":"2026-10-26T14:00:00Z","outcome":"admitted","run":3,"settled":"settled","createdAt":"2026-10-26T14:00:00Z"}}`) {
			t.Fatalf("detail %v: %s", full, b)
		}
	}
	d.Routine = nil
	if b, _ := json.Marshal(detail(d, false, false, false)); strings.Contains(string(b), `"routine"`) {
		t.Fatalf("a task without a routine: %s", b)
	}
}

// taskQueries records the task reads a tool makes.
type taskQueries struct {
	Service
	got []service.TaskQuery
}

func (s *taskQueries) Task(ctx context.Context, id string, q service.TaskQuery) (service.TaskDetail, error) {
	s.got = append(s.got, q)
	return s.Service.Task(ctx, id, q)
}

// The task tool's read asks for a pre-wake of the task's sleeping
// executor: a follow-up is likely.
func TestTaskToolAsksForAPrewake(t *testing.T) {
	t.Parallel()
	_, svc, tk := taskReadAt(t)
	c := &taskQueries{Service: AgentService(svc)}
	p := peerOf(t, c, Explicit("orig"), io.Discard, func(context.Context, service.MCPRequest) error { return nil })
	ok(t, use(t, p, "task", map[string]any{"taskId": tk.ID}, nil))
	if len(c.got) != 1 || !c.got[0].Prewake {
		t.Fatalf("task reads %+v", c.got)
	}
}

// Resolve passes the caller as it is.
func (*taskQueries) Resolve(_ context.Context, originator string) (string, error) {
	return originator, nil
}

// CheckCaller accepts every originator.
func (*taskQueries) CheckCaller(context.Context, string) error { return nil }

// The task tool gives the activity as the service reads it, the statement of
// a retention cut first; without activity it gives neither the lines nor the
// cut's type.
func TestTaskToolShowsTheRetentionCut(t *testing.T) {
	t.Parallel()
	statement := "Earlier activity of this closed work was deleted on 2026-11-14."
	d := service.TaskDetail{Activity: []string{statement, "tool: run"}, DeletedActivity: &service.DeletedActivity{At: "2026-11-14T01:00:00Z", By: "period", Remains: true}}
	read := func(activity bool) map[string]any {
		t.Helper()
		b, err := json.Marshal(detail(d, false, false, activity))
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	with := read(true)
	if lines, _ := with["activity"].([]any); len(lines) != 2 || lines[0] != statement || with["deletedActivity"] == nil {
		t.Fatalf("with activity = %v", with)
	}
	if without := read(false); without["activity"] != nil || without["deletedActivity"] != nil {
		t.Fatalf("without activity = %v", without)
	}
}

// A late report of an older attempt keeps its files in the task view, with
// and without detail: their paths, or why each was removed.
func TestLateReportFilesInTheTaskView(t *testing.T) {
	for _, files := range []*service.FileList{
		{Items: []service.File{{Name: "late.txt", Type: "text/plain", Size: 4, Path: "/state/files/in/fu_1/late.txt"}}},
		{Items: []service.File{{Name: "late.txt", Type: "text/plain", Size: 4, Removed: "the task's context closed"}}},
	} {
		d := service.TaskDetail{Task: service.Task{ID: "task_1", State: task.Completed, AttemptID: "att_2"},
			Attempts: []service.Attempt{
				{ID: "att_1", Phase: task.PhaseEnded, Report: &service.Report{AttemptID: "att_1", Outcome: "succeeded", Summary: "late", Late: true, Files: files}},
				{ID: "att_2", Phase: task.PhaseEnded}}}
		for _, full := range []bool{false, true} {
			b, err := json.Marshal(detail(d, false, full, false))
			if err != nil {
				t.Fatal(err)
			}
			want := files.Items[0].Path + files.Items[0].Removed
			if !strings.Contains(string(b), "late.txt") || !strings.Contains(string(b), want) {
				t.Errorf("full %v: the late report's files are missing: %s", full, b)
			}
		}
	}
}

// sendPaths records which of the two paths a send takes.
type sendPaths struct {
	resolveOnly
	took []string
}

func (p *sendPaths) Message(_ context.Context, id string, in service.MessageRequest) (service.Message, error) {
	p.took = append(p.took, "task "+id+" "+in.Text+" "+in.Delivery)
	return service.Message{ID: "msg_1", TaskID: id}, nil
}

func (p *sendPaths) Send(_ context.Context, in service.SendRequest) (service.SendReceipt, error) {
	p.took = append(p.took, "agent "+in.To+" "+in.Text+" "+in.Delivery)
	return service.SendReceipt{MessageID: "msg_1"}, nil
}

// The form of to alone decides: a whole task id is a task, also when a
// session has that text as its name; everything else is an agent. Both
// take the same arguments.
func TestSendGoesToATaskOrAnAgent(t *testing.T) {
	t.Parallel()
	id := "task_" + strings.Repeat("0a", 16)
	for _, c := range []struct{ args, took, refused string }{
		{`{"to":"` + id + `","text":"x","delivery":"queue"}`, "task " + id + " x queue", ""},
		{`{"to":"` + id + `@mini","text":"x"}`, "agent " + id + "@mini x ", ""},
		{`{"to":"` + id[:20] + `","text":"x"}`, "agent " + id[:20] + " x ", ""},
		{`{"to":"` + strings.ToUpper(id) + `","text":"x"}`, "agent " + strings.ToUpper(id) + " x ", ""},
		{`{"to":"lead","text":"x","replyTo":"msg_0"}`, "agent lead x ", ""},
		{`{"to":"` + id + `","text":"x","replyTo":"msg_0"}`, "task " + id + " x ", ""},
		{`{"to":"` + id + `","text":"x","model":"m"}`, "", `unknown argument "model"`},
		{`{"to":"` + id + `"}`, "", "text is required"},
		{`{"to":"` + id + `","text":"x","delivery":"reject"}`, "", "delivery is steer, queue or interrupt"},
		{`{"text":"x"}`, "", "to is required"},
	} {
		p := &sendPaths{}
		tools := OriginatorTools(p, Explicit("me"))
		tool := tools[slices.IndexFunc(tools, func(t Tool) bool { return t.Name == "send" })]
		r := tool.Call(context.Background(), Call{Arguments: json.RawMessage(c.args)})
		if strings.Join(p.took, ", ") != c.took || r.IsError != (c.refused != "") || !strings.Contains(r.Text, c.refused) {
			t.Errorf("%s: %q, %s", c.args, p.took, r.Text)
		}
	}
}
