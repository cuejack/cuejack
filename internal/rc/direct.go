package rc

import (
	"context"
	"crypto/ecdh"
	"encoding/hex"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"github.com/cuejack/cuejack/internal/relay"
)

// ChannelPath is the direct route's native channel.
const ChannelPath = "/v1/channel"

// ChannelBudget bounds the sockets of the native channel on the direct
// route.
const ChannelBudget = 8

// channelRoute is one path of the direct listener: its Noise
// prologue label, its budget of sockets and its handler.
type channelRoute struct {
	label  string
	budget chan struct{}
	h      relay.Handler
}

// Opener is a route handler that serves only at times: while Open is
// false its path answers 404, as an unknown one does.
type Opener interface{ Open() bool }

// Transporter is a route handler that gives each accepted socket its
// transport: life is the socket's life, and its end closes the socket. A
// transport with a Wait method is waited for after its Close, before the
// handler's release runs. A handler without it gets one binary message
// per frame and no liveness (the native channel has its own).
type Transporter interface {
	Transport(life context.Context, ws *websocket.Conn) relay.Transport
}

// SetChannelRoute serves path on the direct listener with one upgrade
// function: a WebSocket of relay frames whose Noise handshake uses label
// and whose channels h serves; at most budget sockets at once. Call it
// before serving.
func (s *Server) SetChannelRoute(path, label string, budget int, h relay.Handler) {
	s.routes[path] = &channelRoute{label: label, budget: make(chan struct{}, budget), h: h}
}

// directChannel is the native channel's handler on the direct route.
type directChannel struct{ s *Server }

// AuthorizeRelay admits the common key policy while a channel of the key
// could register; it reserves nothing.
func (d directChannel) AuthorizeRelay(ctx context.Context, key []byte) (func(), error) {
	if err := d.s.authorizeRelay(ctx, key); err != nil {
		return nil, err
	}
	if !d.s.channelRoom(hex.EncodeToString(key)) {
		return nil, relay.ErrBusy
	}
	return nil, nil
}

func (d directChannel) ServeChannel(life context.Context, conn *relay.Conn) {
	d.s.loggedChannel(life, conn, "direct")
}

// channelUpgrade serves a path of the direct route: a WebSocket that
// carries the relay's frames, with the Noise IK handshake inside. The
// Host check already ran. Until the upgrade succeeds the request keeps
// the listener's read and write deadlines, so a refused or incomplete
// upgrade ends as any request does.
func (s *Server) channelUpgrade(w http.ResponseWriter, r *http.Request, origin string, rt *channelRoute) {
	if o := r.Header.Get("Origin"); o != "" && o != origin {
		reply(w, http.StatusForbidden, "This origin is not accepted.")
		return
	}
	select {
	case rt.budget <- struct{}{}:
	default:
		reply(w, http.StatusServiceUnavailable, "Too many channels at once. Try again.")
		return
	}
	var once sync.Once
	free := func() { once.Do(func() { <-rt.budget }) }
	defer free()
	// The Host and Origin checks above are this route's; the library's
	// own same-origin check would refuse a proxy's Host.
	ws, err := websocket.Accept(upgradeWriter{w, free}, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return // Accept answered the request
	}
	ws.SetReadLimit(relay.MaxFrame)
	ctx := r.Context()
	var t relay.Transport = wsTransport{ws}
	if tr, ok := rt.h.(Transporter); ok {
		t = tr.Transport(ctx, ws)
	}
	var release func()
	// The transport ends completely before the reservation and the
	// path's count are free: the handshake and the handler returned,
	// then the socket closed and the transport's own work ended.
	defer func() {
		t.Close()
		if w, ok := t.(interface{ Wait() }); ok {
			w.Wait()
		}
		ws.CloseNow()
		if release != nil {
			release()
		}
	}()
	conn, err := relay.Accept(ctx, t, relay.MacConfig{Key: s.macKey, Protocol: rt.label,
		Authorize: func(k *ecdh.PublicKey) error {
			rel, err := rt.h.AuthorizeRelay(ctx, k.Bytes())
			if err != nil {
				return err // an error reserved nothing
			}
			release = rel
			return nil
		}})
	if err != nil {
		return // Accept closed the socket
	}
	rt.h.ServeChannel(ctx, conn)
}

// upgradeWriter frees the upgrade's count once, before a refusal's
// status or body is written (a refusal's body can carry request headers,
// so it need not stay in the server's buffer); the 101 keeps it. The
// hijack goes through Unwrap; net/http clears the hijacked connection's
// deadlines, and only its.
type upgradeWriter struct {
	http.ResponseWriter
	free func()
}

func (u upgradeWriter) WriteHeader(status int) {
	if status != http.StatusSwitchingProtocols {
		u.free()
	}
	u.ResponseWriter.WriteHeader(status)
}

func (u upgradeWriter) Write(p []byte) (int, error) {
	u.free()
	return u.ResponseWriter.Write(p)
}

func (u upgradeWriter) Unwrap() http.ResponseWriter { return u.ResponseWriter }

// wsTransport is a relay.Transport over a WebSocket: one binary message
// per frame.
type wsTransport struct{ c *websocket.Conn }

func (t wsTransport) Send(ctx context.Context, frame []byte) error {
	return t.c.Write(ctx, websocket.MessageBinary, frame)
}

func (t wsTransport) Recv(ctx context.Context) ([]byte, error) {
	typ, b, err := t.c.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageBinary {
		return nil, relay.ErrMalformed
	}
	return b, nil
}

func (t wsTransport) Close() error { return t.c.CloseNow() }
