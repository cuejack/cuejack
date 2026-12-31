package harness

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/procrun"
)

// SignIn is how a harness is signed in and how its CLI says that it is not.
type SignIn struct {
	// Command is what the owner runs in a terminal to sign in.
	Command string
	// NoBrowser is what they run on a computer without a browser, where
	// Command cannot end; empty when Command works there too.
	NoBrowser string
	// Status is the CLI's own status command: no model turn. It starts with
	// the CLI's name on PATH.
	Status []string
	// Env is added to Status's environment.
	Env []string
	// SignedOut reports the exact answer of Status that says "not signed in".
	SignedOut func(stdout, stderr string) bool
	// Else are the variables with which the harness signs in and which Status
	// does not count.
	Else []string
}

// How tells the owner what to run to sign in.
func (s SignIn) How() string {
	switch {
	case s.Command == "":
		return "Sign in with its own command."
	case s.NoBrowser == "":
		return "Run `" + s.Command + "`."
	}
	return "Run `" + s.Command + "`, or `" + s.NoBrowser + "` on a computer without a browser."
}

// A SignsIn plugin knows how its harness is signed in.
type SignsIn interface {
	Plugin
	SignIn() SignIn
}

// SignIn is the named plugin's sign-in; the zero value when it gives none.
func (r *Registry) SignIn(name string) SignIn {
	if r != nil {
		if p, ok := r.plugins[name].(SignsIn); ok {
			return p.SignIn()
		}
	}
	return SignIn{}
}

// The bounds of one status command; signInMax is for each output.
const (
	signInBound = 3 * time.Second
	signInMax   = 16 << 10
)

// SaysSignedOut reports that the CLI (bin, else Status's name on PATH) says in
// env that it is not signed in. False is no statement: it never means signed
// in.
func (s SignIn) SaysSignedOut(ctx context.Context, bin string, env []string) bool {
	if s.Status == nil || slices.ContainsFunc(env, func(kv string) bool {
		name, value, _ := strings.Cut(kv, "=")
		return value != "" && slices.Contains(s.Else, name)
	}) {
		return false
	}
	if bin == "" {
		bin = s.Status[0]
	}
	ctx, cancel := context.WithTimeout(ctx, signInBound)
	defer cancel()
	var out, errOut limited // each stream is copied on its own
	cmd := exec.CommandContext(ctx, bin, s.Status[1:]...)
	cmd.Env, cmd.Stdout, cmd.Stderr = append(slices.Clone(env), s.Env...), &out, &errOut
	var exit *exec.ExitError
	return errors.As(procrun.RunGroup(ctx, cmd), &exit) && exit.Exited() && !out.over && !errOut.over &&
		s.SignedOut(out.b.String(), errOut.b.String())
}

// limited keeps up to signInMax bytes and says when more came.
type limited struct {
	b    bytes.Buffer
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > signInMax {
		l.over = true
	} else {
		l.b.Write(p)
	}
	return len(p), nil
}
