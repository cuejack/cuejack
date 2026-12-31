// Package route races candidate routes to one peer and remembers which
// direct addresses failed. It knows no ledger, HTTP or WebSocket: a
// candidate is a kind, a host and a dial function. The design follows
// RFC 8305 (staggered attempts, cancel the others at the first success)
// and the phone's race (Channel.swift): the first verified handshake
// takes a claim, and only the claimant confirms.
package route

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

// The numbers of the policy. The phone's race has the same ones
// (RouteTiming in Routes.swift).
const (
	// MaxDirect is the most direct candidates one race tries. With the
	// one relay candidate a race has at most 4 attempts.
	MaxDirect = 3
	// HeadStart is how long the direct attempts go alone before the
	// relay's starts (RFC 8305 section 5 allows 100 ms to 2 s).
	HeadStart = 300 * time.Millisecond
	// RaceTimeout bounds one race, every attempt included.
	RaceTimeout = 10 * time.Second
	// ConnectTimeout bounds a direct attempt's connect and upgrade.
	ConnectTimeout = 4 * time.Second
	// NoiseTimeout bounds a direct attempt's Noise handshake.
	NoiseTimeout = 4 * time.Second
)

// A Kind is the kind of a route.
type Kind int

const (
	KindDirect Kind = iota + 1
	KindRelay
)

func (k Kind) String() string {
	switch k {
	case KindDirect:
		return "direct"
	case KindRelay:
		return "relay"
	}
	return "unknown"
}

// A Candidate is one route a race can try.
//
// Dial makes the channel. It must call confirm once, after it verified
// the peer and before it tells the peer that the channel is in use
// (the confirm gate of relay.ClientConfig). False means another attempt
// has the claim: Dial closes its connection and returns an error. Dial
// returns when ctx ends; Race waits for it and has no other bound for a
// Dial that does not. A panic in Dial is that candidate's failure.
//
// The channel's Close is the race's way to drop a channel it does not
// install, and Result.End's way to close the installed one. It must
// return in bounded time, and be safe to call twice, after the channel
// ended and from any goroutine.
type Candidate[T io.Closer] struct {
	Kind Kind
	// Host names the route in the log. For a direct candidate it is also
	// the address that the memory keys on.
	Host string
	// Via, when set, says how this candidate connects, for the log only (a
	// direct address's dial IP). The race copies it to the candidate's
	// Attempt; it is not part of the route's identity.
	Via  string
	Dial func(ctx context.Context, confirm func() bool) (T, error)
}

// Phased makes a direct candidate's Dial of its two steps, each with its
// own bound: connect (the connect and upgrade, ConnectTimeout) and noise
// (the handshake, NoiseTimeout). noise owns the connection: it closes it on
// an error. When noise panics, Phased closes the connection.
func Phased[X io.Closer, T io.Closer](connect func(context.Context) (X, error),
	noise func(context.Context, X, func() bool) (T, error)) func(context.Context, func() bool) (T, error) {
	return func(ctx context.Context, confirm func() bool) (T, error) {
		cctx, cancel := context.WithTimeout(ctx, ConnectTimeout)
		x, err := connect(cctx)
		cancel()
		if err != nil {
			var zero T
			return zero, err
		}
		nctx, cancel := context.WithTimeout(ctx, NoiseTimeout)
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				x.Close()
				panic(p)
			}
		}()
		return noise(nctx, x, confirm)
	}
}

// A Policy is what a race needs beside its candidates.
type Policy struct {
	// Memory holds, for Peer, the cooldowns, the generation of its races
	// and the record of its installed channel. Nil is a memory of this race alone:
	// nothing is known before it and nothing links it to a later race.
	Memory *Memory
	// Peer names the peer in Memory.
	Peer string
	// Logf gets the line about a panic in a Dial. Nil is log.Printf.
	Logf func(format string, args ...any)
}

// An Outcome is how one attempt ended.
type Outcome int

const (
	// NotStarted: the race ended before this candidate's turn.
	NotStarted Outcome = iota
	// Won: this attempt has the claim and its channel is installed.
	Won
	// Failed: an error, a panic or a timeout (the attempt's own timer or
	// the race's bound) that a win, the caller or a newer race did not
	// cause.
	Failed
	// Lost: the handshake verified, but the claim was not given.
	Lost
	// Cancelled: ended by the win of another attempt, by the caller or by
	// a newer race; or the claimant, when the race ended before its
	// channel could be installed.
	Cancelled
)

func (o Outcome) String() string {
	switch o {
	case NotStarted:
		return "not started"
	case Won:
		return "won"
	case Failed:
		return "failed"
	case Lost:
		return "lost"
	case Cancelled:
		return "cancelled"
	}
	return "unknown"
}

// An Attempt is the record of one candidate in a race.
type Attempt struct {
	Kind Kind
	Host string
	// Via is the Via of the candidate that ran.
	Via     string
	Outcome Outcome
	// Cooled: the address was in cooldown when the race began.
	Cooled bool
	// Claimed: this attempt took the race's claim. A claimant that is not
	// Won means the race started nothing after it.
	Claimed bool
	// RTT is the time from the attempt's start to its verified
	// handshake; zero when it did not verify.
	RTT time.Duration
	Err error
}

// A Result is the end of a race. Channel is set only with a nil error.
type Result[T io.Closer] struct {
	Channel T
	Kind    Kind
	Host    string
	// Attempts has one entry per candidate the race took: the direct
	// ones in their order, then the relay.
	Attempts []Attempt

	mem  *Memory
	peer string
	in   *installed
}

// An EndCause is why the owner ends a channel that a race handed over. It
// is typed data from the owner's End to the settle: the memory never reads
// it from an error's text.
type EndCause int

const (
	// EndChosen: one side chose to end the channel: the owner's idle
	// close, its local close or shutdown, a channel it no longer wants,
	// a change of mode, or the peer's orderly close. It says nothing
	// about the route, so a young channel that ends so is neutral.
	EndChosen EndCause = iota + 1
	// EndBroken: the route ended the channel: a read or write failure,
	// the silence of the liveness rule, the peer's abnormal close. A
	// young channel that ends so is a failure of its address.
	EndBroken
)

func (c EndCause) String() string {
	switch c {
	case EndChosen:
		return "chosen"
	case EndBroken:
		return "broken"
	}
	return "unknown"
}

// End ends the won channel for cause: it settles it in the memory, if
// the peer's next race did not yet, and closes it. Only the owner closes
// a channel that a race handed over, with End or by itself; the owner
// calls End for every such channel, also for one that ended by itself
// and for one it no longer wants. A repeated call changes nothing. It
// returns what the memory did with the record: by this call, or before
// it by the peer's next race (Settled.AtRace) or an earlier End.
func (r Result[T]) End(cause EndCause) Settled {
	if r.in == nil {
		return Settled{}
	}
	s := r.mem.ended(r.peer, r.in, cause)
	r.Channel.Close()
	return s
}

var (
	// ErrNoCandidate: the race got no direct and no relay candidate.
	ErrNoCandidate = errors.New("route: no candidate")
	// ErrTimeout: no attempt had a channel when the race's bound ended.
	ErrTimeout = fmt.Errorf("route: no route connected in %s", RaceTimeout)
	// ErrSuperseded: a newer race for the same peer began.
	ErrSuperseded = errors.New("route: a newer race began")
	// ErrNoClaim: a candidate returned a channel without the claim. The
	// channel was closed.
	ErrNoClaim = errors.New("route: a candidate returned a channel without the claim")
	// ErrPanic: a candidate's Dial panicked.
	ErrPanic = errors.New("route: the dial panicked")
)

type stopCause int

const (
	running stopCause = iota
	stopCaller
	stopTimeout
	stopSuperseded
)

type attempt[T io.Closer] struct {
	cand    Candidate[T]
	cooled  bool
	started bool
	// returned: Dial returned and finish recorded it.
	returned bool
	// joined: the attempt's goroutine ended, its cleanup included.
	joined bool
	// asked: the attempt called confirm, so its handshake verified.
	asked   bool
	begin   time.Time
	rtt     time.Duration
	cancel  context.CancelFunc
	outcome Outcome
	// val is the claimant's channel, held until the race's last step.
	val  T
	held bool
	err  error
}

// A race is the state of one Race call. mu guards all of it; an attempt
// sees a cancel only after the cause is written here, so the cause of
// its error is never a guess.
type race[T io.Closer] struct {
	base   context.Context
	mem    *Memory
	peer   string
	ticket ticket
	logf   func(string, ...any)

	mu       sync.Mutex
	attempts []*attempt[T]
	direct   []*attempt[T]
	relay    *attempt[T]
	winner   *attempt[T]
	stop     stopCause
	headOver bool
	events   chan struct{}
}

// Race tries the candidates and returns the one channel of the attempt that
// took the claim. It takes the first relay candidate and at most MaxDirect
// direct candidates: the first that are not in cooldown, then cooled ones
// while places are left.
//
// A race is its owner asking for the channel that the peer's new requests
// use: Race first retires the record of the channel that the peer's last
// race installed, if Result.End did not, and settles it. It does not close
// that channel: its owner may still drain it. Then it runs the attempts. It
// returns after every attempt it started returned and every channel it does
// not hand over is closed. A channel leaves Race only by its last step
// (install).
func Race[T io.Closer](ctx context.Context, cands []Candidate[T], p Policy) (Result[T], error) {
	began := time.Now()
	r := &race[T]{base: context.WithoutCancel(ctx), mem: p.Memory, peer: p.Peer, logf: p.Logf}
	if r.mem == nil {
		r.mem = NewMemory()
	}
	if r.logf == nil {
		r.logf = log.Printf
	}
	// Every direct candidate, a repeated host once, and the first relay.
	var all []Candidate[T]
	var hosts []string
	var relay *Candidate[T]
	seen := map[string]bool{}
	for _, c := range cands {
		switch {
		case c.Kind == KindDirect && !seen[c.Host]:
			seen[c.Host] = true
			hosts = append(hosts, c.Host)
			all = append(all, c)
		case c.Kind == KindRelay && relay == nil:
			relay = &c
		}
	}
	if len(all) == 0 && relay == nil {
		return Result[T]{}, ErrNoCandidate
	}
	var cooled map[string]bool
	r.ticket, cooled = r.mem.begin(r.peer, hosts)
	// The pick: the first MaxDirect addresses that are not in
	// cooldown, in the owner's order, so a cooled address never takes
	// the place of one that can start at once; then cooled ones, while
	// places are left.
	picked := map[string]bool{}
	for _, want := range []bool{false, true} {
		for _, c := range all {
			if cooled[c.Host] == want && len(picked) < MaxDirect {
				picked[c.Host] = true
			}
		}
	}
	for _, c := range all {
		if picked[c.Host] {
			a := &attempt[T]{cand: c, cooled: cooled[c.Host]}
			r.direct = append(r.direct, a)
			r.attempts = append(r.attempts, a)
		}
	}
	if relay != nil {
		r.relay = &attempt[T]{cand: *relay}
		r.attempts = append(r.attempts, r.relay)
	}
	// Each attempt sends two events: Dial returned, and joined.
	r.events = make(chan struct{}, 2*len(r.attempts))

	total := time.NewTimer(RaceTimeout)
	defer total.Stop()
	head := time.NewTimer(HeadStart)
	defer head.Stop()
	callerDone := ctx.Done()
	for r.advance() {
		select {
		case <-r.events:
		case <-head.C:
			r.mu.Lock()
			r.headOver = true
			r.mu.Unlock()
		case <-total.C:
			r.halt(stopTimeout)
		case <-callerDone:
			callerDone = nil
			r.halt(stopCaller)
		}
	}
	return r.install(ctx, began)
}

// advance starts every attempt whose turn has come and reports whether
// an attempt's goroutine still runs.
func (r *race[T]) advance() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stop == running && r.winner == nil {
		ready := false
		for _, a := range r.direct {
			if a.cooled {
				continue
			}
			if !a.started {
				r.start(a)
			}
			ready = ready || !a.returned
		}
		// The relay waits for the head start only while a direct attempt
		// that is not in cooldown still runs.
		if r.relay != nil && !r.relay.started && (r.headOver || !ready) {
			r.start(r.relay)
		}
		// A cooled address is tried only when the relay failed or there
		// is none (a relay that returned here did not win).
		if r.relay == nil || r.relay.returned {
			for _, a := range r.direct {
				if !a.started {
					r.start(a)
				}
			}
		}
	}
	for _, a := range r.attempts {
		if a.started && !a.joined {
			return true
		}
	}
	return false
}

// start runs a's Dial. The caller holds mu. The goroutine is joined only
// after the channel it must drop is closed.
func (r *race[T]) start(a *attempt[T]) {
	ctx, cancel := context.WithCancel(r.base)
	a.started, a.begin, a.cancel = true, time.Now(), cancel
	go func() {
		v, err := r.dial(ctx, a)
		drop := r.finish(a, v, err)
		r.events <- struct{}{}
		if drop {
			v.Close()
		}
		cancel()
		r.mu.Lock()
		a.joined = true
		r.mu.Unlock()
		r.events <- struct{}{}
	}()
}

// dial calls a's Dial. A dialer reads bytes from whatever host is at an
// address, so its panic is that candidate's failure, not the process's.
func (r *race[T]) dial(ctx context.Context, a *attempt[T]) (v T, err error) {
	defer func() {
		if p := recover(); p != nil {
			var zero T
			what := cut(panicText(p), 256)
			v, err = zero, fmt.Errorf("%w: %s", ErrPanic, what)
			r.logf("route: PANIC in the dial of %s %s: %s\n%s", a.cand.Kind, a.cand.Host, what, cut(string(debug.Stack()), 4096))
		}
	}()
	return a.cand.Dial(ctx, func() bool { return r.confirm(a) })
}

// panicText is what the error and the log show of a dial's panic value. The
// runtime builds a runtime.Error's text from types and numbers only; any
// other value can hold bytes the dial read or a key it holds, so only its
// type is shown. The stack gives the line that panicked: Go prints argument
// words there, never what they point to.
func panicText(p any) string {
	if e, ok := p.(runtime.Error); ok {
		return e.Error()
	}
	return fmt.Sprintf("a value of type %T", p)
}

// cut bounds a string of a log line.
func cut(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// confirm is the claim: the first verified handshake of a
// race that still runs gets it. The check of the generation here only
// keeps a race that is already superseded from confirming at the peer;
// what decides the install is the last step.
func (r *race[T]) confirm(a *attempt[T]) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.returned {
		return false
	}
	if r.winner == a {
		return r.stop == running
	}
	if !a.asked {
		a.asked, a.rtt = true, time.Since(a.begin)
	}
	if r.winner != nil || r.stop != running {
		return false
	}
	if !r.mem.current(r.peer, r.ticket) {
		r.haltLocked(stopSuperseded)
		return false
	}
	r.winner = a
	for _, other := range r.attempts {
		if other != a && other.started {
			other.cancel()
		}
	}
	return true
}

func (r *race[T]) halt(cause stopCause) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.haltLocked(cause)
}

// haltLocked ends the race: every attempt is cancelled, the claimant
// too, and the last step installs nothing.
func (r *race[T]) haltLocked(cause stopCause) {
	if r.stop != running {
		return
	}
	r.stop = cause
	for _, a := range r.attempts {
		if a.started {
			a.cancel()
		}
	}
}

// finish records how a's Dial ended. The claimant's channel is held for
// the last step. True: the attempt drops v, a channel without the claim.
func (r *race[T]) finish(a *attempt[T], v T, err error) (drop bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a.returned = true
	switch {
	case err == nil && r.winner == a:
		a.val, a.held = v, true
		return false
	case err == nil:
		a.outcome, a.err = Failed, ErrNoClaim
		return true
	}
	a.err = err
	switch {
	case r.winner != a && a.asked:
		a.outcome = Lost
	case r.winner != nil && r.winner != a:
		a.outcome = Cancelled
	case r.stop == stopCaller || r.stop == stopSuperseded:
		a.outcome = Cancelled
	default:
		// Its own error, panic or timer, the race's bound, or the
		// claimant failed after the claim.
		a.outcome = Failed
	}
	return false
}

// install is the race's last step and the only way a channel leaves it.
// Every attempt's goroutine has ended. In one step it asks: did the caller
// or the race's bound stop the race, and is it still the peer's newest? If
// it may, it writes the race's failures and installs the claimant's channel
// as the peer's one channel; the memory does both under one lock. If not,
// it closes the claimant's channel and returns the stop's error.
func (r *race[T]) install(ctx context.Context, began time.Time) (Result[T], error) {
	var drop io.Closer
	defer func() {
		if drop != nil {
			drop.Close()
		}
	}()
	r.mu.Lock()
	defer r.mu.Unlock() // runs before the Close above
	// A stop that came after the loop's last look counts too.
	switch {
	case r.stop != running:
	case ctx.Err() != nil:
		r.stop = stopCaller
	case time.Since(began) >= RaceTimeout:
		r.stop = stopTimeout
	}
	var failed []string
	for _, a := range r.attempts {
		if a.outcome == Failed && a.cand.Kind == KindDirect {
			failed = append(failed, a.cand.Host)
		}
	}
	var res Result[T]
	var in *installed
	w := r.winner
	if w != nil && w.held && r.stop == running {
		in = &installed{kind: w.cand.Kind, host: w.cand.Host}
	}
	switch {
	case !r.mem.commit(r.peer, r.ticket, failed, in):
		if r.stop == running {
			r.stop = stopSuperseded
		}
	case in != nil:
		w.outcome = Won
		res.Channel, res.Kind, res.Host = w.val, w.cand.Kind, w.cand.Host
		res.mem, res.peer, res.in = r.mem, r.peer, in
	}
	if w != nil && w.held && w.outcome != Won {
		w.outcome = Cancelled
		drop = w.val
	}
	var errs []error
	for _, a := range r.attempts {
		res.Attempts = append(res.Attempts, Attempt{Kind: a.cand.Kind, Host: a.cand.Host, Via: a.cand.Via, Outcome: a.outcome,
			Cooled: a.cooled, Claimed: a == w, RTT: a.rtt, Err: a.err})
		if a.outcome == Failed {
			errs = append(errs, fmt.Errorf("%s %s: %w", a.cand.Kind, a.cand.Host, a.err))
		}
	}
	switch {
	case res.in != nil:
		return res, nil
	case r.stop == stopCaller:
		return res, context.Cause(ctx)
	case r.stop == stopSuperseded:
		return res, ErrSuperseded
	case r.stop == stopTimeout:
		return res, ErrTimeout
	}
	return res, fmt.Errorf("route: no route connected: %w", errors.Join(errs...))
}
