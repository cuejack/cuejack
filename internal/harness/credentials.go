package harness

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A Credentialed plugin names the environment variables that hold its harness's
// credentials: what the harness reads to sign in, never values.
type Credentialed interface {
	Plugin
	CredentialEnv() []string
}

var credentialName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

func checkCredentials(p Plugin) error {
	c, ok := p.(Credentialed)
	if !ok {
		return nil
	}
	for _, name := range c.CredentialEnv() {
		if !credentialName.MatchString(name) {
			return fmt.Errorf("harness plugin %q declares credential variable %q, which is not an upper-case name", p.Name(), name)
		}
	}
	return nil
}

// ForeignCredentials lists, sorted, the credential variables every other plugin
// declares and the named plugin does not. The name of no plugin (a generic ACP
// agent) gets every declared variable.
func (r *Registry) ForeignCredentials(name string) []string {
	if r == nil {
		return nil
	}
	var own []string
	if c, ok := r.plugins[name].(Credentialed); ok {
		own = c.CredentialEnv()
	}
	var out []string
	for other, p := range r.plugins {
		c, ok := p.(Credentialed)
		if !ok || other == name {
			continue
		}
		for _, v := range c.CredentialEnv() {
			if !slices.Contains(own, v) {
				out = append(out, v)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Environ is the environment of a process of the named plugin's harness
// started from base: base without the credential variables foreign to it.
func (r *Registry) Environ(name string, base []string) []string {
	return WithoutEnv(base, r.ForeignCredentials(name))
}

// WithoutEnv drops from env ("NAME=value" entries) every variable names
// lists.
func WithoutEnv(env, names []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if name, _, _ := strings.Cut(kv, "="); !slices.Contains(names, name) {
			out = append(out, kv)
		}
	}
	return out
}
