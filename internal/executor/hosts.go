package executor

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/host"
)

// Hosts is the driver's view of the executor hosts, for the owner's runtime
// health: the sessions whose host answered at the driver's last step, and
// the host directories on disk. It holds no work of its own; the service
// reads it when the owner asks.
type Hosts struct {
	root   string
	mu     sync.Mutex
	linked map[string]bool // by session id
}

// NewHosts is the view of the hosts under root/hosts.
func NewHosts(root string) *Hosts { return &Hosts{root: root, linked: map[string]bool{}} }

// link records whether the session's host answered hello at this step.
func (h *Hosts) link(sessionID string, up bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if up {
		h.linked[sessionID] = true
	} else {
		delete(h.linked, sessionID)
	}
}

// Linked counts the sessions whose host answered at the driver's last
// step and that the driver still drives.
func (h *Hosts) Linked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.linked)
}

// Directories lists the session ids that have a host directory, sorted.
// A missing hosts directory is none.
func (h *Hosts) Directories() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(h.root, "hosts"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// serveProbe bounds the connect of Serving.
const serveProbe = 200 * time.Millisecond

// Serving reports whether a host accepts connections on the session's
// link socket. It connects and closes at once, and never takes the
// host's lock: a lock probe (host.Running) could refuse a host that
// starts at that moment.
func (h *Hosts) Serving(ctx context.Context, sessionID string) bool {
	dir, err := host.Dir(h.root, sessionID)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, serveProbe)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", filepath.Join(dir, host.SocketFile))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
