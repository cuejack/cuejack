// Package local provides the Unix-socket API for the local task ledger.
package local

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cuejack/cuejack/internal/awake"
	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/events"
	"github.com/cuejack/cuejack/internal/federation"

	"github.com/cuejack/cuejack/internal/executor"
	"github.com/cuejack/cuejack/internal/host"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/relay/route"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/table"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/usagespool"
)

type Options struct {
	// Price supplies the reference-price loop. The composition root gives its zero value.
	Price *price.Options
	// Config is the owner's executor configuration: harness envelopes and
	// effective profiles. Profiles, when set, replaces it: the daemon's
	// profiles file, loaded again when it changes.
	Config   host.Config
	Profiles *host.ProfilesFile
	// Executor, when set, drives executor sessions for the daemon's lifetime.
	// Root and Profiles (for contexts recorded before configuration
	// snapshots) are filled from the daemon.
	Executor *executor.Options
	// Harnesses are the daemon's harness plugins; their attached push
	// plugins deliver digests for the daemon's lifetime.
	Harnesses *harness.Registry
	// Cards draws the cards of the phone's conversations.
	Cards service.CardDrawer
	Log   io.Writer
	// Lock is the state directory's lock when the caller took it with
	// LockState before doing work that only the owner of the directory may
	// do; ServeWithOptions releases it. Without it, ServeWithOptions locks.
	Lock *StateLock
	// Environment says where the daemon's environment came from; health
	// shows it.
	Environment Environment
	// Setup is the composition root's part of the owner's setup read
	// (GET /v1/setup); the state directory is filled from the daemon.
	Setup service.SetupOptions
	// SteerWait bounds how long message waits for a steer's outcome; zero
	// is service.DefaultSteerWait.
	SteerWait time.Duration
	// Waits shortens the service's product bounds for tests whose claim
	// does not depend on their length; zero fields keep them.
	Waits service.Waits
	// SocketTimeout replaces the 10 s read and write timeouts of the
	// agent and owner sockets (tests); zero keeps them.
	SocketTimeout time.Duration
	// MCP, given by the composition root, builds the originator MCP server
	// the agent socket serves to relays (relay.go) over the daemon's
	// service. Without it the relay route answers unavailable.
	MCP func(*service.Service) MCPRelay
	// RelayWriteWait bounds each write to a relay connection; zero is
	// 30 s. Tests set less.
	RelayWriteWait time.Duration
	// Remote, given by the composition root, builds the handler of the
	// remote MCP endpoint (mcp.Remote, remote.md) over the daemon's
	// service, for the loopback port it listens on. The endpoint serves
	// only when the owner's remoteMCPPort setting names a port (or
	// RemoteAddr is set); without Remote it never serves.
	Remote func(svc *service.Service, port int) http.Handler
	// Ingress, given by the composition root, builds the handler of the
	// Mac's ingress at the relay for its public base URL (IngressBase);
	// without Ingress it never serves.
	Ingress func(svc *service.Service, base string) http.Handler
	// Push shapes the channels' pusher of connected agents
	// (remote-channels.md); its zero value is the daemon's (tests change
	// its timings).
	Push delivery.PushOptions
	// Webhook pushes MCP Events to webhook subscribers (events.md); the
	// remote endpoint the composition root builds serves their
	// subscriptions with the same one. nil pushes none.
	Webhook *events.Webhook
	// IngressConnect replaces connector.RunIngress (tests).
	IngressConnect func(context.Context, connector.Ingress)
	// RemoteAddr replaces the setting's address; tests give
	// "127.0.0.1:0". It must be a loopback IP address.
	RemoteAddr string
	// PortRetry replaces portRetry (tests).
	PortRetry time.Duration
	// OwnerWeb, given by the composition root, builds the handler of the
	// owner web listener (rc.New, rc.md) over the daemon's service, for its
	// loopback port and the owner's ownerWebHosts; without OwnerWeb it never
	// serves. key is the Mac key, for the direct route's native channel; nil
	// (and port 0) while the listener is off. The handler also serves the
	// phones' room when it is a relay.Handler.
	OwnerWeb func(svc *service.Service, port int, hosts []string, key *ownerrelay.MacKey) http.Handler
	// OwnerWebAddr replaces the setting's address; tests give
	// "127.0.0.1:0". It must be a loopback IP address.
	OwnerWebAddr string
	// FederationTransport wraps this daemon's transport to other machines;
	// tests inject faults with it.
	FederationTransport func(http.RoundTripper) http.RoundTripper
	// FederationRoutes replaces the memory of the routes to paired
	// machines, and FederationDirect the client of a direct address's
	// upgrade request (tests: a memory with their clock, a client that
	// reaches their listener).
	FederationRoutes *route.Memory
	FederationDirect *http.Client
	// HintLookup resolves the advertised names for their dial hints; nil is
	// the system resolver. Tests give a fake one, so no test asks a real
	// resolver.
	HintLookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// TableNow replaces the wall clock that ends tables and invitations
	// (tests).
	TableNow func() time.Time
	// DefaultRelay replaces task.DefaultRelayURL as this daemon's relay
	// setting default; tests give a local relay. "" keeps it.
	DefaultRelay string
	// KeepAwake, given by the composition root, runs the keep-awake keeper
	// for the daemon's lifetime; tests give a fake command. Without it no
	// keeper runs.
	KeepAwake *awake.Options
}

// Environment describes the daemon's environment without any value: a
// one-line summary for both sockets and the variable names for the owner.
// Profiles is the digest health reports for a daemon given its
// configuration in memory (host.ProfilesDigest), for the owner only;
// with Options.Profiles the digest is the file's as loaded now.
type Environment struct {
	// Build is the daemon's build version; owner health names it, so an
	// installer can see that the new build answers.
	Build    string
	Summary  string
	Names    []string
	Profiles string
}

// StateLock is a state directory's daemon lock, held until Close.
type StateLock struct{ file *os.File }

// Close releases the lock and then closes its file. The release is
// explicit: flock belongs to the open file description, and a child forked
// by any goroutine of this process shares it until the child execs, so a
// close alone can leave the directory locked after the daemon has stopped.
func (l *StateLock) Close() error {
	unlock := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	return errors.Join(unlock, l.file.Close())
}

// CheckState makes sure that dir is a private state directory with nothing in
// the place of its files.
func CheckState(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("state directory %s must be a private directory (mode 0700, not %o); chmod 700 it", dir, info.Mode().Perm())
	}
	// Reject final-component symlinks before opening private state files. The
	// containing directory is owner-only; this is not an agent sandbox boundary.
	for _, name := range []string{"daemon.lock", "tasks.db", "tasks.db-wal", "tasks.db-shm"} {
		path := filepath.Join(dir, name)
		if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
			return fmt.Errorf("state file is not regular: %s", name)
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// LockState checks dir (CheckState) and takes its daemon lock, which the
// returned lock holds until it is closed. It fails when another daemon owns dir.
func LockState(dir string) (*StateLock, error) {
	if err := CheckState(dir); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("another daemon owns this state directory: %w", err)
	}
	return &StateLock{file: lock}, nil
}

// Running reports whether a daemon holds the lock of dir. It makes no file.
func Running(dir string) (bool, error) {
	lock, err := os.Open(filepath.Join(dir, "daemon.lock"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

func ServeWithOptions(ctx context.Context, dir string, ready io.Writer, options Options) error {
	lock := options.Lock
	if lock == nil {
		var err error
		if lock, err = LockState(dir); err != nil {
			return err
		}
	}
	defer lock.Close()
	state, err := openState(ctx, dir, filepath.Join(dir, "backups"), dir, options)
	if err != nil {
		return err
	}
	store, svc, keys, settings := state.store, state.svc, state.keys, state.settings
	defer store.Close()
	roles := []service.Role{service.Agent, service.Owner}
	var listeners []net.Listener
	for _, role := range roles {
		listener, err := listen(SocketPath(dir, role))
		if err != nil {
			return err
		}
		defer listener.Close()
		listeners = append(listeners, listener)
	}
	svc.SetCards(options.Cards)
	if options.Profiles != nil {
		svc.SetProfiles(options.Profiles)
	}
	svc.SetWorktreeRoot(filepath.Join(dir, "worktrees"))
	svc.SetLog(options.Log)
	options.Setup.StateDir = dir
	svc.SetSetup(options.Setup)
	if options.SteerWait > 0 {
		svc.SetSteerWait(options.SteerWait)
	}
	svc.SetWaits(options.Waits)
	var relayed *relays
	if options.MCP != nil {
		relayed = newRelays(ctx, options.MCP(svc), options.RelayWriteWait)
	}
	svc.SetRunningSettings(service.Settings(settings))
	priceOptions := price.Options{}
	if options.Price != nil {
		priceOptions = *options.Price
	}
	prices := price.New(dir, settings.RefreshesPrices(), priceOptions)
	svc.SetPrices(prices)
	// A waiting listener's port must still be the setting's.
	saved := func(port func(task.Settings) int) func() bool {
		return func() bool {
			now, err := store.Settings(ctx)
			return err == nil && port(now) == port(settings)
		}
	}
	var remote, ownerWeb *savedPort
	if options.Remote != nil {
		remote, err = listenLoopback(options.RemoteAddr, settings.RemoteMCPPort, "remote MCP endpoint", options,
			saved(func(s task.Settings) int { return s.RemoteMCPPort }))
		if err != nil {
			return err
		}
	}
	if remote != nil {
		defer remote.Close()
		listeners = append(listeners, remote)
	}
	if options.OwnerWeb != nil {
		ownerWeb, err = listenLoopback(options.OwnerWebAddr, settings.OwnerWebPort, "owner web listener", options,
			saved(func(s task.Settings) int { return s.OwnerWebPort }))
		if err != nil {
			return err
		}
	}
	// One owner web handler serves the listener and the phones' room, so
	// both routes share its checks and its bound. The native channel of the
	// direct route needs the Mac key now, a room when it opens.
	var ownerWebHandler http.Handler
	if options.OwnerWeb != nil {
		port := 0
		var key *ownerrelay.MacKey
		if ownerWeb != nil {
			port = ownerWeb.port
			if key, err = keys.load(ctx); err != nil {
				return fmt.Errorf("owner web: %w", err)
			}
		}
		ownerWebHandler = options.OwnerWeb(svc, port, settings.OwnerWebHosts, key)
	}
	// One value for the machine's health and for the device's stream
	// answers, fixed for the daemon's life.
	advertised := advertisedRoutes(ownerWebHandler, ownerWeb != nil, options.Log)
	if h, ok := ownerWebHandler.(interface{ SetAdvertisedRoutes([]string) }); ok {
		h.SetAdvertisedRoutes(advertised)
	}
	relaySetting := func(ctx context.Context) (string, error) {
		st, err := store.Settings(ctx)
		return st.Relay(), err
	}
	roomLog := cmp.Or[io.Writer](options.Log, io.Discard)
	var phoneRoom *hostedRoom
	// A phone's direct address is the first that this machine advertises: a
	// loopback name is not, since a phone that dials it dials itself.
	phones := service.Phones{}
	if len(advertised) > 0 {
		phones.Direct = "https://" + strings.TrimPrefix(advertised[0], "wss://") + "/"
	}
	if h, ok := ownerWebHandler.(ownerrelay.Handler); ok {
		phoneRoom = newHostedRoom("phones", service.PhoneRoomLabel, roomLog)
		phoneRoom.need, phoneRoom.relay, phoneRoom.key = store.PhonesHosted, relaySetting, keys.load
		phoneRoom.room = connector.Room{Protocol: ownerrelay.ProtocolV2, MaxChannels: roomChannels, Handler: h}
		phones.Key, phones.Open, phones.Hosting = keys.load, phoneRoom.Open, phoneRoom.Wake
	}
	svc.SetPhones(phones)
	var macKey *ownerrelay.MacKey
	if settings.CloudIngress && options.Ingress != nil {
		if macKey, err = keys.load(ctx); err != nil {
			return fmt.Errorf("cloud ingress: %w", err)
		}
	}
	ingress, ingressBase := cloudIngress(settings, svc, options, macKey)
	if ownerWeb != nil {
		defer ownerWeb.Close()
		listeners = append(listeners, ownerWeb)
	}
	ports := []struct {
		p                     *savedPort
		health, path, setting string
	}{{remote, "remoteMCP", remotePath, service.PortRemoteMCP}, {ownerWeb, "ownerWeb", "/", service.PortOwnerWeb}}
	// Health names what serves now.
	served := func() map[string]string {
		out := map[string]string{}
		for _, l := range ports {
			if l.p != nil && l.p.listener() != nil {
				out[l.health] = fmt.Sprintf("http://127.0.0.1:%d%s", l.p.port, l.path)
			}
		}
		if ingress != nil {
			out["cloudMCP"] = ingressBase + remotePath
		}
		return out
	}
	svc.SetPortsTaken(func() (out []service.PortTaken) {
		for _, l := range ports {
			if l.p != nil && l.p.listener() == nil && l.p.saved() {
				out = append(out, service.PortTaken{Setting: l.setting, Port: l.p.port})
			}
		}
		return out
	})
	// Federation: the room's channels reach the federation server through
	// fedListener; the room's keeper wakes on each invitation, pairing and
	// revocation.
	fedRoom := newHostedRoom("federation", federation.RoomLabel, roomLog)
	// The dial hints of the advertised names, looked up in the background.
	var hints *federation.DialHints
	if len(advertised) > 0 {
		hints = &federation.DialHints{Routes: advertised, Lookup: options.HintLookup}
	}
	fed := service.Federation{StateDir: dir, Transport: options.FederationTransport, Key: keys.get, Wake: connector.WakeC,
		Routes: advertised, Hints: hints,
		RouteMemory: options.FederationRoutes, DirectClient: options.FederationDirect,
		Open: fedRoom.Open, Hosting: fedRoom.Wake}
	if fed.RuntimeID, err = newRuntimeID(); err != nil {
		return err
	}
	fedListener := newFedListener()
	defer fedListener.Close()
	listeners = append(listeners, fedListener)
	fedChannels := newFedChannels(fedListener)
	fedRoom.need = func(ctx context.Context) (bool, error) { return store.FederationHosted(ctx, time.Now()) }
	fedRoom.relay, fedRoom.key = relaySetting, keys.get
	fedRoom.room = connector.Room{Protocol: federation.Protocol, MaxChannels: roomChannels, Handler: fedChannels}
	// The direct listener serves the federation path beside the native
	// channel, with its own label and budget.
	if r, ok := ownerWebHandler.(interface {
		SetChannelRoute(path, label string, budget int, h ownerrelay.Handler)
	}); ok {
		r.SetChannelRoute(federation.DirectPath, federation.Protocol, fedDirectChannels, fedDirect{ch: fedChannels, room: fedRoom, svc: svc})
	}
	svc.SetFederation(fed)
	// The Tables runtime always runs.
	tables := table.New(table.Options{Store: store, StateDir: dir, Log: options.Log, Now: options.TableNow})
	svc.SetTables(tables)
	// Before the owner socket serves, so it never meets an add that is
	// writing a credential.
	for _, err := range svc.CleanCredentials(ctx) {
		fmt.Fprintf(cmp.Or[io.Writer](options.Log, io.Discard), "cuejack pairing cleanup: %v\n", err)
	}
	// A forward still sending was in flight when the daemon stopped: it is
	// unknown, settled in the background, never sent again.
	if err := store.StopSending(ctx); err != nil {
		return err
	}
	socketTimeout := cmp.Or(options.SocketTimeout, 10*time.Second)
	servers := make([]*http.Server, len(roles))
	for i, role := range roles {
		servers[i] = &http.Server{
			Handler: newHandler(svc, role, options.Environment, relayed, served), ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: socketTimeout, WriteTimeout: socketTimeout,
			IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024,
			BaseContext: func(net.Listener) context.Context { return ctx },
			ConnContext: withConn, ErrorLog: errorLog(options.Log, "cuejack http: "),
		}
	}
	if remote != nil {
		servers = append(servers, remoteServer(ctx, options.Remote(svc, remote.port), options.Log))
	}
	if ownerWeb != nil {
		servers = append(servers, remoteServer(ctx, ownerWebHandler, options.Log))
	}
	servers = append(servers, federationServer(ctx, newFederationHandler(svc), options.Log))
	loops := daemonLoops(store, svc, dir, options)
	if options.Price != nil {
		loops = append(loops, loop{background(func(ctx context.Context, _ io.Writer) { prices.Run(ctx) })})
	}
	loops = append(loops, loop{func(ctx context.Context, _ io.Writer) func() { return tables.Start(ctx) }})
	loops = append(loops, loop{background(func(ctx context.Context, _ io.Writer) { fedRoom.run(ctx) })})
	if phoneRoom != nil {
		loops = append(loops, loop{background(func(ctx context.Context, _ io.Writer) { phoneRoom.run(ctx) })})
	}
	// A wake or a network change probes every relay socket, and the route
	// memory forgets what it learned.
	loops = append(loops, loop{background(connector.Watch)})
	loops = append(loops, loop{background(func(ctx context.Context, _ io.Writer) { svc.WatchRoutes(ctx) })})
	if hints != nil {
		loops = append(loops, loop{background(func(ctx context.Context, _ io.Writer) { hints.Run(ctx, connector.WakeC) })})
	}
	// The usage spool's timer is its only sender.
	loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
		usagespool.Run(ctx, usagespool.Dir(dir), svc, usagespool.Interval, log)
	})})
	if ingress != nil {
		connect := options.IngressConnect
		if connect == nil {
			connect = connector.RunIngress
		}
		loops = append(loops, loop{background(func(ctx context.Context, log io.Writer) {
			ingress.Log = log
			connect(ctx, *ingress)
		})})
	}
	stopLoops := startLoops(ctx, options.Log, loops)
	defer stopLoops()
	done := make(chan error, len(servers))
	for i, server := range servers {
		go func() { done <- server.Serve(listeners[i]) }()
	}
	fmt.Fprintln(ready, "Cuejack local daemon ready")
	// Both sockets and the relay connections on them stop before the
	// deferred loops and store close.
	shutdown := func() error {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var first error
		for _, server := range servers {
			if err := server.Shutdown(shutdownCtx); err != nil {
				_ = server.Close()
				first = cmp.Or(first, err)
			}
		}
		relayed.close()
		return first
	}
	select {
	case err := <-done:
		_ = shutdown()
		return err
	case <-ctx.Done():
		if err := shutdown(); err != nil {
			return err
		}
		for range servers {
			if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
		}
		return nil
	}
}

// SocketPath is the socket for role. Each lives in its own private directory so
// a sandbox can allow the agent directory alone.
func SocketPath(state string, role service.Role) string {
	if role == service.Owner {
		return filepath.Join(state, "owner", "owner.sock")
	}
	return filepath.Join(state, "agent", "agent.sock")
}

// listen creates the socket's private directory and replaces a stale socket.
// The caller holds the state directory lock, which proves no cooperating live
// daemon still serves it.
func listen(socket string) (net.Listener, error) {
	parent := filepath.Dir(socket)
	if err := os.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	info, err := os.Lstat(parent)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("socket directory must be a private directory (mode 0700): %s", filepath.Base(parent))
	}
	if st, err := os.Lstat(socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("socket path is occupied by a non-socket file: %s", filepath.Base(socket))
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

// remotePath is the remote MCP endpoint's path (mcp.RemotePath).
const remotePath = "/mcp"

// remoteServer serves a TCP listener: the remote MCP endpoint or the owner
// web listener. Its writes allow a 50 s notices wait (a status wait is
// at most 30 s); a request's context ends with the daemon's, so waits end
// when it stops.
func remoteServer(ctx context.Context, h http.Handler, logTo io.Writer) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 75 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024,
		BaseContext: func(net.Listener) context.Context { return ctx }, ErrorLog: errorLog(logTo, "cuejack http: ")}
}
