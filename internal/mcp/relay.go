package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/local"
	"github.com/cuejack/cuejack/internal/service"
)

// Relayed is the daemon's originator MCP server, served to each `cuejack mcp`
// relay over the agent socket (local.MCPRelay). It owns everything the stdio
// process used to own: both eras, the binders, the catalog, instructions,
// argument decoding, result views and errors. Each relay connection gets the
// binder its descriptor names, built here from the descriptor alone, never
// from the daemon's environment.
type Relayed struct {
	svc     Service
	plugins *harness.Registry
	version string
	log     io.Writer
	lines   *onceLog
	// catalog, when set, changes what a connection serves; tests use it to
	// stand for another daemon version.
	catalog func(instructions string, tools []Tool) (string, []Tool)
}

// NewRelayed serves the originator tools over svc, the daemon's service
// with agent authority (AgentService), with plugins' binders. log takes the
// diagnostics a stdio server wrote to stderr.
func NewRelayed(svc Service, plugins *harness.Registry, version string, log io.Writer) *Relayed {
	if log == nil {
		log = io.Discard
	}
	return &Relayed{svc: svc, plugins: plugins, version: version, log: log, lines: newOnceLog(log)}
}

// relayInstance is the form of a relay instance id: "mcp-" and 16 to 64
// lowercase hex digits.
var relayInstance = regexp.MustCompile(`^mcp-[0-9a-f]{16,64}$`)

func (d *Relayed) Accept(ctx context.Context, desc local.RelayDescriptor) (local.RelaySession, error) {
	if !relayInstance.MatchString(desc.Instance) {
		return nil, invalid("the relay instance must be mcp- and 16 to 64 lowercase hex digits")
	}
	modes := 0
	for _, set := range []bool{desc.Client != "", desc.Originator != "", desc.Join} {
		if set {
			modes++
		}
	}
	if modes != 1 {
		return nil, invalid("give exactly one of client, originator or join")
	}
	if desc.Home != "" {
		if p, ok := d.plugins.Binding(desc.Client); !ok || !p.TakesHome() {
			return nil, invalid("home needs a client whose binding takes a home")
		}
	}
	b, load, err := d.binder(desc)
	if err != nil {
		return nil, err
	}
	reports := newEras(ctx, func(ctx context.Context, in service.MCPRequest) error {
		_, err := d.svc.RecordMCP(ctx, in)
		return err
	})
	s := originatorServer(ctx, d.svc, b, d.version, d.lines, reports)
	if d.catalog != nil {
		s.Instructions, s.Tools = d.catalog(s.Instructions, s.Tools)
	}
	s.Relayed = true
	c := revision(s.Instructions, s.Tools)
	reports.relay, reports.catalog = local.RelayProtocol, c.Catalog
	return &relayed{server: s, catalog: c, reports: reports, log: d.log, load: load}, nil
}

// binder is the binder a descriptor names, as `cuejack mcp` built it when it
// served the tools itself, with the nested guard of an executor's relay.
func (d *Relayed) binder(desc local.RelayDescriptor) (Binder, *loadLink, error) {
	var b Binder
	var load *loadLink
	switch {
	case desc.Join:
		b = &Joined{Connection: desc.Instance, Check: d.svc.BindJoined, Clients: d.plugins}
	case desc.Originator != "":
		b = Checked{Inner: Explicit(desc.Originator), Check: d.svc.CheckCaller}
	default:
		plugin, ok := d.plugins.Binding(desc.Client)
		if !ok {
			return nil, nil, invalid("client " + desc.Client + " has no MCP binding")
		}
		o := harness.BindOptions{Home: desc.Home, Log: d.log,
			Register: func(ctx context.Context, id string, address json.RawMessage) error {
				_, err := d.svc.RegisterOriginator(ctx, service.RegisterRequest{Originator: id, Address: address})
				return err
			},
			CallSession: d.svc.TakeCallSession,
			Liveness: func(ctx context.Context, session string) (harness.Live, error) {
				// The waiter that serves the session is its role's: the
				// session key resolves first.
				role, err := d.svc.Resolve(ctx, session)
				if err != nil {
					return harness.Live{}, err
				}
				l, err := d.svc.Liveness(ctx, role)
				return harness.Live{Live: l.Live, Reason: l.Reason, Registered: l.Registered}, err
			}}
		// An executor's own session is an executor on the roster, never a session.
		if !desc.Executor {
			o.Join = func(ctx context.Context, id string, address json.RawMessage) error {
				_, err := d.svc.RegisterAgent(ctx, service.RegisterAgentRequest{Originator: id, Address: address})
				return err
			}
		}
		// A Loader's child is its session's load; an executor's session is an
		// executor on the roster, never a load. It opens when the
		// connection's frames start (relayed.Serve).
		if _, loads := plugin.(harness.Loader); loads && !desc.Executor && desc.Process != nil {
			load = &loadLink{svc: d.svc, id: desc.Instance, harness: plugin.Name(), home: desc.Home, process: *desc.Process}
			o.Load = load
		}
		var err error
		if b, err = plugin.Binder(o); err != nil {
			return nil, nil, invalid(err.Error())
		}
	}
	if desc.Executor {
		b = Nested{Inner: b, Incarnation: desc.Incarnation, Allowed: func(ctx context.Context) (bool, error) {
			s, err := d.svc.Settings(ctx)
			return s.NestedDelegation, err
		}}
	}
	return b, load, nil
}

// loadLink is a binder's side of its connection's load (harness.LoadLink): it
// owns the connection's open, and every operation goes through that handle,
// never through the reused instance id.
type loadLink struct {
	svc     Service
	id      string
	harness string
	home    string
	process harness.LoadProcess
	opened  time.Time
	// load is the connection's open; nil until it opens, or when it could
	// not.
	load *service.Load
}

func (l *loadLink) Process() harness.LoadProcess { return l.process }
func (l *loadLink) OpenedAt() time.Time          { return l.opened }

// open opens the load for the connection's life; a load that cannot open
// leaves the connection without one (its Bind fails, and the binder binds
// calls as before).
func (l *loadLink) open(ctx context.Context, log io.Writer) bool {
	l.opened = time.Now()
	var err error
	if l.load, err = l.svc.OpenLoad(ctx, service.LoadRequest{ID: l.id, Harness: l.harness, Home: l.home, Process: l.process}); err != nil {
		fmt.Fprintf(log, "cuejack mcp: opening the load of relay %s: %v\n", l.id, err)
		return false
	}
	return true
}

func (l *loadLink) Bind(ctx context.Context, originator, cwd string, address, delivery json.RawMessage) error {
	return l.svc.BindLoad(ctx, l.load, originator, cwd, address, delivery)
}

func (l *loadLink) Report(observation json.RawMessage) { l.svc.ReportLoad(l.load, observation) }

// revision names a catalog: a hash of the tools (names, descriptions,
// schemas) and one of the tools with the instructions.
func revision(instructions string, tools []Tool) local.RelayCatalog {
	list, err := json.Marshal(tools)
	if err != nil {
		panic(fmt.Sprintf("mcp: the tool catalog does not encode: %v", err))
	}
	all, _ := json.Marshal(struct {
		Instructions string          `json:"instructions"`
		Tools        json.RawMessage `json:"tools"`
	}{instructions, list})
	hash := func(b []byte) string {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:8])
	}
	return local.RelayCatalog{Catalog: hash(all), Tools: hash(list)}
}

// relayed is one relay connection's server.
type relayed struct {
	server  Server
	catalog local.RelayCatalog
	reports *eras
	log     io.Writer
	// load is the connection's load; nil for none.
	load *loadLink
}

// loadCloseWait bounds the release of a load when its connection ends.
const loadCloseWait = 5 * time.Second

func (r *relayed) Catalog() local.RelayCatalog { return r.catalog }

func (r *relayed) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	defer r.reports.stop()
	if r.load == nil || !r.load.open(ctx, r.log) {
		return Serve(ctx, in, out, r.server)
	}
	err := Serve(ctx, in, out, r.server)
	// The relay ended the connection (its child ended): the session's load
	// ends with it. A daemon that stops releases nothing.
	release := ctx.Err() == nil
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadCloseWait)
	_ = r.load.svc.CloseLoad(closing, r.load.load, release)
	cancel()
	return err
}
