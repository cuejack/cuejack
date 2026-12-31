package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/task"
)

// A fresh MCP child has no thread before its first turn. Binding the same
// native thread restores its durable handle and human name, not the load's
// placeholder. A different thread must inherit neither.
func TestResumedCodexLoadKeepsItsHandleAndHumanName(t *testing.T) {
	t.Parallel()
	for _, source := range []string{task.NameUser, task.NameOwner} {
		t.Run(source, func(t *testing.T) {
			svc, store := openRoster(t, codex.Plugin{})
			ctx := context.Background()
			open := func(id string) (*Load, harness.Binder) {
				t.Helper()
				l, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "codex"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = svc.CloseLoad(ctx, Agent, l, true) })
				b, err := (codex.Plugin{}).Binder(harness.BindOptions{Home: "/fixture-home", Load: codexLoadLink{svc, l}})
				if err != nil {
					t.Fatal(err)
				}
				return l, b
			}
			bind := func(b harness.Binder, thread string) {
				t.Helper()
				meta, _ := json.Marshal(map[string]string{"threadId": thread})
				b.(harness.HookObserver).ObserveHook(ctx, harness.Call{Meta: meta}, harness.HookEvent{
					Event: harness.HookSessionStart, SessionID: thread, Transcript: "/fixture.jsonl", Source: "resume",
				})
			}
			old, b := open("mcp-1111111111111111")
			bind(b, "resumed-thread")
			first, err := store.AgentsOf(ctx, "codex:resumed-thread")
			if err != nil || len(first) != 1 {
				t.Fatal(first, err)
			}
			handle := first[0].Handle
			if err := store.SetAgentName(ctx, handle, "Build-Codex", source); err != nil {
				t.Fatal(err)
			}
			if err := svc.CloseLoad(ctx, Agent, old, true); err != nil {
				t.Fatal(err)
			}
			resumed, next := open("mcp-2222222222222222")
			if resumed.originator != "" {
				t.Fatal("a new child guessed its thread before its first turn")
			}
			placeholder := statusSessions(t, svc)[loadHandle("codex", resumed.id)]
			if !placeholder.Unbound || placeholder.Name != "Codex session" {
				t.Fatal("the resumed child has no calm placeholder", placeholder)
			}
			if a, err := store.AgentByHandle(ctx, handle); err != nil || a.Name.Name != "Build-Codex" {
				t.Fatal("closing the terminal lost the name", a, err)
			}
			bind(next, "resumed-thread")
			a, err := store.AgentByHandle(ctx, handle)
			if err != nil || a.Name.Name != "Build-Codex" || a.Name.Source != source || a.Waiter != resumed.id || !resumed.Current() {
				t.Fatal("resume lost identity or name", a, err)
			}
			rows := statusSessions(t, svc)
			if row := rows[handle]; row.Name != "Build-Codex" || row.Unbound {
				t.Fatal("the bound row did not recover its name", row)
			}
			if _, exists := rows[loadHandle("codex", resumed.id)]; exists {
				t.Fatal("the placeholder remained after the bind")
			}
			_, fresh := open("mcp-3333333333333333")
			bind(fresh, "different-thread")
			other, err := store.AgentsOf(ctx, "codex:different-thread")
			if err != nil || len(other) != 1 || other[0].Handle == handle || other[0].Name.Name != "" {
				t.Fatal("a different thread inherited the old identity or name", other, err)
			}
		})
	}
}

// codexLoadLink connects the real binder to the service without a harness.
type codexLoadLink struct {
	svc  *Service
	load *Load
}

func (l codexLoadLink) Process() harness.LoadProcess { return l.load.process }
func (l codexLoadLink) OpenedAt() time.Time          { return l.load.opened }
func (l codexLoadLink) Bind(ctx context.Context, id, cwd string, address, delivery json.RawMessage) error {
	return l.svc.BindLoad(ctx, Agent, l.load, id, cwd, address, delivery)
}
func (l codexLoadLink) Report(report json.RawMessage) { l.svc.ReportLoad(Agent, l.load, report) }

// An ordinary root tool call whose load bind fails must not fall through to
// unfenced join/register.
func TestARejectedCodexToolBindKeepsTheNewerAddress(t *testing.T) {
	t.Parallel()
	for _, ended := range []bool{false, true} {
		name := "replaced-during-bind"
		if ended {
			name = "ended-before-first-call"
		}
		t.Run(name, func(t *testing.T) {
			svc, store := openRoster(t, codex.Plugin{})
			ctx := context.Background()
			open := func(id, home string) (*Load, harness.Binder) {
				t.Helper()
				l, err := svc.OpenLoad(ctx, Agent, LoadRequest{ID: id, Harness: "codex"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := svc.CloseLoad(ctx, Agent, l, true); err != nil {
						t.Error(err)
					}
				})
				b, err := (codex.Plugin{}).Binder(harness.BindOptions{Home: home, Load: codexLoadLink{svc, l},
					Join: func(ctx context.Context, id string, address json.RawMessage) error {
						_, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: id, Address: address})
						return err
					},
					Register: func(ctx context.Context, id string, address json.RawMessage) error {
						_, err := svc.RegisterOriginator(ctx, Agent, RegisterRequest{Originator: id, Address: address})
						return err
					}})
				if err != nil {
					t.Fatal(err)
				}
				return l, b
			}
			old, binder := open("mcp-8888888888888888", "/old-home")
			newer, next := open("mcp-9999999999999999", "/new-home")
			call := harness.Call{Meta: json.RawMessage(`{"threadId":"t","sessionId":"t"}`), Arguments: json.RawMessage(`{"fixture":1}`)}
			bindNewer := func() {
				next.(harness.HookObserver).ObserveHook(ctx, call, harness.HookEvent{
					Event: harness.HookSessionStart, SessionID: "t", Transcript: "/r",
				})
				if !newer.Current() {
					t.Fatal("the newer hook did not bind")
				}
			}
			if ended {
				if err := svc.CloseLoad(ctx, Agent, old, true); err != nil {
					t.Fatal(err)
				}
				bindNewer()
			} else {
				svc.loads.beforeAddress = func() {
					svc.loads.beforeAddress = nil
					// Resume elsewhere after the old waiter commits but before
					// its fenced address write. No timing assumption is needed.
					bindNewer()
				}
			}
			for range 2 { // The first tool call and its retry must both be harmless.
				id, args, err := binder.Bind(ctx, call)
				if err != nil || id != "codex:t" || string(args) != string(call.Arguments) {
					t.Fatalf("the tool call must still run: %s %s %v", id, args, err)
				}
				o, err := store.OriginatorByID(ctx, "codex:t")
				if err != nil {
					t.Fatal(err)
				}
				agents, err := store.AgentsOf(ctx, "codex:t")
				want := `{"codexHome":"/new-home"}`
				if err != nil || len(agents) != 1 || o.Waiter != newer.id || string(o.Address) != want || string(agents[0].Address) != want {
					t.Fatalf("newer addresses overwritten: originator=%+v agents=%+v error=%v", o, agents, err)
				}
			}
		})
	}
}

// With daemon B's entry, the home leaves B's notCovered empty and stays a gap
// for daemon A, which cannot see the threads that bind there.
func TestCodexHomeWithHooksIsNotAGap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := os.MkdirTemp("/tmp", "cj-gap-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	const binary = "/opt/cuejack"
	if _, err := codex.Install(codex.Entry{Command: binary, StateDir: "/state-b", CodexHome: home}); err != nil {
		t.Fatal(err)
	}
	address, _ := json.Marshal(codex.Address{CodexHome: home})
	notCovered := func(stateDir string) []string {
		svc, _ := openRoster(t, codex.Plugin{})
		svc.SetSetup(SetupOptions{StateDir: stateDir, Binary: binary})
		if _, err := svc.RegisterAgent(ctx, Agent, RegisterAgentRequest{Originator: "codex:t", Address: address}); err != nil {
			t.Fatal(err)
		}
		st, err := svc.Status(ctx, Owner, StatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		list, err := svc.Agents(ctx, Owner, AgentsRequest{Scope: "machine"})
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(st.NotCovered) != fmt.Sprint(list.NotCovered) {
			t.Fatalf("%q %q", st.NotCovered, list.NotCovered)
		}
		return st.NotCovered
	}
	if got := notCovered("/state-b"); len(got) != 0 {
		t.Fatalf("daemon B: %q", got)
	}
	want := "Cuejack cannot list the codex sessions in " + home + ". The Cuejack entry in its config.toml is not current for this daemon (another state directory), and no shared Codex app-server runs there"
	if got := notCovered("/state-a"); len(got) != 1 || !strings.HasPrefix(got[0], want) || strings.Contains(got[0], "{") {
		t.Fatalf("daemon A: %q", got)
	}
}
