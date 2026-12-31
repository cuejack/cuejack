package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// MachineAddressRequest changes the direct addresses that the owner typed for a
// paired machine. Without Add and Remove it changes nothing and answers the
// addresses.
type MachineAddressRequest struct {
	// Add joins the end of the typed list, when it is not in it.
	Add string `json:"add,omitempty"`
	// Dial is the IP that Add connects to.
	Dial string `json:"dial,omitempty"`
	// Remove leaves the typed list; one not in it changes nothing. It is
	// an address, or the exact text of a typed entry as the list shows it.
	Remove string `json:"remove,omitempty"`
}

// A PinChange is a typed address's dial IP that a call replaced or
// removed: the address was in the list with the dial IP From and now has
// To ("" is none: it connects by its name).
type PinChange struct {
	URL  string `json:"url"`
	From string `json:"from"`
	To   string `json:"to,omitempty"`
}

// MachineAddresses is a paired machine's direct addresses: typed, the
// owner's, in the owner's order, and learned, the newest health answer's.
type MachineAddresses struct {
	PairingID string                    `json:"pairingId"`
	Name      string                    `json:"name"`
	Typed     []federation.TypedAddress `json:"typed"`
	Learned   []string                  `json:"learned"`
	// PinChange is the dial IP that the call replaced or removed, when it did.
	PinChange *PinChange `json:"pinChange,omitempty"`
	// Unusable is the typed entries that are not addresses (an earlier
	// version stored them); no race tries them.
	Unusable []string `json:"unusable,omitempty"`
}

const (
	addressInvalid = "An address is wss://host or wss://host:port, at most 200 bytes, with no user, path, query or fragment. Use ws:// only for a loopback host. Nothing was changed."
	dialInvalid    = "A dial IP is one IPv4 address (100.64.0.1) or one IPv6 address without brackets (fd7a::1), with no name, port or zone. It cannot be unspecified, multicast or IPv6 link-local. Nothing was changed."
)

// MachineAddress changes the typed addresses of the pairing ref names (a
// pairing name or id) and answers them with the learned ones. Removal does not
// depend on the parser, so an entry that an earlier parser stored can leave.
// The race reads the typed list at its start, so a change takes effect at the
// next race and a live channel keeps its route. Owner only.
func (s *Service) MachineAddress(ctx context.Context, role Role, ref string, in MachineAddressRequest) (MachineAddresses, error) {
	if err := require(role, Owner, "typing a machine's address"); err != nil {
		return MachineAddresses{}, err
	}
	var add task.TypedAddress
	var addHost string
	if in.Dial != "" && in.Add == "" {
		return MachineAddresses{}, fail(InvalidArgument, "A dial IP needs the address that dials it. Give the address with add. Nothing was changed.")
	}
	if in.Add != "" {
		addr, err := federation.ParseAddress(in.Add)
		if err != nil {
			return MachineAddresses{}, fail(InvalidArgument, addressInvalid)
		}
		add.URL, addHost = addr.URL, addr.Host
		if in.Dial != "" {
			ip, err := federation.ParseDial(in.Dial)
			if err != nil {
				return MachineAddresses{}, fail(InvalidArgument, dialInvalid)
			}
			if _, err := federation.ParseTyped(federation.TypedAddress{URL: addr.URL, Dial: ip.String()}); err != nil {
				return MachineAddresses{}, fail(InvalidArgument, "Only a wss:// address can have a dial IP. Nothing was changed.")
			}
			add.Dial = ip.String()
		}
	}
	m, err := s.store.MachineByRef(ctx, ref)
	if err != nil {
		return MachineAddresses{}, translate(err, machineMessages)
	}
	var remove []string
	if in.Remove != "" {
		if slices.ContainsFunc(m.Typed, func(t task.TypedAddress) bool { return t.URL == in.Remove }) {
			remove = append(remove, in.Remove)
		}
		if addr, err := federation.ParseAddress(in.Remove); err == nil {
			if addr.URL != in.Remove {
				remove = append(remove, addr.URL)
			}
		} else if len(remove) == 0 {
			return MachineAddresses{}, fail(InvalidArgument, "This is not an address and not a typed entry of the machine. To remove an entry, give its text as the list shows it. Nothing was changed.")
		}
		if len(remove) == 0 {
			remove = append(remove, in.Remove)
		}
	}
	// One typed entry per host: the race runs one candidate per host, so a
	// second URL for a typed host (ws:// beside wss:// of one loopback host)
	// could never run.
	if add.URL != "" {
		for _, t := range m.Typed {
			if a, err := federation.ParseAddress(t.URL); err == nil && t.URL != add.URL && !slices.Contains(remove, t.URL) && a.Host == addHost {
				return MachineAddresses{}, fail(Conflict, fmt.Sprintf("Machine %s has %s for this host. One address per host: remove it first. Nothing was changed.", m.Name, t.URL))
			}
		}
	}
	var pin *PinChange
	if i := slices.IndexFunc(m.Typed, func(t task.TypedAddress) bool { return t.URL == add.URL }); i >= 0 &&
		!slices.Contains(remove, add.URL) && m.Typed[i].Dial != "" && m.Typed[i].Dial != add.Dial {
		pin = &PinChange{URL: add.URL, From: m.Typed[i].Dial, To: add.Dial}
	}
	if add.URL != "" || len(remove) > 0 {
		name := m.Name
		m, err = s.store.TypeAddress(ctx, m.PairingID, add, remove...)
		if errors.Is(err, task.ErrTypedFull) {
			return MachineAddresses{}, fail(Conflict, fmt.Sprintf("Machine %s has %d typed addresses, the most. Remove one first. Nothing was changed.", name, task.MaxTyped))
		}
		if err != nil {
			return MachineAddresses{}, translate(err, machineMessages)
		}
	}
	typed := typedOf(m.Typed)
	return MachineAddresses{PairingID: m.PairingID, Name: m.Name, Typed: typed, Learned: s.learned(m.PairingID),
		PinChange: pin, Unusable: federation.Unusable(typed)}, nil
}

// typedOf is the stored typed entries in the form the parser and the
// wire use.
func typedOf(in []task.TypedAddress) []federation.TypedAddress {
	out := make([]federation.TypedAddress, 0, len(in))
	for _, t := range in {
		out = append(out, federation.TypedAddress(t))
	}
	return out
}

// learned is the addresses that the pairing's newest health answer named;
// none before the first one since the daemon started.
func (s *Service) learned(pairingID string) []string {
	s.linkMu.Lock()
	l := s.links[pairingID]
	s.linkMu.Unlock()
	if l == nil {
		return []string{}
	}
	return l.addrs.Learned()
}
