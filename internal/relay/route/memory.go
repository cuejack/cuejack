package route

import (
	"fmt"
	"sync"
	"time"
)

// The numbers of the memory.
const (
	// Dwell is how long a won channel must live to count as a success.
	Dwell = 60 * time.Second
	// Cooldown is the cooldown after the first failure; each failure
	// after it doubles it, up to MaxCooldown.
	Cooldown    = 5 * time.Minute
	MaxCooldown = 30 * time.Minute
	// MaxUpgradeWait bounds the upgrade backoff.
	MaxUpgradeWait = 60 * time.Minute

	// maxAddresses bounds the addresses the memory keeps for one peer.
	maxAddresses = 32
)

// A Memory holds per peer: the generation of its races and the record of
// its one installed channel, and per direct address the failure streak
// and the cooldown's end. It holds no channel: a channel that a race
// handed over is its owner's to close. It lives in memory only.
// One Memory serves every peer of one owner; a peer's name is the
// owner's (a pairing id).
type Memory struct {
	mu    sync.Mutex
	epoch uint64
	seq   uint64
	peers map[string]*peer
	// now is the clock of the cooldowns and the dwell.
	now func() time.Time
}

type peer struct {
	// gen is the ticket of the peer's newest race.
	gen   uint64
	addrs map[string]*entry
	// live is the record of the channel that the peer's last race
	// installed: the one the owner uses for new requests. Its owner's End
	// or the peer's next race retires it.
	live *installed
	// tried is when each direct host was last a candidate of a race (run or
	// not), or was found worth a try. At most maxAddresses; the oldest
	// leaves first. A Reset clears it.
	tried map[string]time.Time
	// The upgrade backoff. asked: Upgrade said true and no
	// race installed a channel since. relayWins counts the upgrades in a
	// row that a relay won again; hosts is the set that Upgrade was last
	// asked about.
	asked     bool
	relayWins int
	hosts     map[string]bool
}

type entry struct {
	streak int
	until  time.Time
}

// A ticket names the memory's epoch and the peer's generation that a
// race read at its start.
type ticket struct{ epoch, gen uint64 }

// An installed is the record of one channel a race handed to its owner.
type installed struct {
	kind  Kind
	host  string
	at    time.Time
	epoch uint64
	// settled is what the memory did with it, once it was settled.
	settled *Settled
}

// A Settled is what the memory did with a channel's record, for the
// owner's log line.
type Settled struct {
	Outcome SettleOutcome
	// Cause is the cause the memory settled it with.
	Cause EndCause
	// AtRace: the peer's next race settled it, before its owner's End.
	AtRace bool
	// Upgrade: that race followed an Upgrade, which retired the relay
	// channel by the owner's choice.
	Upgrade bool
	// Streak and Cooldown are the address's after a failure.
	Streak   int
	Cooldown time.Duration
}

// A SettleOutcome is how a record was settled.
type SettleOutcome int

const (
	// SettleNotKept: a relay channel; the memory keeps no relay.
	SettleNotKept SettleOutcome = iota
	// SettleDropped: the record is from before a Reset.
	SettleDropped
	// SettleNeutral: a young channel that one side chose to end.
	SettleNeutral
	// SettleSuccess: it lived the dwell; the streak is cleared.
	SettleSuccess
	// SettleFailure: a young channel that the route ended.
	SettleFailure
)

func (o SettleOutcome) String() string {
	switch o {
	case SettleNotKept:
		return "not kept (relay)"
	case SettleDropped:
		return "dropped (before a wake)"
	case SettleNeutral:
		return "neutral"
	case SettleSuccess:
		return "success"
	case SettleFailure:
		return "failure"
	}
	return "unknown"
}

// String is the settle as the owner's log line says it.
func (s Settled) String() string {
	out := s.Outcome.String()
	if s.Outcome == SettleFailure {
		out += fmt.Sprintf(", streak %d, cooldown %s", s.Streak, s.Cooldown)
	}
	switch {
	case s.Upgrade:
		out += " (replaced at an upgrade)"
	case s.AtRace:
		out += " (at the next race)"
	}
	return out
}

// NewMemory returns an empty memory.
func NewMemory() *Memory { return NewMemoryAt(time.Now) }

// NewMemoryAt is NewMemory with the clock now for the cooldowns and the
// dwell: a test that cannot run in a synctest bubble (real sockets)
// moves it past a cooldown.
func NewMemoryAt(now func() time.Time) *Memory {
	return &Memory{peers: map[string]*peer{}, now: now}
}

// Reset forgets every streak and cooldown and moves the epoch: the owner
// calls it at a wake or a network change. A failure of a race that began
// before it is dropped, and so is the dwell result of a channel installed
// before it. The installed records stay.
func (m *Memory) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.epoch++
	for _, p := range m.peers {
		p.addrs = map[string]*entry{}
		p.tried = map[string]time.Time{}
		p.relayWins = 0
	}
}

// begin starts a race for name with the direct addresses hosts: the race
// is now the peer's newest, and the peer's installed channel, if its
// owner did not end it, is retired: new requests will not use it, so
// begin settles it by its age now, as an end that the route caused, and
// forgets it. The channel is not
// closed; its owner may still drain it. It returns the race's ticket and
// the hosts in cooldown.
func (m *Memory) begin(name string, hosts []string) (ticket, map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	p := m.peers[name]
	if p == nil {
		p = &peer{addrs: map[string]*entry{}, tried: map[string]time.Time{}}
		m.peers[name] = p
	}
	for _, h := range hosts {
		p.try(h, now)
	}
	m.seq++
	p.gen = m.seq
	if p.live != nil {
		// The owner did not end it before this race: its end is not known,
		// and counts as the route's. A relay channel that the owner retired
		// for an upgrade ended by its choice.
		in := p.live
		upgrade := p.asked && in.kind == KindRelay
		cause := EndBroken
		if upgrade {
			cause = EndChosen
		}
		m.settle(p, now, cause)
		in.settled.AtRace, in.settled.Upgrade = true, upgrade
	}
	raced := map[string]bool{}
	for _, h := range hosts {
		raced[h] = true
	}
	cooled := map[string]bool{}
	for h, e := range p.addrs {
		switch {
		case now.Before(e.until):
			cooled[h] = raced[h]
		case !raced[h]:
			// An address that is no candidate now and has no cooldown.
			delete(p.addrs, h)
		}
	}
	return ticket{m.epoch, p.gen}, cooled
}

// current reports whether t's race is still its peer's newest.
func (m *Memory) current(name string, t ticket) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peers[name].gen == t.gen
}

// commit is the memory's half of a race's last step, in one step: if the
// race is still its peer's newest, it records each failed direct address
// and makes in, if any, the peer's installed channel. False: the race is
// superseded, and nothing was recorded or installed. The failures of a
// race from before a Reset are not recorded.
func (m *Memory) commit(name string, t ticket, failed []string, in *installed) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[name]
	if p.gen != t.gen {
		return false
	}
	now := m.now()
	if t.epoch == m.epoch {
		for _, h := range failed {
			p.entry(h).fail(now)
		}
	}
	if in != nil {
		// begin retired the last one, and only the newest race gets here.
		in.at, in.epoch = now, t.epoch
		p.live = in
		// The upgrade backoff: a direct channel ends it; a relay one after
		// an Upgrade doubles the next wait.
		switch {
		case in.kind == KindDirect:
			p.relayWins = 0
		case p.asked:
			p.relayWins++
		}
		p.asked = false
	}
	return true
}

// ended is the owner ending in for cause. It settles in if it is still
// the peer's installed channel, and returns what was done with it.
func (m *Memory) ended(name string, in *installed, cause EndCause) Settled {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.peers[name]; p.live == in {
		m.settle(p, m.now(), cause)
	}
	return *in.settled
}

// Upgrade reports whether the peer's new requests could get a direct
// channel from a new race in place of its installed relay channel: one of
// hosts, the direct hosts the owner would race now, is worth a try. False
// without an installed relay channel. A host found worth a try counts as
// a candidate now. The owner retires the channel and asks for a new one,
// which is one Race.
func (m *Memory) Upgrade(name string, hosts []string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[name]
	if p == nil || p.live == nil || p.live.kind != KindRelay {
		return false
	}
	if !sameHosts(p.hosts, hosts) {
		// An address change (typed or learned) ends the backoff.
		p.hosts = map[string]bool{}
		for _, h := range hosts {
			p.hosts[h] = true
		}
		p.relayWins = 0
	}
	now, worth, wait := m.now(), false, p.upgradeWait()
	for _, h := range hosts {
		if e := p.addrs[h]; e != nil && now.Before(e.until) {
			continue
		}
		if at, ok := p.tried[h]; ok && now.Sub(at) < wait {
			continue
		}
		p.try(h, now)
		worth = true
	}
	p.asked = p.asked || worth
	return worth
}

// upgradeWait is how long after its last candidacy a host is worth an
// upgrade: Cooldown, doubled for each upgrade after the first that the
// relay won again, at most MaxUpgradeWait.
func (p *peer) upgradeWait() time.Duration {
	d := Cooldown
	for i := 1; i < p.relayWins && d < MaxUpgradeWait; i++ {
		d *= 2
	}
	return min(d, MaxUpgradeWait)
}

// sameHosts reports whether hosts is the set seen.
func sameHosts(seen map[string]bool, hosts []string) bool {
	set := map[string]bool{}
	for _, h := range hosts {
		if !seen[h] {
			return false
		}
		set[h] = true
	}
	return len(set) == len(seen)
}

// try notes that host is a candidate at now. At the bound the oldest
// candidacy leaves.
func (p *peer) try(host string, now time.Time) {
	if _, ok := p.tried[host]; !ok && len(p.tried) >= maxAddresses {
		oldest := ""
		for h, at := range p.tried {
			if oldest == "" || at.Before(p.tried[oldest]) {
				oldest = h
			}
		}
		delete(p.tried, oldest)
	}
	p.tried[host] = now
}

// settle retires the peer's installed channel in the memory, once, by
// the time it was the installed one and the cause of its end. The caller
// holds mu.
func (m *Memory) settle(p *peer, now time.Time, cause EndCause) {
	in := p.live
	p.live = nil
	s := &Settled{Cause: cause}
	in.settled = s
	switch {
	case in.kind != KindDirect:
	case in.epoch != m.epoch:
		s.Outcome = SettleDropped
	case now.Sub(in.at) >= Dwell:
		delete(p.addrs, in.host)
		s.Outcome = SettleSuccess
	case cause == EndBroken:
		e := p.entry(in.host)
		e.fail(now)
		s.Outcome, s.Streak, s.Cooldown = SettleFailure, e.streak, e.until.Sub(now)
	default:
		s.Outcome = SettleNeutral
	}
}

// fail counts a failure at now; in the address's cooldown it changes
// nothing.
func (e *entry) fail(now time.Time) {
	if now.Before(e.until) {
		return
	}
	e.streak++
	d := Cooldown
	for i := 1; i < e.streak && d < MaxCooldown; i++ {
		d *= 2
	}
	e.until = now.Add(min(d, MaxCooldown))
}

// entry returns host's entry and makes it when needed. At the bound it
// replaces the entry whose cooldown ends first.
func (p *peer) entry(host string) *entry {
	if e := p.addrs[host]; e != nil {
		return e
	}
	if len(p.addrs) >= maxAddresses {
		oldest := ""
		for h, e := range p.addrs {
			if oldest == "" || e.until.Before(p.addrs[oldest].until) {
				oldest = h
			}
		}
		delete(p.addrs, oldest)
	}
	e := &entry{}
	p.addrs[host] = e
	return e
}
