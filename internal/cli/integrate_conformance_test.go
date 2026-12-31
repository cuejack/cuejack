package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/harness/integration"
)

func TestIntegrationConformance(t *testing.T) {
	ints, err := capability.Integrations(harnesses)
	if err != nil {
		t.Fatal(err)
	}
	declares := func(plugin string, id harness.CapabilityID) bool {
		return slices.ContainsFunc(ints, func(i capability.Integration) bool { return i.Plugin == plugin && i.Has(id) })
	}
	var order []string
	for _, p := range harnesses.Plugins() {
		_, isIntegrator := p.(integration.Integrator)
		if isIntegrator != declares(p.Name(), "A16") {
			t.Errorf("%s: integrator %v, the map declares A16 %v", p.Name(), isIntegrator, !isIntegrator)
		}
		_, flags := p.(harness.HomeFlagger)
		if flags != declares(p.Name(), "A18") {
			t.Errorf("%s: names a home flag %v, the map declares A18 (takes a home) %v", p.Name(), flags, !flags)
		}
		if isIntegrator {
			order = append(order, p.Name())
		}
	}
	if len(order) == 0 {
		t.Fatal("no integrator: the inventory is empty")
	}
	var got []string
	status := flag.NewFlagSet("integrate status", flag.ContinueOnError)
	status.String("client", "", "")
	status.String("command", "", "")
	status.Bool("json", false, "")
	for _, it := range integration.All(harnesses) {
		got = append(got, it.Name())
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: its status flags clash: %v", it.Name(), r)
				}
			}()
			it.Status(status)
		}()
	}
	if !slices.Equal(got, order) {
		t.Errorf("integrators %v, registry order %v", got, order)
	}
}

// integratorCase is the conformance case of capability A16:
// an integrator describes itself, declares the flags every integration
// has, refuses --dry-run with --remove before it reads or writes
// anything, and has an integrate command.
func integratorCase(t *testing.T, p harness.Plugin) {
	it, ok := p.(integration.Integrator)
	if !ok {
		t.Fatalf("%s declares A16 but is no integrator", p.Name())
	}
	if info := it.Integration(); info.Title == "" || info.Summary == "" {
		t.Errorf("%s: incomplete info %+v", p.Name(), info)
	}
	fs := flag.NewFlagSet("integrate "+p.Name(), flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	run := it.Install(fs, nil)
	for _, name := range []string{"command", "remove", "preapprove", "no-preapprove", "dry-run"} {
		if fs.Lookup(name) == nil {
			t.Errorf("%s: integrate has no --%s", p.Name(), name)
		}
	}
	if err := fs.Parse([]string{"--dry-run", "--remove"}); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), integration.Env{}); !errors.Is(err, integration.ErrDryRunRemove) {
		t.Errorf("%s: --dry-run --remove gave %v", p.Name(), err)
	}
	if !slices.ContainsFunc(commands, func(c command) bool { return c.noun == "integrate" && c.verb == p.Name() }) {
		t.Errorf("%s: no integrate command", p.Name())
	}
}

func TestMCPHomeFlag(t *testing.T) {
	state := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"mcp", "--client", "claude", "--codex-home", "/x"}, "--codex-home needs --client codex"},
		{[]string{"mcp", "--client", "codex", "--codex-home", "rel"}, `the Codex home must be a clean absolute path, not "rel"`},
		{[]string{"mcp", "--client", "codex", "--codex-home", "/a/../b"}, "the Codex home must be a clean absolute path"},
	} {
		if _, _, err := run(state, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}
