package host

import (
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// adapterLogger is the provider's plugin when its harness writes a log of
// its own (harness.AdapterLogger).
func adapterLogger(plugins *harness.Registry, provider string) (harness.AdapterLogger, bool) {
	h, ok := plugins.Hosted(provider)
	if !ok {
		return nil, false
	}
	l, ok := h.(harness.AdapterLogger)
	return l, ok
}

// bridgeInSession reports whether the provider's adapter gets the bridge in
// session/new and session/load; a plugin may attach it through the adapter's
// environment instead (harness.Hosted.BridgeInSession).
func bridgeInSession(plugins *harness.Registry, provider string) bool {
	h, ok := plugins.Hosted(provider)
	return !ok || h.BridgeInSession()
}

// AdapterEnv is the adapter's environment: base without the credential
// variables of other harnesses, plus the profile's env, the executor role
// marker (harness.EnvRole) and the variables the provider's plugin sets
// (harness.Hosted.LaunchEnv: its binary, generated files under stateRoot and,
// with a bridge it attaches itself, the bridge identity), which nothing
// overrides.
func (p Profile) AdapterEnv(plugins *harness.Registry, stateRoot string, base []string, be *harness.BridgeEnv) ([]string, error) {
	env, _, err := p.adapterEnv(plugins, stateRoot, base, be, nil)
	return env, err
}

// adapterEnv is AdapterEnv for an adapter start with the owner's
// leave-out list (leaveout.go): the provider's plugin resolves it against
// this environment, and the result is what the start applies; nil when
// the start takes no list.
func (p Profile) adapterEnv(plugins *harness.Registry, stateRoot string, base []string, be *harness.BridgeEnv, wish *harness.LeaveOut) ([]string, *harness.LeftOut, error) {
	base = plugins.Environ(p.Provider, base)
	set := []string{harness.EnvRole + "=" + harness.RoleExecutor}
	var left *harness.LeftOut
	if be != nil {
		// The session's own Cuejack calls name it, so their work keeps its
		// context's origin (service-grants.md).
		set = append(set, harness.EnvIncarnation+"="+be.Incarnation)
	}
	if h, ok := plugins.Hosted(p.Provider); ok {
		l := p.launch(plugins)
		if r, ok := h.(harness.LeavesOut); ok && wish != nil {
			l.LeaveOut = *wish
			res := r.ResolveLeaveOut(l)
			left = &res
			l.LeaveOut = res.Applied
		}
		more, err := h.LaunchEnv(stateRoot, l, be)
		if err != nil {
			return nil, nil, err
		}
		set = append(set, more...)
	}
	return override(p.Environ(base), set), left, nil
}

// override drops from env every variable set names and appends set.
func override(env, set []string) []string {
	names := map[string]bool{}
	for _, kv := range set {
		name, _, _ := strings.Cut(kv, "=")
		names[name] = true
	}
	out := env[:0:0]
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); !names[name] {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}
