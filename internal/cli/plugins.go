package cli

import (
	"os"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/harness/antigravity"
	"github.com/cuejack/cuejack/internal/harness/capability"
	"github.com/cuejack/cuejack/internal/harness/claude"
	"github.com/cuejack/cuejack/internal/harness/codex"
	"github.com/cuejack/cuejack/internal/harness/openai"
)

// harnesses are the harness plugins and the connected agents' channel
// plugins. This is the one place that names them; the core knows only
// their capabilities (internal/harness). Their order is the order of the
// lists that name harnesses one by one: the integrate commands, integrate
// status and the setup read.
// Run gives it to every command (env.plugins), which passes it on.
var harnesses = newHarnesses()

func newHarnesses() *harness.Registry {
	var r *harness.Registry
	// environ is this process's environment for the processes a plugin
	// starts itself, without the other plugins' credentials.
	environ := func(name string) func() []string {
		return func() []string { return r.Environ(name, os.Environ()) }
	}
	var err error
	r, err = harness.NewRegistry(codex.New(environ(codex.Name)), claude.New(), antigravity.New(environ(antigravity.Name)), openai.New())
	if err != nil {
		panic(err) // a build defect
	}
	return r
}

// CapabilityMap is the generated capability map of this build
// (docs/capabilities.md), or why the declarations cannot
// give one: refused, or a record line the declarations refuse
// (capability.ScanRecords, capability.Confirm). Only the generator and
// the conformance test call it; nothing at run time reads the records.
func CapabilityMap(root string) (string, error) {
	return capabilityMap(harnesses, root)
}

func capabilityMap(plugins *harness.Registry, root string) (string, error) {
	integrations, err := capability.Integrations(plugins)
	if err != nil {
		return "", err
	}
	claims, err := capability.ScanRecords(root)
	if err != nil {
		return "", err
	}
	confirmed, err := capability.Confirm(integrations, claims)
	if err != nil {
		return "", err
	}
	return capability.Markdown(confirmed), nil
}
