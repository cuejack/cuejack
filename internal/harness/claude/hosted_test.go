package claude

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
)

var _ harness.Hosted = Plugin{}
var _ harness.Binding = Plugin{}
var _ harness.Namer = Plugin{}

func TestHostedClaude(t *testing.T) {
	p := Plugin{}
	for name, c := range map[string]struct {
		l   harness.Launch
		env map[string]string
	}{
		"config key":    {harness.Launch{Path: "/bin/claude", Config: map[string]any{"advisorModel": ""}}, nil},
		"advisor value": {harness.Launch{Path: "/bin/claude", Config: map[string]any{"advisor": "off"}}, nil},
		"retired key":   {harness.Launch{Path: "/bin/claude", Config: map[string]any{"promptSuggestions": true}}, nil},
		"no path":       {harness.Launch{}, nil},
		"relative":      {harness.Launch{Path: "claude"}, nil},
		"env":           {harness.Launch{Path: "/bin/claude"}, map[string]string{"CLAUDE_CODE_EXECUTABLE": "/bin/claude"}},
		"advisor env":   {harness.Launch{Path: "/bin/claude"}, map[string]string{"CLAUDE_CODE_DISABLE_ADVISOR_TOOL": "1"}},
	} {
		if _, err := p.Check(c.l, c.env); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, config := range []map[string]any{nil, {}, {"advisor": true}, {"advisor": false}} {
		if _, err := p.Check(harness.Launch{Path: "/bin/claude", Config: config}, nil); err != nil {
			t.Fatalf("%v: %v", config, err)
		}
	}
	for _, config := range []map[string]any{nil, {}, {"advisor": true}} {
		launch := harness.Launch{Path: "/bin/claude", Config: config}
		if env, err := p.LaunchEnv("", launch, nil); err != nil || !slices.Equal(env, []string{"CLAUDE_CODE_EXECUTABLE=/bin/claude"}) {
			t.Fatalf("%v: default env = %v, %v", config, env, err)
		}
		if got := p.Without(launch); got != nil {
			t.Fatalf("%v: without = %v", config, got)
		}
	}
	off := harness.Launch{Path: "/bin/claude", Config: map[string]any{"advisor": false}}
	if env, err := p.LaunchEnv("", off, nil); err != nil || !slices.Equal(env, []string{"CLAUDE_CODE_EXECUTABLE=/bin/claude", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1"}) ||
		!slices.Equal(p.Without(off), []string{"advisor"}) {
		t.Fatalf("off env = %v, %v", env, err)
	}
	if names := p.LaunchEnvNames(); !slices.Equal(names, []string{"CLAUDE_CODE_EXECUTABLE", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL"}) {
		t.Fatalf("launch env names = %v", names)
	}
	if got := p.BridgeTools("srv", []string{"task_done"}); !slices.Equal(got, []string{"mcp__srv__task_done"}) || p.BridgeInSession() {
		t.Fatalf("bridge tools = %v", got)
	}
	if got := p.HomeEnv("/h"); !slices.Equal(got, []string{"CLAUDE_CONFIG_DIR=/h/.claude"}) {
		t.Fatalf("home env = %v", got)
	}
	if sp := p.Speed(); sp == nil || sp.ConfigID != "fast" || sp.Values[harness.SpeedNormal] != "off" || sp.Values[harness.SpeedFast] != "on" {
		t.Fatalf("speed = %+v", sp)
	}
}

func TestBindingUsesLiveness(t *testing.T) {
	asked := ""
	registered := false
	b, err := Plugin{}.Binder(harness.BindOptions{Liveness: func(_ context.Context, id string) (harness.Live, error) {
		asked = id
		if registered {
			return harness.Live{Registered: true, Reason: "the session's waiter has not polled since T"}, nil
		}
		return harness.Live{Reason: "no waiter"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = b.Bind(context.Background(), harness.Call{Arguments: json.RawMessage(`{"session_id":"s1"}`)})
	var be *harness.BindError
	if asked != "claude:s1" || !errors.As(err, &be) || be.Invalid || !strings.Contains(be.Message, "no waiter") || !strings.Contains(be.Message, "claude plugin list") {
		t.Fatalf("asked %q: %v", asked, err)
	}
	registered = true
	_, _, err = b.Bind(context.Background(), harness.Call{Arguments: json.RawMessage(`{"session_id":"s1"}`)})
	if !errors.As(err, &be) || !strings.Contains(be.Message, "has not polled since T") || !strings.Contains(be.Message, "Retry") ||
		strings.Contains(be.Message, "plugin") || len(be.Message) > 256 {
		t.Fatalf("late waiter: %v", err)
	}
	if _, _, err := b.Bind(context.Background(), harness.Call{Arguments: json.RawMessage(`[1]`)}); !errors.As(err, &be) || !be.Invalid {
		t.Fatalf("not an object: %v", err)
	}
}

func TestBindingBindsTheSession(t *testing.T) {
	refused := errors.New("This conversation continued in session b. Work there.")
	b, _ := Plugin{}.Binder(harness.BindOptions{Liveness: func(_ context.Context, id string) (harness.Live, error) {
		if id == "claude:a" {
			return harness.Live{}, refused
		}
		return harness.Live{Live: true}, nil
	}})
	if id, _, err := b.Bind(context.Background(), harness.Call{Arguments: json.RawMessage(`{"session_id":"b"}`)}); err != nil || id != "claude:b" {
		t.Fatal(id, err)
	}
	if _, _, err := b.Bind(context.Background(), harness.Call{Arguments: json.RawMessage(`{"session_id":"a"}`)}); !errors.Is(err, refused) {
		t.Fatal(err)
	}
}
