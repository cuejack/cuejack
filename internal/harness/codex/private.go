package codex

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// privateIdle is how long Cuejack's private app-server of a CODEX_HOME
// stays without a call before it ends.
const privateIdle = 60 * time.Second

// private is Cuejack's own stdio `codex app-server` per CODEX_HOME, for the
// CODEX_HOMEs without a shared app-server: started at its first use, one call
// at a time, ended after privateIdle without one. It reads stored threads and
// queues input; it never loads a thread.
type private struct {
	mu    sync.Mutex
	homes map[string]*privateServer
	// start starts and initializes one server under a CODEX_HOME.
	start func(ctx context.Context, home string) (*Client, error)
	idle  time.Duration
}

// privateServer is one CODEX_HOME's server. turn is a one-slot gate: the
// holder alone uses c (a sequential client) and the fields below.
type privateServer struct {
	turn chan struct{}
	// c is the server's own client; its Close ends the process.
	c *Client
	// gen counts releases; an idle timer ends the server only if no lease
	// came after the release that armed it.
	gen int
}

func newPrivate(codex func() (string, error), environ func() []string) *private {
	p := &private{homes: map[string]*privateServer{}, idle: privateIdle}
	p.start = func(ctx context.Context, home string) (*Client, error) {
		bin, err := codex()
		if err != nil {
			return nil, fmt.Errorf("no codex binary to start an app-server: %v", err)
		}
		env := append(withoutEnv(withoutEnv(environ(), "CODEX_HOME"), "CODEX_SQLITE_HOME"), "CODEX_HOME="+home)
		return stdioServer(ctx, bin, []string{"app-server"}, env, experimental)
	}
	return p
}

// lease gives the CODEX_HOME's server to the caller alone, started if it
// is not running, or fails when ctx ends first. The lease is a client of
// its own over the server's process; its Close gives the server back once.
// A lease whose call failed below JSON-RPC (a lost process, a call cut by
// its context, whose answer may still come) ends the server, so the next
// lease starts a new one; else the idle timer starts again.
func (p *private) lease(ctx context.Context, home string) (*Client, error) {
	p.mu.Lock()
	s := p.homes[home]
	if s == nil {
		s = &privateServer{turn: make(chan struct{}, 1)}
		p.homes[home] = s
	}
	p.mu.Unlock()
	select {
	case s.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.gen++
	if s.c == nil {
		c, err := p.start(ctx, home)
		if err != nil {
			<-s.turn
			return nil, err
		}
		s.c = c
	}
	l := &Client{send: s.c.send, recv: s.c.recv, sequence: s.c.sequence}
	var once sync.Once
	l.closeFn = func() { once.Do(func() { p.release(s, l) }) }
	return l, nil
}

func (p *private) release(s *privateServer, l *Client) {
	s.c.sequence = l.sequence
	if l.broken {
		s.c.Close()
		s.c = nil
	} else {
		gen := s.gen
		time.AfterFunc(p.idle, func() { p.expire(s, gen) })
	}
	<-s.turn
}

// expire ends a server that no lease used since the release of gen.
func (p *private) expire(s *privateServer, gen int) {
	select {
	case s.turn <- struct{}{}:
	default:
		return // in use: its release arms a new timer
	}
	if s.gen == gen && s.c != nil {
		s.c.Close()
		s.c = nil
	}
	<-s.turn
}
