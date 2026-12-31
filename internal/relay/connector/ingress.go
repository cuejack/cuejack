package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/relay"
)

const (
	// maxIngressRequests bounds the requests the Mac serves at once on
	// its ingress socket; the relay admits no more, so one
	// more is the relay's fault and is reset.
	maxIngressRequests = 32
	// maxIngressBody bounds one request body, as the relay does.
	maxIngressBody = 1 << 20
)

// Ingress is the Mac's ingress socket: one outbound socket
// to the relay that carries public HTTPS requests under /o/{id}/ to
// Handler, and their answers back. It carries no device channel.
type Ingress struct {
	// URL is the relay's base URL.
	URL string
	// Key is the Mac key: the secret that opens the ingress is a room's
	// secret of its own label.
	Key *relay.MacKey
	// Handler serves each request. The request's Host is the client's,
	// its URL the path under the prefix; its context ends when the client
	// leaves, the relay's timeout passes or the socket ends.
	Handler http.Handler
	Log     io.Writer
}

// ingressLabel is the ingress secret's label. A change moves every Mac's
// public URL.
const ingressLabel = "cuejack-relay-ingress/v1\x00"

// IngressID is the id of key's ingress, the {id} of its public URL.
func IngressID(key *relay.MacKey) string { return RoomID(RoomSecret(key, ingressLabel)) }

// RunIngress keeps the ingress socket open until ctx ends, as KeepRoom
// keeps a room's.
func RunIngress(ctx context.Context, in Ingress) {
	log := in.Log
	if log == nil {
		log = io.Discard
	}
	KeepRoom(ctx, Host{
		Name:  "ingress",
		URL:   func(context.Context) (string, error) { return in.URL, nil },
		Key:   func() (*relay.MacKey, error) { return in.Key, nil },
		Label: ingressLabel,
		Room:  Room{ingress: in.Handler, Log: log},
		Logf:  func(format string, args ...any) { fmt.Fprintf(log, format+"\n", args...) },
	})
}

// exchanges are an ingress socket's requests in flight, by request id.
// The demux only offers frames: it never waits on a request.
type exchanges struct {
	s  *socket
	h  http.Handler
	mu sync.Mutex
	m  map[[relay.ChannelIDSize]byte]*exchange
}

// exchange is one request: its head and body until the relay's end,
// then the handler's run.
type exchange struct {
	id      [relay.ChannelIDSize]byte
	head    relay.RequestHead
	body    []byte
	started bool
	ctx     context.Context
	cancel  context.CancelFunc
}

// offer takes one ingress frame from the relay. A frame out of order,
// a request past the bounds, or a malformed head resets that request;
// a frame of no request is dropped.
func (x *exchanges) offer(id [relay.ChannelIDSize]byte, frame []byte) {
	_, op, payload, ok := relay.ParseHTTP(frame)
	x.mu.Lock()
	defer x.mu.Unlock()
	e := x.m[id]
	if !ok {
		if e != nil {
			x.resetLocked(e)
		}
		return
	}
	switch op {
	case relay.HTTPHead:
		if e != nil {
			x.resetLocked(e)
			return
		}
		var head relay.RequestHead
		if len(x.m) >= maxIngressRequests || json.Unmarshal(payload, &head) != nil || !validHead(head) {
			x.s.control(relay.HTTPFrame(id, relay.HTTPReset, nil))
			return
		}
		ctx, cancel := context.WithCancel(x.s.ctx)
		x.m[id] = &exchange{id: id, head: head, ctx: ctx, cancel: cancel}
	case relay.HTTPBody:
		if e == nil || e.started {
			return
		}
		if len(e.body)+len(payload) > maxIngressBody {
			x.resetLocked(e)
			return
		}
		e.body = append(e.body, payload...)
	case relay.HTTPEnd:
		if e == nil || e.started {
			return
		}
		e.started = true
		x.s.wg.Add(1)
		go func() {
			defer x.s.wg.Done()
			x.serve(e)
		}()
	case relay.HTTPReset:
		if e != nil {
			// The client left: the handler's context ends, and nothing
			// more is sent for the request.
			e.cancel()
			delete(x.m, id)
		}
		// The Mac's reset answers the relay's: the relay holds the
		// request's slot until it comes.
		x.s.control(relay.HTTPFrame(id, relay.HTTPReset, nil))
	}
}

// resetLocked abandons e and tells the relay.
func (x *exchanges) resetLocked(e *exchange) {
	e.cancel()
	delete(x.m, e.id)
	x.s.control(relay.HTTPFrame(e.id, relay.HTTPReset, nil))
}

var token = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func validHead(h relay.RequestHead) bool {
	if !token.MatchString(h.Method) || !strings.HasPrefix(h.Path, "/") || strings.HasPrefix(h.Path, "//") {
		return false
	}
	for _, f := range h.Header {
		if !token.MatchString(f[0]) || strings.ContainsAny(f[1], "\r\n\x00") {
			return false
		}
	}
	return true
}

// serve runs the handler for e and sends its answer: head, body, end;
// or reset when the handler fails before it ends.
func (x *exchanges) serve(e *exchange) {
	w := &ingressWriter{x: x, e: e, header: http.Header{}}
	defer func() {
		failed := recover() != nil
		x.mu.Lock()
		live := x.m[e.id] == e
		if live {
			delete(x.m, e.id)
		}
		x.mu.Unlock()
		if live && e.ctx.Err() == nil {
			if failed || w.err != nil {
				x.s.control(relay.HTTPFrame(e.id, relay.HTTPReset, nil))
			} else if w.writeHead(http.StatusOK) == nil {
				_ = w.send(relay.HTTPFrame(e.id, relay.HTTPEnd, nil))
			}
		}
		e.cancel()
	}()
	r, err := http.NewRequestWithContext(e.ctx, e.head.Method, e.head.Path, bytes.NewReader(e.body))
	if err != nil {
		w.err = err
		return
	}
	r.RequestURI = e.head.Path
	r.Host = e.head.Host
	for _, f := range e.head.Header {
		r.Header.Add(f[0], f[1])
	}
	r.ContentLength = int64(len(e.body))
	r.RemoteAddr = "relay"
	x.h.ServeHTTP(w, r)
}

// ingressWriter sends a handler's answer as ingress frames; each Write
// goes out at once (an SSE stream needs no Flush), waiting for the
// writer's room until the write deadline, when one is set
// (SetWriteDeadline, as http.ResponseController sets it).
type ingressWriter struct {
	x        *exchanges
	e        *exchange
	header   http.Header
	wrote    bool
	err      error
	deadline time.Time
}

// SetWriteDeadline bounds the writes that follow: a frame that finds no
// room by t fails the answer (os.ErrDeadlineExceeded), which is then
// reset; the zero time sets no bound.
func (w *ingressWriter) SetWriteDeadline(t time.Time) error {
	w.deadline = t
	return nil
}

func (w *ingressWriter) Header() http.Header { return w.header }

func (w *ingressWriter) WriteHeader(status int) { _ = w.writeHead(status) }

func (w *ingressWriter) writeHead(status int) error {
	if w.wrote || w.err != nil {
		return w.err
	}
	w.wrote = true
	if status < 200 || status > 599 {
		w.err = fmt.Errorf("ingress: status %d is not sent", status)
		return w.err
	}
	head := relay.ResponseHead{Status: status, Header: []relay.Field{}}
	for _, name := range slices.Sorted(maps.Keys(w.header)) {
		for _, v := range w.header[name] {
			head.Header = append(head.Header, relay.Field{strings.ToLower(name), v})
		}
	}
	f, err := relay.HeadFrame(w.e.id, head)
	if err != nil {
		w.err = err
		return err
	}
	return w.send(f)
}

func (w *ingressWriter) Write(p []byte) (int, error) {
	if err := w.writeHead(http.StatusOK); err != nil {
		return 0, err
	}
	n := 0
	for len(p) > 0 {
		c := p[:min(len(p), relay.MaxHTTPChunk)]
		if err := w.send(relay.HTTPFrame(w.e.id, relay.HTTPBody, c)); err != nil {
			return n, err
		}
		n += len(c)
		p = p[len(c):]
	}
	return n, nil
}

// Flush is a no-op: every Write is sent at once.
func (w *ingressWriter) Flush() {}

// send queues a frame on the socket, waiting for room until the request
// or the socket ends.
func (w *ingressWriter) send(f []byte) error {
	if w.err != nil {
		return w.err
	}
	var expired <-chan time.Time
	if !w.deadline.IsZero() {
		t := time.NewTimer(time.Until(w.deadline))
		defer t.Stop()
		expired = t.C
	}
	select {
	case w.x.s.out <- f:
		return nil
	case <-w.e.ctx.Done():
		w.err = w.e.ctx.Err()
		return w.err
	case <-expired:
		w.err = os.ErrDeadlineExceeded
		return w.err
	}
}
