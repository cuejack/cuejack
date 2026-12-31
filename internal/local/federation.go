package local

import (
	"cmp"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/atomicfile"
	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
	ownerrelay "github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/relay/connector"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// startFile records the ledger's start count after each daemon start: the
// start gate.
const startFile = "ledger.start"

func readStartFile(dir string) (int64, error) {
	text, err := os.ReadFile(filepath.Join(dir, startFile))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSuffix(string(text), "\n"), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s is not a start count; it holds %q", filepath.Join(dir, startFile), text)
	}
	return n, nil
}

func writeStartFile(dir string, n int64) error {
	return atomicfile.Write(filepath.Join(dir, startFile), []byte(strconv.FormatInt(n, 10)+"\n"), 0o600)
}

// countStart is the start gate: a ledger that counts fewer starts than the
// start file is an older copy put back, and the daemon refuses to start
// until the owner declares the restore. Otherwise it counts this start in
// the ledger, then in the file.
func countStart(ctx context.Context, store *task.Store, dir string) (task.Identity, error) {
	last, err := readStartFile(dir)
	if err != nil {
		return task.Identity{}, err
	}
	id, err := store.CountStart(ctx, last)
	if errors.Is(err, task.ErrLedgerBehind) {
		return task.Identity{}, fmt.Errorf("%w. It may be a backup put back. Put back the right ledger, or declare the restore with cuejack admin restore --declare; federation then stays in quarantine until cuejack machine release", err)
	}
	if err != nil {
		return task.Identity{}, err
	}
	return id, writeStartFile(dir, id.StartCount)
}

// macKeys gives the daemon's one Mac key, made at the first use: the host
// key of its rooms and the pin in its codes. Federation records it in the
// ledger (get); a recorded key is only ever loaded, so a missing or other key
// is an error, never a new identity.
type macKeys struct {
	store    *task.Store
	dir      string
	mu       sync.Mutex
	key      *ownerrelay.MacKey
	recorded bool
}

// check runs at start, before anything else can make a Mac key: a
// recorded key must be there and be the recorded one.
func (k *macKeys) check(ctx context.Context) error {
	id, err := k.store.Identity(ctx)
	if err != nil || id.KeyFingerprint == "" {
		return err
	}
	_, err = k.get(ctx)
	return err
}

// load gives the key for a use that does not record it (the phones).
func (k *macKeys) load(ctx context.Context) (*ownerrelay.MacKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.loadLocked(ctx)
}

func (k *macKeys) loadLocked(ctx context.Context) (*ownerrelay.MacKey, error) {
	if k.key != nil {
		return k.key, nil
	}
	id, err := k.store.Identity(ctx)
	if err != nil {
		return nil, err
	}
	var key *ownerrelay.MacKey
	if id.KeyFingerprint == "" {
		key, err = ownerrelay.LoadOrCreateMacKey(k.dir)
	} else {
		key, err = ownerrelay.LoadMacKey(k.dir)
	}
	if err != nil {
		return nil, fmt.Errorf("federation: %w (the ledger recorded Mac key %q). Put the key back in %s, or remove every pairing and grant, then pair again", err, id.KeyFingerprint, filepath.Join(k.dir, ownerrelay.MacKeyDir))
	}
	k.key = key
	return key, nil
}

func (k *macKeys) get(ctx context.Context) (*ownerrelay.MacKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	key, err := k.loadLocked(ctx)
	if err != nil || k.recorded {
		return key, err
	}
	if err := k.store.RecordKey(ctx, federation.Fingerprint(key.Public())); err != nil {
		k.key = nil
		return nil, fmt.Errorf("federation: the Mac key in %s: %w (the file holds %s)", filepath.Join(k.dir, ownerrelay.MacKeyDir), err, federation.Fingerprint(key.Public()))
	}
	k.recorded = true
	return key, nil
}

// Bounds of the federation room: the channels one key holds at once, as a
// table's (A keeps one per pairing; a reconnect may overlap its old one).
const (
	fedPerKey = 8
	// fedReceiveWindow is the HTTP/2 receive window of B's server, per
	// connection and per stream: half the channel's inbound bound.
	fedReceiveWindow = 256 << 10
)

// fedListener gives the federation server one carrier per channel of
// the federation room.
type fedListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newFedListener() *fedListener {
	return &fedListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *fedListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *fedListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *fedListener) Addr() net.Addr { return relayAddr{} }

type relayAddr struct{}

func (relayAddr) Network() string { return "relay" }
func (relayAddr) String() string  { return "federation room" }

// fedChannels admits the federation room's channels: any key under fedPerKey
// completes the handshake (the first pair call comes from a key without a
// grant); admission is per request. The direct route (fedDirect) shares its
// count per key.
type fedChannels struct {
	l      *fedListener
	mu     sync.Mutex
	perKey map[string]int
}

func newFedChannels(l *fedListener) *fedChannels {
	return &fedChannels{l: l, perKey: map[string]int{}}
}

func (h *fedChannels) AuthorizeRelay(_ context.Context, key []byte) (func(), error) {
	peer := string(key)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.perKey[peer] >= fedPerKey {
		return nil, ownerrelay.ErrBusy
	}
	h.perKey[peer]++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.perKey[peer]--; h.perKey[peer] == 0 {
			delete(h.perKey, peer)
		}
	}, nil
}

// ServeChannel gives the channel to the federation server as a carrier
// and holds it until the carrier ends.
func (h *fedChannels) ServeChannel(life context.Context, conn *ownerrelay.Conn) {
	c := federation.NewCarrier(conn)
	defer c.Close()
	select {
	case h.l.conns <- c:
	case <-life.Done():
		return
	case <-h.l.done:
		return
	}
	select {
	case <-c.Done():
	case <-life.Done():
	}
}

// fedDirectChannels bounds the federation path's sockets on the direct
// listener, from before the 101 until the socket closed.
const fedDirectChannels = 48

// fedDirect serves the federation path on the direct listener; a key without
// a machine grant pairs in the room.
type fedDirect struct {
	ch   *fedChannels
	room *hostedRoom
	svc  *service.Service
}

func (d fedDirect) Open() bool { return d.room.hosted.Load() }

func (d fedDirect) AuthorizeRelay(ctx context.Context, key []byte) (func(), error) {
	k, err := ecdh.X25519().NewPublicKey(key)
	if err != nil {
		return nil, err
	}
	if err := d.svc.GrantedKey(ctx, federation.Fingerprint(k)); err != nil {
		return nil, err
	}
	return d.ch.AuthorizeRelay(ctx, key)
}

func (d fedDirect) ServeChannel(life context.Context, conn *ownerrelay.Conn) {
	d.ch.ServeChannel(life, conn)
}

// Transport puts an accepted direct socket under the relay socket rules, as
// the room's sockets are. life is the socket's life.
func (d fedDirect) Transport(life context.Context, ws *websocket.Conn) ownerrelay.Transport {
	return connector.NewLive(life, ws)
}

// advertisedRoutes is what this machine's health names as its direct
// addresses: the https names that the running direct listener accepts, read
// from it once at the start, and none when no listener runs. A cut is logged.
func advertisedRoutes(handler http.Handler, listening bool, log io.Writer) []string {
	h, ok := handler.(interface{ HTTPSHosts() []string })
	if !ok || !listening {
		return nil
	}
	routes, cut := federation.Routes(h.HTTPSHosts())
	if cut > 0 && log != nil {
		fmt.Fprintf(log, "cuejack federation: %d direct addresses are advertised to paired machines; %d more owner web hosts are not\n", len(routes), cut)
	}
	return routes
}

func newRuntimeID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "run_" + hex.EncodeToString(b), nil
}

// fedHandler serves the federation API: admission before any handler, on
// every request.
type fedHandler struct {
	svc    *service.Service
	routes *http.ServeMux
	slots  chan struct{}
	// failures are the times of recent pairings with an unknown secret.
	mu       sync.Mutex
	failures []time.Time
}

// pairFailures within pairWindow make further pairings 429 until the
// window passes.
const (
	pairFailures = 10
	pairWindow   = time.Minute
)

type (
	healthKey struct{}
	grantKey  struct{}
)

func newFederationHandler(svc *service.Service) http.Handler {
	h := &fedHandler{svc: svc, routes: http.NewServeMux(), slots: make(chan struct{}, federation.MaxWork)}
	h.routes.HandleFunc("GET "+federation.HealthPath, func(w http.ResponseWriter, r *http.Request) {
		health, _ := r.Context().Value(healthKey{}).(federation.Health)
		out, err := svc.LinkHealth(r.Context(), health)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("GET "+federation.OwnerPath, func(w http.ResponseWriter, r *http.Request) {
		since, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		if err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "since must be a revision number.")
			return
		}
		body, err := svc.LinkOwner(r.Context(), since)
		if errors.Is(err, service.ErrOwnerTooLarge) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": federation.Refusal{Code: string(service.Unavailable),
				Message: federation.OwnerTooLarge}, "reason": federation.OwnerReasonTooLarge})
			return
		}
		if err != nil {
			refuseErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
	h.routes.HandleFunc("GET "+federation.ProvidersPath, func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.LinkProviders(r.Context(), grantOf(r))
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.DelegatePath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.Delegate
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one delegate request.")
			return
		}
		out, err := svc.LinkDelegate(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), in)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.PairBackPath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.PairBack
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one invitation to pair back.")
			return
		}
		out, err := svc.LinkPairBack(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), in)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("GET "+federation.TasksPath, func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.LinkTasks(r.Context(), grantOf(r), strings.Split(r.URL.Query().Get("ids"), ","), r.URL.Query().Get("head") == "true")
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.RequestsPath+"{key}/settle", func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.LinkSettle(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), r.PathValue("key"))
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.NoticesPath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.Pull
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one pull.")
			return
		}
		out, err := svc.LinkNotices(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), in)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.ControlPath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.Control
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one control.")
			return
		}
		out, err := svc.LinkControl(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), in)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.SendPath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.Send
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one message.")
			return
		}
		out, err := svc.LinkSend(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), in)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("GET "+federation.StatusPath, func(w http.ResponseWriter, r *http.Request) {
		wait, err := strconv.Atoi(r.URL.Query().Get("wait"))
		if err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "wait must be a number of seconds.")
			return
		}
		out, err := svc.LinkView(r.Context(), grantOf(r), r.URL.Query().Get("since"), wait)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("GET "+federation.UsagePath, func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		in := service.UsageQuery{Since: v.Get("since"), Until: v.Get("until"), By: v.Get("by"), Zone: v.Get("zone")}
		err := error(nil)
		for name := range v {
			// Every parameter is known: a request with another asks for a
			// shape this machine does not answer.
			if !slices.Contains([]string{"shape", "since", "until", "by", "limit", "zone", "days", "daysSince", "daysUntil", "delegation"}, name) {
				err = service.ErrUsageShape
			}
		}
		if l := v.Get("limit"); l != "" && err == nil {
			if in.Limit, err = strconv.Atoi(l); err != nil || in.Limit < 1 {
				refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "limit must be 1 to 200.")
				return
			}
		}
		// The day series: days=true, with its range.
		switch days := v.Get("days"); {
		case err != nil:
		case days == "true":
			in.Days = &service.UsageSpan{Since: v.Get("daysSince"), Until: v.Get("daysUntil")}
		case days != "" || v.Has("daysSince") || v.Has("daysUntil"):
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "days must be true, and its range needs it.")
			return
		}
		// The delegated work: delegation=true.
		switch d := v.Get("delegation"); {
		case err != nil:
		case d == "true":
			in.Delegation = true
		case d != "" || v.Has("delegation"):
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "delegation must be true.")
			return
		}
		var body []byte
		if err == nil {
			body, err = svc.LinkUsage(r.Context(), grantOf(r), v.Get("shape"), in)
		}
		reason := ""
		switch {
		case errors.Is(err, service.ErrUsageShape):
			reason = federation.UsageReasonShape
		case errors.Is(err, service.ErrUsageTooLarge):
			reason = federation.UsageReasonTooLarge
		case errors.Is(err, service.ErrUsageZone):
			reason = federation.UsageReasonZone
		}
		var e *service.Error
		if reason != "" && errors.As(err, &e) {
			writeJSON(w, statusOf[e.Code], map[string]any{"error": federation.Refusal{Code: string(e.Code), Message: e.Message}, "reason": reason})
			return
		}
		if err != nil {
			refuseErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
	// The readings route: shape is its one parameter.
	h.routes.HandleFunc("GET "+federation.ReadingsPath, func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		var err error
		for name := range v {
			if name != "shape" {
				err = service.ErrReadingsShape
			}
		}
		var body []byte
		if err == nil {
			body, err = svc.LinkReadings(r.Context(), grantOf(r), v.Get("shape"))
		}
		reason := ""
		switch {
		case errors.Is(err, service.ErrReadingsShape):
			reason = federation.UsageReasonShape
		case errors.Is(err, service.ErrReadingsTooLarge):
			reason = federation.UsageReasonTooLarge
		}
		var e *service.Error
		if reason != "" && errors.As(err, &e) {
			writeJSON(w, statusOf[e.Code], map[string]any{"error": federation.Refusal{Code: string(e.Code), Message: e.Message}, "reason": reason})
			return
		}
		if err != nil {
			refuseErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})
	h.routes.HandleFunc("GET "+federation.AgentPath, func(w http.ResponseWriter, r *http.Request) {
		out, err := svc.LinkAgent(r.Context(), grantOf(r), r.URL.Query().Get("handle"))
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.FilesHavePath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.FilesHave
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one list of files.")
			return
		}
		out, err := svc.LinkFilesHave(r.Context(), grantOf(r), in)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("POST "+federation.FilesPushPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		size, err1 := strconv.ParseInt(q.Get("size"), 10, 64)
		offset, err2 := strconv.ParseInt(q.Get("offset"), 10, 64)
		chunk, err3 := io.ReadAll(io.LimitReader(r.Body, files.Chunk+1))
		if err1 != nil || err2 != nil || err3 != nil || len(chunk) > files.Chunk {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "Give sha256, size and offset, and a body of at most 512 KiB.")
			return
		}
		out, err := svc.LinkFilesPush(r.Context(), grantOf(r), federation.FileRef{SHA256: q.Get("sha256"), Size: size}, offset, chunk)
		answer(w, r, out, err)
	})
	h.routes.HandleFunc("GET "+federation.FilesPullPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		offset, err := strconv.ParseInt(q.Get("offset"), 10, 64)
		if err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "offset must be a number of bytes.")
			return
		}
		b, err := svc.LinkFilesPull(r.Context(), grantOf(r), q.Get("task"), q.Get("sha256"), offset)
		if err != nil {
			refuseErr(w, r, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	})
	h.routes.HandleFunc("POST "+federation.AckPath, func(w http.ResponseWriter, r *http.Request) {
		var in federation.Ack
		if err := federation.Decode(r.Body, &in); err != nil {
			refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one ack.")
			return
		}
		out, err := svc.LinkAck(r.Context(), grantOf(r), r.Header.Get(federation.HeaderEpoch), in)
		answer(w, r, out, err)
	})
	return h
}

func grantOf(r *http.Request) service.MachineGrant {
	g, _ := r.Context().Value(grantKey{}).(service.MachineGrant)
	return g
}

// answer writes a route's answer, or its refusal.
func answer(w http.ResponseWriter, r *http.Request, out any, err error) {
	if err != nil {
		refuseErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func refuse(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]federation.Refusal{"error": {Code: code, Message: message}})
}

func refuseErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, service.ErrUnpaired) {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "")
		return
	}
	e := answerError(r, err)
	status, ok := statusOf[e.Code]
	if !ok {
		status = http.StatusInternalServerError
	}
	if errors.Is(err, service.ErrFilesMissing) || errors.Is(err, service.ErrFileGone) {
		// Typed: the sender reads the reason, never the text.
		writeJSON(w, status, map[string]any{"error": federation.Refusal{Code: string(e.Code), Message: e.Message}, "reason": federation.ReasonFilesMissing})
		return
	}
	refuse(w, status, string(e.Code), e.Message)
}

func (h *fedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Every answer names this build's wire version, and a request of another
	// one is refused before anything reads or runs it: the caller's own check
	// then says which side is older.
	w.Header().Set(federation.HeaderAPI, federation.API)
	if v := r.Header.Get(federation.HeaderAPI); v != federation.API {
		refuse(w, http.StatusUpgradeRequired, federation.ReasonVersion, "This machine runs Cuejack wire version "+federation.API+", the request "+cmp.Or(v, "none")+".")
		return
	}
	select {
	case h.slots <- struct{}{}:
		// The slot bounds the work: it is free once the answer starts, before
		// its body can reach the caller, who may send its next call as soon
		// as it decoded this one.
		var once sync.Once
		free := func() { once.Do(func() { <-h.slots }) }
		defer free()
		w = &answerWriter{ResponseWriter: w, start: free}
	default:
		refuse(w, http.StatusServiceUnavailable, string(service.Unavailable), "Too many requests at once.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, federation.MaxBody)
	if _, ok := r.Header["Origin"]; ok {
		refuse(w, http.StatusForbidden, string(service.PermissionDenied), "Browsers are refused.")
		return
	}
	// The key that Noise authenticated, from the channel the request came on.
	presented, _ := r.Context().Value(peerKey{}).(string)
	if presented == "" {
		refuse(w, http.StatusUnauthorized, "unauthenticated", "")
		return
	}
	if r.URL.Path == federation.PairPath {
		h.pair(w, r, presented)
		return
	}
	grant, health, err := h.svc.Admit(r.Context(), service.Admission{Fingerprint: presented,
		Target: r.Header.Get(federation.HeaderTargetMachine), Runtime: r.Header.Get(federation.HeaderTargetRuntime),
		Epoch: r.Header.Get(federation.HeaderEpoch), Source: r.Header.Get(federation.HeaderSourceMachine),
		NeedRuntime: r.URL.Path != federation.HealthPath, Mutation: r.Method != http.MethodGet && r.Method != http.MethodHead})
	if health.MachineID != "" && !errors.Is(err, service.ErrUnpaired) {
		w.Header().Set(federation.HeaderMachine, health.MachineID)
		w.Header().Set(federation.HeaderEpoch, health.Epoch)
	}
	if err != nil {
		refuseErr(w, r, err)
		return
	}
	ctx := context.WithValue(context.WithValue(r.Context(), healthKey{}, health), grantKey{}, grant)
	h.routes.ServeHTTP(w, r.WithContext(ctx))
}

// answerWriter runs start before the answer's status or first byte is
// written: every route writes its answer once, after its work.
type answerWriter struct {
	http.ResponseWriter
	start func()
}

func (w *answerWriter) WriteHeader(status int) {
	w.start()
	w.ResponseWriter.WriteHeader(status)
}

func (w *answerWriter) Write(p []byte) (int, error) {
	w.start()
	return w.ResponseWriter.Write(p)
}

func (w *answerWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// pair is the one route a key without a grant reaches.
func (h *fedHandler) pair(w http.ResponseWriter, r *http.Request, presented string) {
	if r.Method != http.MethodPost {
		refuse(w, http.StatusMethodNotAllowed, string(service.InvalidArgument), "Use POST.")
		return
	}
	if h.limited() {
		refuse(w, http.StatusTooManyRequests, "too_many_requests", "Too many failed pairings. Try again in a minute.")
		return
	}
	var in federation.PairRequest
	if err := federation.Decode(r.Body, &in); err != nil {
		refuse(w, http.StatusBadRequest, string(service.InvalidArgument), "The body must be one pairing request.")
		return
	}
	ans, err := h.svc.Pair(r.Context(), presented, r.Header.Get(federation.HeaderTargetMachine), in)
	switch {
	case errors.Is(err, service.ErrUnpaired):
		h.failed()
		refuseErr(w, r, err)
	case err != nil:
		refuseErr(w, r, err)
	case ans.Reason != "":
		writeJSON(w, http.StatusConflict, map[string]any{"error": federation.Refusal{Code: string(service.Conflict),
			Message: "The pairing was refused: " + ans.Reason + "."}, "reason": ans.Reason})
	default:
		writeJSON(w, http.StatusOK, ans)
	}
}

func (h *fedHandler) limited() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	cut := time.Now().Add(-pairWindow)
	for len(h.failures) > 0 && h.failures[0].Before(cut) {
		h.failures = h.failures[1:]
	}
	return len(h.failures) >= pairFailures
}

func (h *fedHandler) failed() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failures = append(h.failures, time.Now())
}

// peerKey is the request context's key of the fingerprint of the
// channel's authenticated peer key.
type peerKey struct{}

// federationServer serves the federation API as HTTP/2 without TLS on the
// federation room's carriers: no idle or read timeout (the paired machine
// keeps its channel; long polls wait 30 s), a write bound per answer, the
// peer key in each request's context, and errors to the daemon's log.
func federationServer(ctx context.Context, h http.Handler, logTo io.Writer) *http.Server {
	if logTo == nil {
		logTo = io.Discard
	}
	var p http.Protocols
	p.SetUnencryptedHTTP2(true)
	s := &http.Server{Handler: h, Protocols: &p, WriteTimeout: 75 * time.Second, MaxHeaderBytes: 16 * 1024,
		// HTTP/2 flow control keeps what the paired machine may send ahead of
		// B's reading below the room channel's inbound bound (512 KiB), so a
		// slow read under load never ends the channel as overloaded.
		HTTP2: &http.HTTP2Config{MaxReceiveBufferPerConnection: fedReceiveWindow, MaxReceiveBufferPerStream: fedReceiveWindow,
			// The stream limit is named: the paired machine's bound of calls
			// in flight is tied to it.
			MaxConcurrentStreams: federation.MaxStreams},
		ErrorLog:    errorLog(logTo, "cuejack federation: "),
		BaseContext: func(net.Listener) context.Context { return ctx },
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if cr, ok := c.(*federation.Carrier); ok {
				return context.WithValue(ctx, peerKey{}, federation.Fingerprint(cr.PeerKey()))
			}
			return ctx
		}}
	// A stop closes at once the channels that sent no request yet: the paired
	// machine opens one at any time, and Shutdown would wait 5 s before it
	// calls it idle. Requests in flight keep the stop's grace. On a normal
	// stop the daemon's context has already ended the room and its channels;
	// this is the close when a server fails and the daemon stops with its
	// context still live.
	var mu sync.Mutex
	fresh := map[net.Conn]bool{}
	s.ConnState = func(c net.Conn, state http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		if state == http.StateNew {
			fresh[c] = true
		} else {
			delete(fresh, c)
		}
	}
	s.RegisterOnShutdown(func() {
		mu.Lock()
		defer mu.Unlock()
		for c := range fresh {
			c.Close()
		}
	})
	return s
}

// image is a ledger file and its sidecars (task.Sidecars), which are copied,
// moved, retired and checked together.
var image = append([]string{""}, task.Sidecars...)

// Restore puts the ledger backup at backup back as dir's ledger (cuejack admin
// restore), with the daemon stopped: it copies the backup (and a -wal or
// -journal file beside it), declares the restore in the copy (quarantine, a new
// history epoch, the start count raised to the start file's), moves the current
// ledger to <dir>/replaced/<time>/ as evidence, and puts the copy in its place.
func Restore(ctx context.Context, dir, backup string) (task.Identity, error) {
	lock, err := LockState(dir)
	if err != nil {
		return task.Identity{}, fmt.Errorf("stop the daemon first: %w", err)
	}
	defer lock.Close()
	last, err := readStartFile(dir)
	if err != nil {
		return task.Identity{}, err
	}
	ledger := filepath.Join(dir, "tasks.db")
	tmp := filepath.Join(dir, "tasks.db.restore")
	for _, suffix := range image {
		if err := os.Remove(tmp + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return task.Identity{}, err
		}
	}
	// The sidecars come with the copy, so a backup left by a crashed writer
	// opens as its committed state, never torn.
	for _, suffix := range image {
		if _, err := os.Stat(backup + suffix); err == nil || suffix == "" {
			if err := copyFile(backup+suffix, tmp+suffix); err != nil {
				return task.Identity{}, err
			}
		}
	}
	id, err := declare(ctx, tmp, last)
	if err != nil {
		for _, suffix := range image {
			os.Remove(tmp + suffix)
		}
		return task.Identity{}, fmt.Errorf("the backup cannot be used as a ledger: %w", err)
	}
	for _, suffix := range task.Sidecars {
		if _, err := os.Stat(tmp + suffix); err == nil {
			return task.Identity{}, fmt.Errorf("the restored ledger left a %s file; nothing was replaced", suffix)
		}
	}
	aside := filepath.Join(dir, "replaced", time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return task.Identity{}, err
	}
	// The replaced ledger leaves with all its sidecars: a journal left
	// beside the new file would be replayed onto it.
	for _, suffix := range image {
		if err := os.Rename(ledger+suffix, filepath.Join(aside, "tasks.db"+suffix)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return task.Identity{}, err
		}
	}
	if err := atomicfile.SyncDir(aside); err != nil {
		return task.Identity{}, err
	}
	if err := os.Rename(tmp, ledger); err != nil {
		return task.Identity{}, err
	}
	return id, atomicfile.SyncDir(dir)
}

// DeclareRestore declares that dir's ledger was put back by other means
// (cuejack admin restore --declare), with the daemon stopped: quarantine,
// a new history epoch, and the start count raised to the start file's.
func DeclareRestore(ctx context.Context, dir string) (task.Identity, error) {
	lock, err := LockState(dir)
	if err != nil {
		return task.Identity{}, fmt.Errorf("stop the daemon first: %w", err)
	}
	defer lock.Close()
	last, err := readStartFile(dir)
	if err != nil {
		return task.Identity{}, err
	}
	ledger := filepath.Join(dir, "tasks.db")
	if _, err := os.Stat(ledger); err != nil {
		return task.Identity{}, fmt.Errorf("no ledger to declare: %w", err)
	}
	return declare(ctx, ledger, last)
}

func declare(ctx context.Context, path string, floor int64) (task.Identity, error) {
	store, err := task.OpenExisting(path)
	if err != nil {
		return task.Identity{}, err
	}
	id, err := store.DeclareRestored(ctx, floor)
	if cerr := store.Close(); err == nil {
		err = cerr
	}
	return id, err
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
