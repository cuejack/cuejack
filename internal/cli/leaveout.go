package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/service"
)

// The leave-out list is global for the owner; a profile does not change it.

const leaveOutHelp = "HARNESS=plugin:ID or HARNESS=mcp:NAME, such as claude=mcp:playwright: hosted sessions of that harness do not load this plugin or MCP server of your own configuration; everything else stays. It applies at each session's next adapter start (a new session or a wake). Repeatable"

// leaveOutNote is what the settings output says after a change.
const leaveOutNote = "The leave-out list applies at each executor session's next adapter start (a new session or a wake); a running adapter keeps the list it started with."

// leaveOutEntry is one parsed flag value.
type leaveOutEntry struct {
	provider, kind, name string
}

func parseLeaveOut(flag, v string) (leaveOutEntry, error) {
	provider, entry, ok := strings.Cut(v, "=")
	for kind, prefix := range map[string]string{"plugin": "plugin:", "mcp": "mcp:"} {
		if name, is := strings.CutPrefix(entry, prefix); ok && is && provider != "" && name != "" {
			return leaveOutEntry{provider, kind, name}, nil
		}
	}
	return leaveOutEntry{}, fmt.Errorf("--%s takes HARNESS=plugin:ID or HARNESS=mcp:NAME, not %q", flag, v)
}

// storedLeaveOut is a provider's list as the settings hold it; a list
// this build cannot read is an error, so an edit never drops it.
func storedLeaveOut(s service.Settings, provider string) (harness.LeaveOut, error) {
	var l harness.LeaveOut
	if raw := s.HostedLeaveOut[provider]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &l); err != nil {
			return l, fmt.Errorf("the stored leave-out list of %s cannot be read: %v", provider, err)
		}
	}
	return l, nil
}

// leaveOutPatch applies the added and kept entries to the settings read
// at revision s.Revision and returns the new list of each provider they
// name. Keeping an entry that is not in the list is an error.
func leaveOutPatch(s service.Settings, add, keep list) (map[string]harness.LeaveOut, error) {
	out := map[string]harness.LeaveOut{}
	edit := func(flag, v string, f func(names *[]string, name string) error) error {
		e, err := parseLeaveOut(flag, v)
		if err != nil {
			return err
		}
		l, ok := out[e.provider]
		if !ok {
			if l, err = storedLeaveOut(s, e.provider); err != nil {
				return err
			}
		}
		names := &l.Plugins
		if e.kind == "mcp" {
			names = &l.MCPServers
		}
		if err := f(names, e.name); err != nil {
			return err
		}
		out[e.provider] = l
		return nil
	}
	for _, v := range add {
		if err := edit("hosted-leave-out", v, func(names *[]string, name string) error {
			if !slices.Contains(*names, name) {
				*names = append(*names, name)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	for _, v := range keep {
		if err := edit("hosted-keep", v, func(names *[]string, name string) error {
			i := slices.Index(*names, name)
			if i < 0 {
				return fmt.Errorf("--hosted-keep %s: the leave-out list does not have it", v)
			}
			*names = slices.Delete(*names, i, i+1)
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// leaveOutRows writes one row per provider with a list and
// one per provider with entries an open session did not apply.
func leaveOutRows(tw io.Writer, s service.Settings) {
	providers := make([]string, 0, len(s.HostedLeaveOut))
	for p := range s.HostedLeaveOut {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	for _, p := range providers {
		l, err := storedLeaveOut(s, p)
		text := strings.Join(l.Sorted().Entries(), ", ")
		if err != nil {
			text = "unreadable by this version of Cuejack"
		}
		if text != "" {
			row(tw, "leave out "+p, text)
		}
	}
	// Entries an open session's last adapter start did not apply.
	providers = providers[:0]
	for p := range s.LeaveOutNotApplied {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	for _, p := range providers {
		var parts []string
		for _, n := range s.LeaveOutNotApplied[p] {
			parts = append(parts, n.Text())
		}
		row(tw, "not applied "+p, strings.Join(parts, "; "))
	}
}
