package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/launcher"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// loadTouch is how often a bound load records that its session's waiter is
// live, well inside task.WaiterTimeout.
const loadTouch = 30 * time.Second

// loadReportWait bounds one report's write.
const loadReportWait = 5 * time.Second

// loads are the daemon's open loads: one per relay connection of a Loader's MCP
// child, in memory only.
type loads struct {
	mu  sync.Mutex
	m   map[string]*Load
	rev *memoryRevision
	// instances holds one lock per relay instance id. Lock order: instance
	// lock, then mu; mu is never held while an instance lock is taken.
	instances map[string]*instanceLock
	// beforeRegister, beforeAddress and beforeRelease, nil outside tests,
	// run right before a bind's, its address's and a close's ledger write.
	beforeRegister, beforeAddress, beforeRelease func()
}

// A Load is one open of a load: the handle its relay connection owns.
// Open, bind and close of one instance run under its instance lock
// (loads.lock). Fields after mu change under it.
type Load struct {
	id      string
	plugin  harness.Loader
	process harness.LoadProcess
	// address is where its harness home's sessions are enumerated.
	address json.RawMessage
	// cwd and repository place it before it is bound.
	cwd, repository string
	opened          time.Time
	launcher        string

	mu sync.Mutex
	// originator is the session it is bound to, at the registration its
	// bind made; "" before.
	originator string
	at         task.Observed
	// ended: closed, replaced by a reopen, or its registration replaced.
	ended bool
	// addressed: the bind's push address is recorded.
	addressed bool
	stop      context.CancelFunc
	// seq orders its reports; next is the report not sent yet.
	seq     int64
	next    json.RawMessage
	sending bool
}

// instanceLock is one relay instance's lock and how many hold or wait
// for it, so the entry goes when none does.
type instanceLock struct {
	mu sync.Mutex
	n  int
}

// lock takes the instance's lock and returns its unlock.
func (ls *loads) lock(id string) func() {
	ls.mu.Lock()
	if ls.instances == nil {
		ls.instances = map[string]*instanceLock{}
	}
	e := ls.instances[id]
	if e == nil {
		e = &instanceLock{}
		ls.instances[id] = e
	}
	e.n++
	ls.mu.Unlock()
	e.mu.Lock()
	return func() {
		e.mu.Unlock()
		ls.mu.Lock()
		if e.n--; e.n == 0 {
			delete(ls.instances, id)
		}
		ls.mu.Unlock()
	}
}

// LoadRequest opens the load of one relay connection.
type LoadRequest struct {
	// ID is the relay instance id: the load's id and its waiter id.
	ID      string
	Harness string
	// Home is the harness home the child serves; "" when unknown.
	Home    string
	Process harness.LoadProcess
}

// OpenLoad opens the load of a Loader's relay connection and returns its
// handle. In-process only: the relay connection is its one caller.
func (s *Service) OpenLoad(ctx context.Context, role Role, in LoadRequest) (*Load, error) {
	if err := require(role, Agent, "opening a load"); err != nil {
		return nil, err
	}
	p, ok := s.plugins.Get(in.Harness)
	loader, isLoader := p.(harness.Loader)
	if !ok || !isLoader {
		return nil, fail(InvalidArgument, "the harness "+quote(in.Harness)+" holds no loads")
	}
	if in.ID == "" || len(in.ID) > 128 {
		return nil, fail(InvalidArgument, "a load needs an id of at most 128 bytes")
	}
	l := &Load{id: in.ID, plugin: loader, process: in.Process, address: loader.LoadAddress(in.Home), opened: time.Now()}
	if c := in.Process.Cwd; filepath.IsAbs(c) && filepath.Clean(c) == c {
		l.cwd, l.repository = c, worktree.Repository(ctx, c)
	} else {
		l.process.Cwd = ""
	}
	if in.Process.Host > 1 {
		find := s.findLauncher
		if find == nil {
			find = launcher.Find
		}
		l.launcher = find(ctx, in.Process.Host)
	}
	// The whole open runs under the instance lock: a predecessor's bind has
	// committed or never will, so the lookup below finds its registration.
	unlock := s.loads.lock(in.ID)
	defer unlock()
	s.loads.mu.Lock()
	if s.loads.m == nil {
		s.loads.m = map[string]*Load{}
	}
	old := s.loads.m[in.ID]
	s.loads.m[in.ID] = l
	s.loads.mu.Unlock()
	if old != nil {
		old.end()
	}
	s.loads.rev.add()
	if originator, err := s.store.OriginatorOfWaiter(ctx, in.ID); err == nil {
		// A failed bind leaves the load unbound; its next call binds it.
		_ = s.bindLoad(ctx, l, originator, "", nil, nil)
	}
	return l, nil
}

// BindLoad binds an open load to its session at the session's first call. It
// runs under the instance lock.
func (s *Service) BindLoad(ctx context.Context, role Role, l *Load, originator, cwd string, address, delivery json.RawMessage) error {
	if err := require(role, Agent, "binding a load"); err != nil {
		return err
	}
	if l == nil {
		return fail(NotFound, "this connection has no open load")
	}
	unlock := s.loads.lock(l.id)
	defer unlock()
	return s.bindLoad(ctx, l, originator, cwd, address, delivery)
}

// bindLoad binds l; the caller holds its instance lock, so the open
// cannot end and no other open of the instance can start meanwhile.
func (s *Service) bindLoad(ctx context.Context, l *Load, originator, cwd string, address, delivery json.RawMessage) error {
	p, native, ok := s.nativeOf(ctx, originator)
	if !ok || p.Name() != l.plugin.Name() {
		return fail(InvalidArgument, "the originator "+quote(originator)+" is not a session of the load's harness")
	}
	l.mu.Lock()
	ended, bound, at, addressed := l.ended, l.originator, l.at, l.addressed
	l.mu.Unlock()
	switch {
	case ended:
		return fail(NotFound, "the load ended")
	case bound != "" && bound != originator:
		return fail(Conflict, "this load is bound to another session")
	case bound == "":
		agent := &task.AgentRegistration{Harness: p.Name(), NativeKey: native, Launcher: &l.launcher}
		if len(address) > 0 && p.CheckAddress(address) == nil {
			agent.Address = address
		}
		switch {
		case cwd != "" && filepath.IsAbs(cwd) && filepath.Clean(cwd) == cwd:
			agent.Cwd, agent.Repository = cwd, worktree.Repository(ctx, cwd)
		case l.cwd != "":
			agent.Cwd, agent.Repository = l.cwd, l.repository
		}
		if s.loads.beforeRegister != nil {
			s.loads.beforeRegister()
		}
		o, err := s.store.RegisterWaiter(ctx, originator, l.id, agent)
		if err != nil {
			return translate(err, waiterMessages)
		}
		keep, stop := context.WithCancel(context.Background())
		at = task.Observed{Waiter: l.id, Incarnation: o.Incarnation}
		l.mu.Lock()
		l.originator, l.at, l.stop = originator, at, stop
		l.mu.Unlock()
		s.loads.rev.add()
		go s.keepLoad(keep, l, originator, at)
	}
	if addressed || len(delivery) == 0 || p.CheckAddress(delivery) != nil {
		return nil
	}
	if s.loads.beforeAddress != nil {
		s.loads.beforeAddress()
	}
	// Fenced by the open's registration: a newer registration (a resume
	// elsewhere) or a release keeps its own address.
	if _, err := s.store.RegisterOriginatorAt(ctx, originator, delivery, at); err != nil {
		return translate(err, waiterMessages)
	}
	l.mu.Lock()
	l.addressed = true
	l.mu.Unlock()
	return nil
}

// keepLoad records that the bound registration is live while the open
// lasts. A newer registration of the session (a resume in another process,
// a reopen) or a release ends the open's hold.
func (s *Service) keepLoad(ctx context.Context, l *Load, originator string, at task.Observed) {
	t := time.NewTicker(loadTouch)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		err := s.store.TouchRegistration(ctx, originator, at)
		if errors.Is(err, task.ErrNotFound) || errors.Is(err, task.ErrConflict) {
			l.end()
			s.loads.rev.add()
			return
		}
	}
}

// ReportLoad records the bound session's state, as its binder saw it, under the
// open's registration, in the background.
func (s *Service) ReportLoad(role Role, l *Load, observation json.RawMessage) {
	if l == nil || require(role, Agent, "reporting a load") != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended || l.originator == "" {
		return
	}
	l.next = observation
	if !l.sending {
		l.sending = true
		go s.sendReports(l)
	}
}

func (s *Service) sendReports(l *Load) {
	for {
		l.mu.Lock()
		next, originator, at := l.next, l.originator, l.at
		l.next = nil
		if next == nil || l.ended {
			l.sending = false
			l.mu.Unlock()
			return
		}
		// The daemon's clock orders reports also across a restart, which
		// keeps the waiter's generation (task.ObserveSession).
		l.seq = max(l.seq+1, time.Now().UnixNano())
		seq := l.seq
		l.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), loadReportWait)
		// A stale, replaced or released registration records nothing.
		if err := s.store.ObserveRegistration(ctx, originator, at, seq, next); err == nil {
			s.conversationReported(originator, next)
		}
		cancel()
		s.loads.rev.add()
	}
}

// CloseLoad ends an open when its relay connection ends. With release (the
// child ended: its relay closed the connection) and when it is still the
// current open of its id, the registration its bind made is released, and
// only that one (task.ReleaseObserved): the path a Claude session's end
// takes, so the session is gone until it registers again. A reopen that
// came first, also between this close and its release, keeps its own
// registration. Without release (the daemon stops) the waiter stays and
// goes silent unless the relay returns.
func (s *Service) CloseLoad(ctx context.Context, role Role, l *Load, release bool) error {
	if err := require(role, Agent, "closing a load"); err != nil {
		return err
	}
	if l == nil {
		return nil
	}
	unlock := s.loads.lock(l.id)
	defer unlock()
	s.loads.mu.Lock()
	current := s.loads.m[l.id] == l
	if current {
		delete(s.loads.m, l.id)
	}
	s.loads.mu.Unlock()
	originator, at := l.end()
	s.loads.rev.add()
	if !release || !current || originator == "" {
		return nil
	}
	if s.loads.beforeRelease != nil {
		s.loads.beforeRelease()
	}
	_, err := s.store.ReleaseObserved(ctx, originator, at)
	return translate(err, waiterMessages)
}

// end ends the open and returns the registration its bind made. Under
// the instance lock (open and close) no bind of the open runs meanwhile.
func (l *Load) end() (string, task.Observed) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ended = true
	if l.stop != nil {
		l.stop()
	}
	return l.originator, l.at
}

// holds reports whether the open still holds the session under the
// registration at.
func (l *Load) holds(at task.Observed) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.ended && l.originator != "" && l.at == at
}

// guard is the check that the open holding the originator's session under the
// registration at (a roster snapshot's waiter and incarnation) still holds it;
// nil when no open does, which skips the work.
func (ls *loads) guard(originator string, at task.Observed) func() bool {
	if l := ls.boundTo(originator); l != nil && l.holds(at) {
		return func() bool { return l.holds(at) }
	}
	return nil
}

// boundTo is the open that holds the originator's session; nil for none.
func (ls *loads) boundTo(originator string) *Load {
	ls.mu.Lock()
	list := make([]*Load, 0, len(ls.m))
	for _, l := range ls.m {
		list = append(list, l)
	}
	ls.mu.Unlock()
	for _, l := range list {
		l.mu.Lock()
		held := !l.ended && l.originator == originator
		l.mu.Unlock()
		if held {
			return l
		}
	}
	return nil
}

// openLoad is a load as a status read sees it.
type openLoad struct {
	plugin                  harness.Loader
	address                 json.RawMessage
	id, harness, originator string
	process                 harness.LoadProcess
	cwd, repository         string
	launcher                string
	opened                  time.Time
	name, why               string
}

// open lists the open loads that have not ended, oldest first.
func (ls *loads) open() []openLoad {
	ls.mu.Lock()
	list := make([]*Load, 0, len(ls.m))
	for _, l := range ls.m {
		list = append(list, l)
	}
	ls.mu.Unlock()
	out := make([]openLoad, 0, len(list))
	for _, l := range list {
		l.mu.Lock()
		ended, originator := l.ended, l.originator
		l.mu.Unlock()
		if ended {
			continue
		}
		name, why := l.plugin.UnboundLoad()
		out = append(out, openLoad{plugin: l.plugin, address: l.address, id: l.id, harness: l.plugin.Name(), originator: originator, process: l.process,
			cwd: l.cwd, repository: l.repository, launcher: l.launcher, opened: l.opened, name: name, why: why})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].opened.Before(out[j].opened) })
	return out
}

// loadHandle is the display handle of an unbound load: never a roster
// handle (those have no "load" part), so nothing resolves it.
func loadHandle(harnessName, id string) string {
	h := sha256.Sum256([]byte(id))
	return harnessName + "-load-" + hex.EncodeToString(h[:3])
}

// background reports, per bound session, whether its load is older than another
// open load of the same host process.
func background(list []openLoad) map[string]bool {
	newest := map[string]time.Time{}
	for _, l := range list {
		if k := l.process.HostKey(); k != "" && l.opened.After(newest[k]) {
			newest[k] = l.opened
		}
	}
	out := map[string]bool{}
	for _, l := range list {
		if k := l.process.HostKey(); k != "" && l.originator != "" && l.opened.Before(newest[k]) {
			out[l.originator] = true
		}
	}
	return out
}
