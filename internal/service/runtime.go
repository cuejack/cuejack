package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"sync/atomic"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

// processStart is when this process started, as near as the package can tell:
// the daemon's uptime.
var processStart = time.Now()

// Hosts is the driver's view of the executor hosts.
type Hosts interface {
	Linked() int
	Directories() ([]string, error)
	Serving(ctx context.Context, sessionID string) bool
}

// SetHosts sets where the runtime health reads the executor hosts; without
// it the health has no hosts part.
func (s *Service) SetHosts(h Hosts) { s.hosts = h }

// The settings that name a port of this daemon (PortTaken.Setting).
const (
	PortRemoteMCP = "remoteMCPPort"
	PortOwnerWeb  = "ownerWebPort"
)

// PortTaken is a saved port that another program has: its listener waits and
// tries the same port again, and the rest of the daemon serves.
type PortTaken struct {
	Setting string `json:"setting"`
	Port    int    `json:"port"`
}

// SetPortsTaken sets where the runtime health and the owner's status read the
// ports that are taken now, before the service serves.
func (s *Service) SetPortsTaken(read func() []PortTaken) { s.portsTaken = read }

func (s *Service) takenPorts() []PortTaken {
	if s.portsTaken == nil {
		return nil
	}
	return s.portsTaken()
}

// RuntimeHealth is the daemon process's health now.
type RuntimeHealth struct {
	Started       time.Time `json:"started"`
	UptimeSeconds int64     `json:"uptimeSeconds"`
	Goroutines    int       `json:"goroutines"`
	// HeapInUse is the bytes in in-use heap spans; HeapFromOS the heap
	// bytes held from the OS and not returned; TotalFromOS all the
	// runtime's bytes held from the OS and not returned.
	HeapInUse   uint64 `json:"heapInUse"`
	HeapFromOS  uint64 `json:"heapFromOS"`
	TotalFromOS uint64 `json:"totalFromOS"`
	GCCycles    uint32 `json:"gcCycles"`
	// OpenFiles is the process's open file descriptors; -1 when the
	// platform does not list them.
	OpenFiles int          `json:"openFiles"`
	Hosts     *HostsHealth `json:"hosts,omitempty"`
	// Machines and Devices are the channels to paired machines and from phones,
	// as this process saw them; Window is how many newest calls a machine's
	// percentiles cover.
	Machines []ChannelHealth `json:"machines"`
	Devices  []ChannelHealth `json:"devices"`
	Window   int             `json:"window"`
	// Push is the push worker's health.
	Push PushHealth `json:"push"`
	// Ledger is the ledger file and the kept activity.
	Ledger LedgerHealth `json:"ledger"`
	// PortsTaken are the saved ports that another program has.
	PortsTaken []PortTaken `json:"portsTaken,omitempty"`
	// Mismatches says, in plain lines, what does not agree.
	Mismatches []string `json:"mismatches,omitempty"`
	// Updates is SetupOptions.Updates, for a client that waits for them.
	Updates *PartUpdates `json:"updates,omitempty"`
}

// HostsHealth compares the executor hosts with the ledger.
type HostsHealth struct {
	// Linked is the sessions whose host answered at the driver's last step.
	Linked int `json:"linked"`
	// OpenSessions is the ledger's sessions that are open or closing.
	OpenSessions int `json:"openSessions"`
	// Directories is the host directories on disk; Closed those of closed
	// sessions (a kept session keeps its directory); Unknown those of no
	// session in the ledger.
	Directories int `json:"directories"`
	Closed      int `json:"closed"`
	Unknown     int `json:"unknown"`
	// ServingClosed is the directories without an open session whose host
	// still accepts connections on its link.
	ServingClosed int `json:"servingClosed"`
}

// Runtime reads the daemon's runtime health, for the owner only. It is
// cheap: memory statistics, one directory list each for descriptors and
// hosts, one ledger read, and a connect to the link of each host
// directory without an open session.
func (s *Service) Runtime(ctx context.Context, role Role) (RuntimeHealth, error) {
	if err := require(role, Owner, "runtime"); err != nil {
		return RuntimeHealth{}, err
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	now := time.Now()
	out := RuntimeHealth{Started: processStart.UTC(), UptimeSeconds: int64(now.Sub(processStart).Seconds()),
		Goroutines: runtime.NumGoroutine(), HeapInUse: m.HeapInuse, HeapFromOS: m.HeapSys - m.HeapReleased,
		TotalFromOS: m.Sys - m.HeapReleased, GCCycles: m.NumGC, OpenFiles: openFiles(), Window: federation.LatencyWindow}
	out.Push, out.PortsTaken = s.pushHealth(), s.takenPorts()
	var err error
	if out.Ledger, err = s.ledgerHealth(ctx); err != nil {
		return RuntimeHealth{}, translate(err, messages{})
	}
	if out.Machines, out.Devices, err = s.channelsHealth(ctx); err != nil {
		return RuntimeHealth{}, translate(err, messages{})
	}
	if s.setup.Updates != nil {
		out.Updates = s.setup.Updates()
	}
	if held := s.setup.Held; held != nil && held() != "" {
		out.Mismatches = append(out.Mismatches, held())
	}
	if s.hosts == nil {
		return out, nil
	}
	h, err := s.hostsHealth(ctx)
	if err != nil {
		return RuntimeHealth{}, translate(err, messages{})
	}
	out.Hosts = &h
	if h.Unknown > 0 {
		out.Mismatches = append(out.Mismatches, count(h.Unknown, "host directory", "host directories")+" without a session in the ledger")
	}
	if h.ServingClosed > 0 {
		out.Mismatches = append(out.Mismatches, count(h.ServingClosed, "host serves", "hosts serve")+" without an open session")
	}
	if h.Linked > h.OpenSessions {
		out.Mismatches = append(out.Mismatches, fmt.Sprintf("%s linked, but the ledger has %d open", count(h.Linked, "host", "hosts"), h.OpenSessions))
	}
	return out, nil
}

// hostsHealth lists the host directories before it reads the ledger. Only
// the driver creates a host directory, for a session row it read, so every
// directory listed has its row committed already; a session's state only
// moves forward (open, closing, closed). A later read therefore finds each
// listed directory's session open if it is open, and one it does not find
// open is closed. In the other order a session started between the reads
// would look closed.
func (s *Service) hostsHealth(ctx context.Context) (HostsHealth, error) {
	h := HostsHealth{Linked: s.hosts.Linked()}
	dirs, err := s.hosts.Directories()
	if err != nil {
		return h, err
	}
	h.Directories = len(dirs)
	sessions, err := s.store.ActiveSessions(ctx)
	if err != nil {
		return h, err
	}
	h.OpenSessions = len(sessions)
	open := make(map[string]bool, len(sessions))
	for _, x := range sessions {
		open[x.ID] = true
	}
	for _, id := range dirs {
		if open[id] {
			continue
		}
		switch _, err := s.store.Session(ctx, id); {
		case errors.Is(err, task.ErrNotFound):
			h.Unknown++
		case err != nil:
			return h, err
		default:
			h.Closed++
		}
		if s.hosts.Serving(ctx, id) {
			h.ServingClosed++
		}
	}
	return h, nil
}

// openFiles counts the process's open descriptors from /dev/fd (macOS;
// on Linux a link to /proc/self/fd), less the one the listing opens.
func openFiles() int {
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		return -1
	}
	return len(entries) - 1
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Profile kinds and the CPU profile's bounds in seconds.
const (
	ProfileCPU         = "cpu"
	ProfileHeap        = "heap"
	ProfileGoroutine   = "goroutine"
	DefaultProfileSecs = 30
	MaxProfileSecs     = 120
)

// RuntimeProfileRequest asks for one runtime profile: CPU for Seconds (zero is
// DefaultProfileSecs), or a heap or goroutine snapshot (Seconds zero).
type RuntimeProfileRequest struct {
	Kind    string `json:"kind"`
	Seconds int    `json:"seconds,omitempty"`
}

// RuntimeProfile is a runtime/pprof profile in its gzipped protobuf form, for
// go tool pprof.
type RuntimeProfile struct {
	Kind    string `json:"kind"`
	Seconds int    `json:"seconds,omitempty"`
	Data    []byte `json:"data"`
}

// profiling admits one profile at a time.
var profiling atomic.Bool

// RuntimeProfile writes a runtime profile of the daemon, for the owner only. A
// second one while one runs is refused; a CPU profile stops early when
// the caller goes.
func (s *Service) RuntimeProfile(ctx context.Context, role Role, in RuntimeProfileRequest) (RuntimeProfile, error) {
	if err := require(role, Owner, "profile"); err != nil {
		return RuntimeProfile{}, err
	}
	switch in.Kind {
	case ProfileCPU:
		if in.Seconds == 0 {
			in.Seconds = DefaultProfileSecs
		}
		if in.Seconds < 1 || in.Seconds > MaxProfileSecs {
			return RuntimeProfile{}, fail(InvalidArgument, fmt.Sprintf("seconds must be from 1 to %d", MaxProfileSecs))
		}
	case ProfileHeap, ProfileGoroutine:
		if in.Seconds != 0 {
			return RuntimeProfile{}, fail(InvalidArgument, "seconds applies only to a cpu profile")
		}
	default:
		return RuntimeProfile{}, fail(InvalidArgument, "kind must be cpu, heap or goroutine")
	}
	if !profiling.CompareAndSwap(false, true) {
		return RuntimeProfile{}, fail(Conflict, "a profile is running; wait for it to end")
	}
	defer profiling.Store(false)
	var buf bytes.Buffer
	if in.Kind != ProfileCPU {
		if err := pprof.Lookup(in.Kind).WriteTo(&buf, 0); err != nil {
			return RuntimeProfile{}, translate(err, messages{})
		}
		return RuntimeProfile{Kind: in.Kind, Data: buf.Bytes()}, nil
	}
	if err := pprof.StartCPUProfile(&buf); err != nil {
		// Another CPU profile of this process runs (not one of ours).
		return RuntimeProfile{}, fail(Conflict, "a cpu profile is running in the daemon")
	}
	t := time.NewTimer(time.Duration(in.Seconds) * time.Second)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
	pprof.StopCPUProfile()
	if err := ctx.Err(); err != nil {
		return RuntimeProfile{}, translate(err, messages{})
	}
	return RuntimeProfile{Kind: in.Kind, Seconds: in.Seconds, Data: buf.Bytes()}, nil
}
