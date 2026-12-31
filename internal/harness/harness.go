// Package harness is the core's view of the coding-agent harnesses Cuejack
// works with. Every session is an agent; what differs per harness is how
// Cuejack connects to its sessions. One plugin per harness implements the
// capabilities it supports, and may support only one:
//
//   - Hosted (hosted.go): Cuejack launches and drives the session through
//     its ACP adapter.
//   - Attached (attached.go, bind.go): the owner runs the session; Cuejack
//     binds its MCP calls and delivers notices to it.
//
// The core knows only these interfaces and the Registry; only the
// composition root names plugins.
package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Plugin is one harness's plugin. It implements Hosted, Attached or both,
// or it is a connected agents' platform, a Channel (channels.go).
type Plugin interface {
	// Name is the provider a delegation names and the binding prefix of its
	// attached sessions, without its colon.
	Name() string
}

var pluginName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Registry holds the plugins by name. A nil Registry has none.
type Registry struct {
	plugins map[string]Plugin
	// order is the plugins in the order the composition root gave them.
	order []Plugin
}

func NewRegistry(plugins ...Plugin) (*Registry, error) {
	r := &Registry{plugins: map[string]Plugin{}}
	for _, p := range plugins {
		name := p.Name()
		if !pluginName.MatchString(name) {
			return nil, fmt.Errorf("harness plugin name %q is not a lowercase name", name)
		}
		if err := checkCredentials(p); err != nil {
			return nil, err
		}
		if err := checkOwnAdapter(p); err != nil {
			return nil, err
		}
		if _, dup := r.plugins[name]; dup {
			return nil, fmt.Errorf("harness plugin %q is registered twice", name)
		}
		_, hosted := p.(Hosted)
		a, attached := p.(Attached)
		_, channel := p.(Channel)
		if !hosted && !attached && !channel {
			return nil, fmt.Errorf("harness plugin %q is neither hosted, attached nor a channel", name)
		}
		if attached {
			if a.Kind() != Push && a.Kind() != Pull {
				return nil, fmt.Errorf("harness plugin %q has unknown kind %q", name, a.Kind())
			}
			if _, ok := p.(Pusher); a.Kind() == Push && !ok {
				return nil, fmt.Errorf("push plugin %q cannot open sessions", name)
			}
		}
		r.plugins[name] = p
		r.order = append(r.order, p)
	}
	return r, nil
}

// For returns the attached plugin an originator id is bound under. It gives no
// native id: an originator is a role.
func (r *Registry) For(originator string) (Attached, bool) {
	name, native, ok := strings.Cut(originator, ":")
	if !ok || native == "" {
		return nil, false
	}
	return r.Get(name)
}

// keyed returns the plugin a session key (or an originator id) names by
// its prefix, nil for none. Like For it gives no native id.
func (r *Registry) keyed(key string) Plugin {
	name, native, ok := strings.Cut(key, ":")
	if r == nil || !ok || native == "" {
		return nil
	}
	return r.plugins[name]
}

// SessionNative is the native id in a session key ("claude:<id>" gives "<id>"),
// "" when the key has none. It is for a caller's own session key at an identity
// entry, never for a stored originator: that is a role, whose native session
// the service's accessor gives.
func SessionNative(session string) string {
	_, native, _ := strings.Cut(session, ":")
	return native
}

// Members is the members of the JSON object b by their exact names. A name
// given twice is an error: readers would differ on which one counts.
func Members(b []byte) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	m := map[string]json.RawMessage{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		name, _ := t.(string)
		if _, twice := m[name]; twice {
			return nil, fmt.Errorf("%q is given twice", name)
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		m[name] = v
	}
	return m, nil
}

// Names lists the attached plugins' names, sorted.
func (r *Registry) Names() []string {
	return r.names(func(p Plugin) bool { _, ok := p.(Attached); return ok })
}

// Get returns the attached plugin of that name.
func (r *Registry) Get(name string) (Attached, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(Attached)
	return p, ok
}

// Has reports whether an attached plugin of that name is registered.
func (r *Registry) Has(name string) bool {
	_, ok := r.Get(name)
	return ok
}

// Pushers returns the push plugins by name.
func (r *Registry) Pushers() map[string]Pusher {
	out := map[string]Pusher{}
	if r == nil {
		return out
	}
	for name, p := range r.plugins {
		if pusher, ok := p.(Pusher); ok && pusher.Kind() == Push {
			out[name] = pusher
		}
	}
	return out
}

// Channels returns the channel plugins by name.
func (r *Registry) Channels() map[string]Channel {
	out := map[string]Channel{}
	if r == nil {
		return out
	}
	for name, p := range r.plugins {
		if c, ok := p.(Channel); ok {
			out[name] = c
		}
	}
	return out
}

// Hosted returns the hosted plugin of a provider.
func (r *Registry) Hosted(name string) (Hosted, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(Hosted)
	return p, ok
}

// HostedNames lists the hosted plugins' names, sorted: the providers a
// delegation may name, configured or not. A generic ACP agent
// (host.Profile.Provider "") is reached only through a profile.
func (r *Registry) HostedNames() []string {
	return r.names(func(p Plugin) bool { _, ok := p.(Hosted); return ok })
}

// Seeds are the hosted plugins' own catalogs by provider.
func (r *Registry) Seeds() map[string]Catalog {
	out := map[string]Catalog{}
	for _, name := range r.HostedNames() {
		h, _ := r.Hosted(name)
		out[name] = h.Seed()
	}
	return out
}

// Binding returns the plugin of that name that binds its sessions' MCP
// calls.
func (r *Registry) Binding(name string) (Binding, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(Binding)
	return p, ok
}

// CuejackCalls returns the hosted plugin of that name that finds the
// bridge's calls in its adapter's tool lines.
func (r *Registry) CuejackCalls(name string) (CuejackCalls, bool) {
	if r == nil {
		return nil, false
	}
	p, ok := r.plugins[name].(CuejackCalls)
	return p, ok
}

// StepKind is the kind of a hosted session's tool line: the plugin of that
// name says it, else the kind the agent itself gave.
func (r *Registry) StepKind(name, tool, acpKind string) StepKind {
	if r != nil {
		if p, ok := r.plugins[name].(StepKinder); ok {
			return p.StepKind(tool, acpKind)
		}
	}
	return ACPStepKind(acpKind)
}

// RecognizeClient asks the attached plugins, in name order, which of them
// knows a joining MCP client by its clientInfo name (ClientRecognizer).
func (r *Registry) RecognizeClient(name string) (client string, desktop, ok bool) {
	for _, n := range r.Names() {
		if c, is := r.plugins[n].(ClientRecognizer); is {
			if client, desktop, ok = c.RecognizeClient(name); ok {
				return client, desktop, true
			}
		}
	}
	return "", false, false
}

// Plugins are the plugins in the order the composition root registered
// them: a capability whose output lists harnesses keeps that order.
func (r *Registry) Plugins() []Plugin {
	if r == nil {
		return nil
	}
	return slices.Clone(r.order)
}

func (r *Registry) names(keep func(Plugin) bool) []string {
	if r == nil {
		return nil
	}
	var out []string
	for name, p := range r.plugins {
		if keep(p) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}
