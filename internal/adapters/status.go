package adapters

import (
	"fmt"
	"path"
	"strings"
)

// CLI is one harness CLI as found on PATH. The caller reads Binary and
// Version (its --version line); Status fills the rest.
type CLI struct {
	Provider    string `json:"provider"`
	Command     string `json:"command"`
	Binary      string `json:"binary,omitempty"` // empty: not found
	Version     string `json:"version,omitempty"`
	CheckedWith string `json:"checkedWith,omitempty"`
	// Attached names an attached integration: its CheckedWith comes from the
	// integration's declaration, not from the set; "" for a hosted harness of
	// the set.
	Attached string `json:"attached,omitempty"`
	// Own marks a hosted harness that is its own ACP adapter:
	// its CheckedWith comes from its plugin's version
	// anchor, not from the set.
	Own bool `json:"own,omitempty"`
	// Adapter is the version of the harness's adapter package in the
	// current set.
	Adapter string `json:"adapter,omitempty"`
	// State compares Version with CheckedWith (Compare); "not found"
	// without a binary. "unverified" is a hint, never a block.
	State string `json:"state"`
}

// Status is the adapter set in use and the harness CLIs beside it.
type Status struct {
	Dir      string            `json:"dir"`
	Current  string            `json:"current,omitempty"`
	Previous string            `json:"previous,omitempty"`
	Packages map[string]string `json:"packages,omitempty"`
	// Build is the set this build embeds; a current set that differs is
	// replaced by cuejack adapter upgrade (or setup).
	Build string `json:"build"`
	// Error says why the current set could not be read.
	Error string `json:"error,omitempty"`
	// AttachedError says why the attached integrations' declarations
	// could not be read; their rows are then missing.
	AttachedError string `json:"attachedError,omitempty"`
	CLIs          []CLI  `json:"clis"`
	Line          string `json:"line"`
	// Outside lists the adapter commands of profiles.json outside the
	// current set; the caller fills it.
	Outside []Outside `json:"outside,omitempty"`
}

// Status reads the current set and compares each CLI with the version it
// was checked with. clis come from the caller, one per harness of the build.
func (s Store) Status(build Set, clis []CLI) Status {
	st := Status{Dir: s.Dir, Build: build.ID, CLIs: []CLI{}}
	cur, err := s.ref(currentLink)
	if err == nil {
		err = cur.err
	}
	set := cur.set
	switch {
	case err != nil:
		st.Current, st.Error = cur.dir, err.Error()
	case cur.dir != "":
		st.Current, st.Packages = set.ID, set.Packages
	}
	st.Previous, _ = s.Previous()
	for _, c := range clis {
		h, ok := set.Harness(c.Provider)
		if ok && c.Attached == "" && !c.Own {
			for name, v := range set.Packages {
				if path.Base(name) == h.Adapter {
					c.Adapter = v
				}
			}
		}
		switch {
		case c.Binary == "":
			c.State = "not found"
		case c.Attached != "" || c.Own:
			c.State = Compare(c.Version, c.CheckedWith)
		case !ok:
			c.State = "unknown"
		default:
			c.CheckedWith = h.CheckedWith
			c.State = Compare(c.Version, h.CheckedWith)
		}
		st.CLIs = append(st.CLIs, c)
	}
	st.Line = st.line(set)
	return st
}

// line is the one-line summary that adapter status, service status and
// the setup read show.
func (st Status) line(set Set) string {
	var b strings.Builder
	switch {
	case st.Error != "":
		fmt.Fprintf(&b, "set %s cannot be read: %s", st.Current, st.Error)
	case st.Current == "":
		b.WriteString("no adapter set installed; run cuejack setup")
	default:
		var pkgs []string
		for _, v := range strings.Split(set.Versions(), ", ") {
			pkgs = append(pkgs, path.Base(v))
		}
		fmt.Fprintf(&b, "%s (%s)", st.Current, strings.Join(pkgs, ", "))
		if st.Current != st.Build {
			fmt.Fprintf(&b, "; this build has %s: run cuejack adapter upgrade", st.Build)
		}
	}
	for _, c := range st.CLIs {
		if c.Attached != "" {
			if c.State == "unverified" || c.State == "older" {
				fmt.Fprintf(&b, "; attached %s %s %s (checked with %s)", c.Attached, Version(c.Version), c.State, c.CheckedWith)
			} else if c.State == "checked" {
				fmt.Fprintf(&b, "; attached %s %s checked", c.Attached, Version(c.Version))
			}
			continue
		}
		switch c.State {
		case "not found":
			fmt.Fprintf(&b, "; %s not found", c.Command)
		case "checked":
			fmt.Fprintf(&b, "; %s %s checked", c.Command, Version(c.Version))
		case "unverified", "older":
			fmt.Fprintf(&b, "; %s %s %s (checked with %s)", c.Command, Version(c.Version), c.State, c.CheckedWith)
		default:
			v := Version(c.Version)
			if v == "" {
				v = "version unknown"
			}
			fmt.Fprintf(&b, "; %s %s", c.Command, v)
		}
	}
	return b.String()
}
