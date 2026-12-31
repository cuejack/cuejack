package host

import (
	"context"
	"errors"
	"os"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// SaysSignedOut reports that the CLI of the profile's harness says that it is
// not signed in, asked in the environment its sessions get.
func (p Profile) SaysSignedOut(ctx context.Context, plugins *harness.Registry) bool {
	return plugins.SignIn(p.Provider).SaysSignedOut(ctx, p.Path, p.Environ(plugins.Environ(p.Provider, os.Environ())))
}

// signInText is the cause and the command for ACP's typed auth error.
func (h *Host) signInText() string {
	name := h.prof.Name
	if h.prof.Provider != "" {
		name = h.plugins.DisplayName(h.prof.Provider)
	}
	return name + " asks for a sign-in. " + h.plugins.SignIn(h.prof.Provider).How()
}

// signInAsked is ACP's auth error in err, with the host's words (sink), or nil.
func signInAsked(err error) *acp.RPCError {
	if e := (*acp.RPCError)(nil); errors.As(err, &e) && e.Code == acp.CodeAuthRequired {
		return e
	}
	return nil
}
