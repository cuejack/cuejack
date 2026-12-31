package local

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// portRetry is how often a port that another program has is tried again.
const portRetry = 5 * time.Second

// savedPort listens at a loopback port of an owner's setting. While another
// program has the port, Accept waits and tries that same port again: the daemon
// serves everything else, and the port comes back by itself. It waits only
// while the setting still names the port (saved).
type savedPort struct {
	addr, what string
	port       int
	log        io.Writer
	retry      time.Duration
	saved      func() bool
	// closing ends a wait in Accept.
	closing context.Context
	close   context.CancelFunc

	mu sync.Mutex
	l  net.Listener // nil while another program has the port
}

// listenLoopback listens for a TCP listener when it is on: the owner's
// port setting, read once at start, or options' addr (tests). It binds a loopback
// address only, never another port than the given one. what names the listener
// in errors and log lines.
func listenLoopback(addr string, port int, what string, options Options, saved func() bool) (*savedPort, error) {
	if addr == "" {
		if port == 0 {
			return nil, nil
		}
		addr = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%s address %q: %w", what, addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("%s address %q is not a loopback IP address", what, addr)
	}
	p := &savedPort{addr: addr, what: what, port: port, saved: saved,
		log: cmp.Or[io.Writer](options.Log, io.Discard), retry: cmp.Or(options.PortRetry, portRetry)}
	p.closing, p.close = context.WithCancel(context.Background())
	switch err := p.listen(); {
	case err == nil:
		p.port = p.l.Addr().(*net.TCPAddr).Port
	case errors.Is(err, syscall.EADDRINUSE):
		fmt.Fprintf(p.log, "cuejack %s: another program has port %d; it is tried again every %s\n", what, port, p.retry)
	default:
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return p, nil
}

// listen takes the port. After Close it takes none.
func (p *savedPort) listen() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing.Err() != nil {
		return net.ErrClosed
	}
	l, err := net.Listen("tcp", p.addr)
	if err == nil {
		p.l = l
	}
	return err
}

func (p *savedPort) listener() net.Listener {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.l
}

func (p *savedPort) Accept() (net.Conn, error) {
	for {
		if l := p.listener(); l != nil {
			return l.Accept()
		}
		select {
		case <-p.closing.Done():
			return nil, net.ErrClosed
		case <-time.After(p.retry):
		}
		if !p.saved() {
			continue
		}
		switch err := p.listen(); {
		case err == nil:
			fmt.Fprintf(p.log, "cuejack %s: port %d is free again and serves\n", p.what, p.port)
		case !errors.Is(err, syscall.EADDRINUSE):
			// The rest of the daemon does not end for one port.
			fmt.Fprintf(p.log, "cuejack %s: %v\n", p.what, err)
		}
	}
}

func (p *savedPort) Close() error {
	p.close()
	if l := p.listener(); l != nil {
		return l.Close()
	}
	return nil
}

func (p *savedPort) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p.port} }
