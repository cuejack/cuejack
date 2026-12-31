package service

import (
	"context"

	"github.com/cuejack/cuejack/internal/task"
)

// MachineNameRequest sets or clears a machine's display name.
type MachineNameRequest struct {
	// Machine is a pairing name, a pairing id or a machine id; "" is this
	// machine.
	Machine string `json:"machine,omitempty"`
	// Name is the display name; "" clears it.
	Name string `json:"name"`
}

// MachineName is a machine's display name after a change.
type MachineName struct {
	MachineID   string `json:"machineId"`
	DisplayName string `json:"displayName"`
	// Set is false when DisplayName is the fallback: this machine's host
	// name, or the pairing name.
	Set bool `json:"set"`
}

// DisplayName is a machine's display name: the owner's name for its id, else
// fallback.
func DisplayName(names map[string]string, machineID, fallback string) string {
	if name := names[machineID]; name != "" {
		return name
	}
	return fallback
}

const displayNameInvalid = "A display name is 1 to 40 characters on one line, without space at either end."

// SetMachineName sets or clears the display name of this machine or of a
// paired one. It is presentation only: pairing names, handles and
// commands do not change. Owner only.
func (s *Service) SetMachineName(ctx context.Context, role Role, in MachineNameRequest) (MachineName, error) {
	if err := require(role, Owner, "naming a machine"); err != nil {
		return MachineName{}, err
	}
	if in.Name != "" && !task.DisplayNameValid(in.Name) {
		return MachineName{}, fail(InvalidArgument, displayNameInvalid)
	}
	id, fallback, err := s.namedMachine(ctx, in.Machine)
	if err != nil {
		// A removed pairing's name can still be cleared by its machine id.
		if in.Name != "" {
			return MachineName{}, err
		}
		settings, readErr := s.store.Settings(ctx)
		if readErr != nil {
			return MachineName{}, translate(readErr, messages{})
		}
		if _, ok := settings.MachineNames[in.Machine]; !ok {
			return MachineName{}, err
		}
		id, fallback = in.Machine, ""
	}
	if s.beforeMachineNameWrite != nil {
		s.beforeMachineNameWrite()
	}
	if err := s.store.SetMachineName(ctx, id, in.Name); err != nil {
		return MachineName{}, translate(err, messages{
			invalid: "This machine has too many display names. Clear one with cuejack machine display-name --clear --machine MACHINE.",
		})
	}
	display := in.Name
	if display == "" {
		display = fallback
	}
	return MachineName{MachineID: id, DisplayName: display, Set: in.Name != ""}, nil
}

// namedMachine resolves a display name's machine: "" or this machine's
// id is this machine; else a pairing by pairing id, by the name of one
// that was not removed, or by its machine id (the latest pairing that
// was not removed first). The fallback is the host name or pairing name.
func (s *Service) namedMachine(ctx context.Context, ref string) (id, fallback string, _ error) {
	self, err := s.store.Identity(ctx)
	if err != nil {
		return "", "", translate(err, machineMessages)
	}
	if ref == "" || ref == self.MachineID {
		return self.MachineID, HostName(), nil
	}
	if m, err := s.store.MachineByRef(ctx, ref); err == nil {
		return m.MachineID, m.Name, nil
	}
	machines, err := s.store.Machines(ctx)
	if err != nil {
		return "", "", translate(err, machineMessages)
	}
	var found *task.Machine
	for i, m := range machines {
		if m.MachineID == ref && (found == nil || m.State != "removed") {
			found = &machines[i]
		}
	}
	if found == nil {
		return "", "", fail(NotFound, "No machine has this name or id. List them with cuejack machine list.")
	}
	return found.MachineID, found.Name, nil
}
