package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// Session prompts: an attached session's open permission requests and
// questions, which the owner may answer from a paired device. They live in the
// daemon's memory only: a prompt belongs to a live process.

// Bounds of the prompt book.
const (
	// promptLease is how long a hook's prompt stays without a wait in
	// flight: a hook that stops waiting (killed at its timeout, crashed)
	// leaves the book within it.
	promptLease = 15 * time.Second
	// promptTake bounds how long an answer waits for the hook to take the
	// choice and report what it did with it.
	promptTake = 10 * time.Second
	// MaxPromptWait bounds one hook wait.
	MaxPromptWait = 25 * time.Second
	// maxSessionPrompts and maxPrompts bound the open prompts of a session
	// and of the daemon.
	maxSessionPrompts = 16
	maxPrompts        = 256
	// promptAnswerWait bounds a Prompter's Answer.
	promptAnswerWait = 15 * time.Second
	// promptWatchWait bounds one Prompter watch.
	promptWatchWait = 30 * time.Minute
)

// Prompt outcomes of an owner's answer.
const (
	PromptAnswered = "answered"
	PromptSettled  = "settled"
	// PromptUnknown: the hook took the choice and did not say what it did
	// (its answer was lost, or it ended).
	PromptUnknown = "unknown"
)

// PromptOpenRequest is a hook opening its session's prompt. Originator is the
// hook's own session key (an identity entry).
type PromptOpenRequest struct {
	Originator string         `json:"originator"`
	Prompt     harness.Prompt `json:"prompt"`
}

// PromptOpened is an opened prompt: Originator is the role the session
// serves, which the hook gives when it waits on and closes the prompt.
type PromptOpened struct {
	Opened     bool   `json:"opened"`
	Originator string `json:"originator"`
}

// PromptRef names one open prompt of a session.
type PromptRef struct {
	Originator string `json:"originator"`
	PromptID   string `json:"promptId"`
}

// PromptClose ends a hook's prompt with what the hook did
// (harness.HookEmitted or harness.HookSettled; empty is settled).
type PromptClose struct {
	PromptRef
	Outcome string `json:"outcome,omitempty"`
}

// PromptWait is a hook's wait: the owner's choice when one came.
type PromptWait struct {
	Answered bool                  `json:"answered"`
	Choice   *harness.PromptChoice `json:"choice,omitempty"`
}

// PromptAnswerRequest is the owner's answer to a session's prompt.
type PromptAnswerRequest struct {
	Handle   string               `json:"handle"`
	PromptID string               `json:"promptId"`
	Choice   harness.PromptChoice `json:"choice"`
	// DeviceID is the paired device that answers; set in process only.
	DeviceID string `json:"-"`
}

// PromptResult is an answer's outcome: answered (the hook wrote the
// decision), settled (another answer came first, the terminal's most
// often), or unknown (the hook took it and did not confirm).
type PromptResult struct {
	Outcome string `json:"outcome"`
}

// promptBook holds the open prompts by originator and prompt id.
type promptBook struct {
	mu   sync.Mutex
	open map[string]map[string]*openPrompt
	// watching holds the sessions a Prompter watch runs for.
	watching map[string]bool
	rev      *memoryRevision
	log      io.Writer
	// closed remembers how recent prompts ended, by "originator/id":
	// true when on evidence (the hook emitted, or the harness showed the
	// terminal settled it), so a late answer can say settled honestly.
	closed map[string]closedPrompt
}

// closedPrompt is how a prompt ended, and when.
type closedPrompt struct {
	evidence bool
	at       time.Time
}

// Bounds of what the book remembers of closed prompts.
const (
	closedKeep = 10 * time.Minute
	maxClosed  = 512
)

// openPrompt is one open prompt. A hook's prompt hands the owner's choice
// through choice; a wait that takes it keeps it as handed (every later wait
// gets it again) and closes taken; the hook's Close sets outcome; done
// closes when the prompt left the book.
type openPrompt struct {
	p      harness.Prompt
	hook   bool
	waits  int
	idle   time.Time
	choice chan harness.PromptChoice
	handed *harness.PromptChoice
	// overlap: another hook prompt of the session was open beside this one at
	// some time. It is never cleared: a hook that released or expired proves
	// nothing about its dialog, and two dialogs can follow each other with no
	// change in the harness's session state, so the hook cannot show which
	// dialog the terminal answered.
	overlap bool
	taken   chan struct{}
	outcome string
	done    chan struct{}
	// answering is set while an owner's answer is being given.
	answering bool
}

// SetLog sets where the daemon writes its log lines (each prompt answer,
// a federation cause).
func (s *Service) SetLog(w io.Writer) {
	s.prompts.mu.Lock()
	s.prompts.log = w
	s.prompts.mu.Unlock()
}

// logf writes one line to the daemon's log, if it has one.
func (s *Service) logf(format string, args ...any) {
	s.prompts.mu.Lock()
	w := s.prompts.log
	s.prompts.mu.Unlock()
	if w != nil {
		fmt.Fprintf(w, "cuejack: "+format+"\n", args...)
	}
}

// add puts p in the book; with replace an open prompt of that id is
// replaced (a Prompter reports it again), else it is a conflict.
func (b *promptBook) add(originator string, p harness.Prompt, hook, replace bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expireLocked(time.Now())
	if b.open == nil {
		b.open = map[string]map[string]*openPrompt{}
	}
	session := b.open[originator]
	if old, ok := session[p.ID]; ok {
		if !replace {
			return fail(Conflict, "A prompt with this id is open.")
		}
		old.p = p
		b.rev.add()
		return nil
	}
	total := 0
	for _, s := range b.open {
		total += len(s)
	}
	if len(session) >= maxSessionPrompts || total >= maxPrompts {
		return fail(Unavailable, "Too many prompts are open.")
	}
	if session == nil {
		session = map[string]*openPrompt{}
		b.open[originator] = session
	}
	op := &openPrompt{p: p, hook: hook, idle: time.Now(), choice: make(chan harness.PromptChoice, 1), taken: make(chan struct{}),
		done: make(chan struct{})}
	if hook {
		for _, other := range session {
			if other.hook {
				other.overlap, op.overlap = true, true
			}
		}
	}
	session[p.ID] = op
	b.rev.add()
	return nil
}

// removeLocked takes a prompt out of the book.
func (b *promptBook) removeLocked(originator, id string) {
	op, ok := b.open[originator][id]
	if !ok {
		return
	}
	now := time.Now()
	if b.closed == nil {
		b.closed = map[string]closedPrompt{}
	}
	for k, c := range b.closed {
		if now.Sub(c.at) > closedKeep || len(b.closed) >= maxClosed {
			delete(b.closed, k)
		}
	}
	b.closed[originator+"/"+id] = closedPrompt{evidence: op.outcome == harness.HookEmitted || op.outcome == harness.HookSettled, at: now}
	delete(b.open[originator], id)
	if len(b.open[originator]) == 0 {
		delete(b.open, originator)
	}
	close(op.done)
	b.rev.add()
}

// expireLocked drops the hooks' prompts that no wait held for promptLease.
func (b *promptBook) expireLocked(now time.Time) {
	for originator, session := range b.open {
		for id, op := range session {
			if op.hook && op.waits == 0 && !op.answering && now.Sub(op.idle) > promptLease {
				b.removeLocked(originator, id)
			}
		}
	}
}

// list is a session's open prompts, oldest first, with the book's revision when
// they were read.
func (b *promptBook) list(originator string) ([]harness.Prompt, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.expireLocked(time.Now())
	var out []harness.Prompt
	for _, op := range b.open[originator] {
		out = append(out, op.p)
	}
	slices.SortFunc(out, func(a, b harness.Prompt) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, b.rev.load()
}

// boundPrompt bounds and cleans what a plugin or hook reports, so the
// view holds no control characters and stays small. Created is the
// daemon's own clock when unset.
func boundPrompt(p harness.Prompt) (harness.Prompt, error) {
	if p.ID == "" || len(p.ID) > 128 || strings.ContainsFunc(p.ID, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return harness.Prompt{}, fail(InvalidArgument, "a prompt needs an id of 1 to 128 printable bytes")
	}
	if p.Kind != harness.PermissionPrompt && p.Kind != harness.QuestionPrompt {
		return harness.Prompt{}, fail(InvalidArgument, "a prompt's kind is permission or question")
	}
	if len(p.Options) > 16 || len(p.Questions) > 8 || len(p.Actions) > 4 {
		return harness.Prompt{}, fail(InvalidArgument, "a prompt has at most 16 options, 8 questions and 4 actions")
	}
	if len(p.Actions) > 0 && p.Kind != harness.QuestionPrompt {
		return harness.Prompt{}, fail(InvalidArgument, "only a question prompt has actions")
	}
	out := harness.Prompt{ID: p.ID, Kind: p.Kind, Title: oneLine(clean(p.Title, 512)), Detail: oneLine(clean(p.Detail, 2048)),
		Note: oneLine(clean(p.Note, 256)), Created: p.Created}
	if out.Created.IsZero() {
		out.Created = time.Now()
	}
	for _, o := range p.Options {
		if o.ID == "" || len(o.ID) > 128 {
			return harness.Prompt{}, fail(InvalidArgument, "an option needs an id of 1 to 128 bytes")
		}
		out.Options = append(out.Options, harness.PromptOption{ID: o.ID, Label: oneLine(clean(o.Label, 256)), Kind: oneLine(clean(o.Kind, 32))})
	}
	for _, a := range p.Actions {
		if a.ID == "" || len(a.ID) > 128 || (a.Kind != harness.ActionSubmit && a.Kind != harness.ActionDecline && a.Kind != harness.ActionCancel) {
			return harness.Prompt{}, fail(InvalidArgument, "an action needs an id of 1 to 128 bytes and the kind submit, decline or cancel")
		}
		out.Actions = append(out.Actions, harness.PromptOption{ID: a.ID, Label: oneLine(clean(a.Label, 256)), Kind: a.Kind})
	}
	for _, q := range p.Questions {
		if len(q.Options) > 16 {
			return harness.Prompt{}, fail(InvalidArgument, "a question has at most 16 options")
		}
		// A label is the answer the harness gets back, so it is never cut.
		bq := harness.PromptQuestion{Text: clean(q.Text, 2048), Header: oneLine(clean(q.Header, 64)), Multi: q.Multi, Other: q.Other,
			Optional: q.Optional, Secret: q.Secret, Options: []harness.PromptLabel{}}
		for _, l := range q.Options {
			if l.Label == "" || len(l.Label) > 256 || clean(l.Label, 256) != l.Label {
				return harness.Prompt{}, fail(InvalidArgument, "an option label is 1 to 256 bytes of text")
			}
			bq.Options = append(bq.Options, harness.PromptLabel{Label: l.Label, Description: oneLine(clean(l.Description, 512))})
		}
		out.Questions = append(out.Questions, bq)
	}
	return out, nil
}

// promptHookOf returns the session's plugin when its hooks open prompts,
// and checks that the session is on the roster.
func (s *Service) promptHookOf(ctx context.Context, originator string) error {
	p, ok := s.plugins.For(originator)
	if _, hooks := p.(harness.PromptHook); !ok || !hooks {
		return fail(InvalidArgument, "originator "+quote(originator)+" belongs to no plugin whose hooks open prompts")
	}
	agents, err := s.store.AgentsOf(ctx, originator)
	if err != nil {
		return translate(err, messages{})
	}
	if !slices.ContainsFunc(agents, func(a task.Agent) bool { return a.Kind == task.KindSession && a.State == task.AgentActive }) {
		return fail(NotFound, "The session is not registered with Cuejack.")
	}
	return nil
}

// OpenPrompt registers a prompt that a session's own hook opened, under the
// role the session serves: the open is an identity entry, and its answer names
// the role, which the hook gives when it waits on and closes the prompt.
func (s *Service) OpenPrompt(ctx context.Context, role Role, in PromptOpenRequest) (PromptOpened, error) {
	if err := require(role, Agent, "opening a prompt"); err != nil {
		return PromptOpened{}, err
	}
	served, err := s.ResolveCaller(ctx, in.Originator)
	if err != nil {
		return PromptOpened{}, err
	}
	if err := s.promptHookOf(ctx, served); err != nil {
		return PromptOpened{}, err
	}
	p, err := boundPrompt(in.Prompt)
	if err != nil {
		return PromptOpened{}, err
	}
	if err := s.prompts.add(served, p, true, false); err != nil {
		return PromptOpened{}, err
	}
	return PromptOpened{Opened: true, Originator: served}, nil
}

// WaitPrompt waits up to wait for the owner's choice to a hook's prompt.
// A choice it returns is taken: the prompt leaves the book.
func (s *Service) WaitPrompt(ctx context.Context, role Role, in PromptRef, wait time.Duration) (PromptWait, error) {
	if err := require(role, Agent, "waiting on a prompt"); err != nil {
		return PromptWait{}, err
	}
	if wait < 0 || wait > MaxPromptWait {
		return PromptWait{}, fail(InvalidArgument, fmt.Sprintf("wait must be between 0s and %s", MaxPromptWait))
	}
	b := &s.prompts
	b.mu.Lock()
	b.expireLocked(time.Now())
	op, ok := b.open[in.Originator][in.PromptID]
	if !ok || !op.hook {
		b.mu.Unlock()
		return PromptWait{}, fail(NotFound, "The prompt is not open.")
	}
	if op.handed != nil {
		// The hook asks again: its last answer may have been lost.
		c := *op.handed
		op.idle = time.Now()
		b.mu.Unlock()
		return PromptWait{Answered: true, Choice: &c}, nil
	}
	op.waits++
	b.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var choice *harness.PromptChoice
	select {
	case c := <-op.choice:
		choice = &c
	case <-op.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	op.waits--
	op.idle = time.Now()
	if choice != nil {
		// Handed, not delivered: the prompt stays until the hook says what it
		// did.
		op.handed = choice
		close(op.taken)
		return PromptWait{Answered: true, Choice: choice}, nil
	}
	if _, open := b.open[in.Originator][in.PromptID]; !open {
		return PromptWait{}, fail(NotFound, "The prompt is not open.")
	}
	if err := ctx.Err(); err != nil {
		return PromptWait{}, translate(err, messages{})
	}
	return PromptWait{}, nil
}

// ClosePrompt ends a hook's prompt with what the hook did: emitted (it
// wrote the decision for the handed choice) or settled (without it).
func (s *Service) ClosePrompt(ctx context.Context, role Role, in PromptClose) (map[string]bool, error) {
	if err := require(role, Agent, "closing a prompt"); err != nil {
		return nil, err
	}
	outcome := cmp.Or(in.Outcome, harness.HookReleased)
	if outcome != harness.HookEmitted && outcome != harness.HookSettled && outcome != harness.HookReleased {
		return nil, fail(InvalidArgument, "outcome is emitted, settled or released")
	}
	s.prompts.mu.Lock()
	defer s.prompts.mu.Unlock()
	op, ok := s.prompts.open[in.Originator][in.PromptID]
	if !ok || !op.hook {
		return map[string]bool{"closed": false}, nil
	}
	if outcome == harness.HookEmitted && op.handed == nil {
		return nil, fail(Conflict, "No choice was handed to this prompt.")
	}
	op.outcome = outcome
	s.prompts.removeLocked(in.Originator, in.PromptID)
	return map[string]bool{"closed": true}, nil
}

// AnswerPrompt gives the owner's choice to a session's open prompt.
func (s *Service) AnswerPrompt(ctx context.Context, role Role, in PromptAnswerRequest) (PromptResult, error) {
	if err := require(role, Owner, "answering a session's prompt"); err != nil {
		return PromptResult{}, err
	}
	if in.PromptID == "" {
		return PromptResult{}, fail(InvalidArgument, "A prompt answer names its promptId.")
	}
	a, err := s.store.AgentByHandle(ctx, in.Handle)
	if err != nil {
		return PromptResult{}, translate(err, messages{notFound: "No agent has this handle."})
	}
	if a.Kind != task.KindSession || a.Originator == "" {
		return PromptResult{}, fail(InvalidArgument, "Only a session the user started has prompts.")
	}
	b := &s.prompts
	b.mu.Lock()
	b.expireLocked(time.Now())
	op, ok := b.open[a.Originator][in.PromptID]
	if !ok {
		key := a.Originator + "/" + in.PromptID
		c, known := b.closed[key]
		if known && time.Since(c.at) > closedKeep {
			// Older than what the book vouches for: no evidence now.
			delete(b.closed, key)
			known = false
		}
		b.mu.Unlock()
		if known && c.evidence {
			return PromptResult{Outcome: PromptSettled}, nil
		}
		return PromptResult{}, fail(NotFound, "The prompt is no longer open.")
	}
	if !op.p.Answerable() {
		b.mu.Unlock()
		return PromptResult{}, fail(PermissionDenied, "This prompt is answered in the terminal.")
	}
	if err := harness.CheckChoice(op.p, in.Choice); err != nil {
		b.mu.Unlock()
		return PromptResult{}, fail(InvalidArgument, "The choice is not one the prompt offers.")
	}
	if op.answering {
		b.mu.Unlock()
		return PromptResult{}, fail(Conflict, "Another answer to this prompt is being given.")
	}
	if op.handed != nil {
		b.mu.Unlock()
		return PromptResult{}, fail(Conflict, "An answer was sent to the session; the terminal did not confirm it.")
	}
	op.answering = true
	p := op.p
	b.mu.Unlock()
	var outcome string
	if op.hook {
		outcome, err = s.handPrompt(op, in.Choice)
	} else {
		outcome, err = s.answerPrompter(ctx, a, p, in.Choice)
	}
	b.mu.Lock()
	op.answering = false
	op.idle = time.Now()
	// A hook's prompt leaves when the hook closes it (or by its lease); a
	// Prompter's when its harness answered.
	if err == nil && !op.hook {
		op.outcome = harness.HookSettled // the harness's own answer
		b.removeLocked(a.Originator, p.ID)
	}
	w := b.log
	b.mu.Unlock()
	if err != nil {
		return PromptResult{}, err
	}
	if w != nil {
		fmt.Fprintf(w, "cuejack: prompt %s: session %s prompt %s choice %s device %s\n", outcome, a.Handle, quote(p.ID), choiceLine(in.Choice),
			cmp.Or(in.DeviceID, "none"))
	}
	return PromptResult{Outcome: outcome}, nil
}

// handPrompt hands a choice to the hook that waits on the prompt and waits
// for its wait to take it.
func (s *Service) handPrompt(op *openPrompt, c harness.PromptChoice) (string, error) {
	return s.handPromptWithin(op, c, promptTake)
}

func (s *Service) handPromptWithin(op *openPrompt, c harness.PromptChoice, take time.Duration) (string, error) {
	op.choice <- c // never full: only one answer is given at a time
	timer := time.NewTimer(take)
	defer timer.Stop()
	select {
	case <-op.done:
	case <-timer.C:
	}
	s.prompts.mu.Lock()
	defer s.prompts.mu.Unlock()
	select {
	case <-op.done:
		switch {
		case op.outcome == harness.HookEmitted && op.overlap:
			// Another dialog of the session was open beside this one: the
			// hook could not see whether the terminal answered this one.
			return PromptUnknown, nil
		case op.outcome == harness.HookEmitted:
			return PromptAnswered, nil
		case op.outcome == harness.HookSettled:
			return PromptSettled, nil
		case op.handed != nil:
			// Released, or left by its lease, after a wait took it.
			return PromptUnknown, nil
		}
		select {
		case <-op.choice: // never handed
		default:
		}
		return "", fail(NotFound, "The prompt closed before the answer was sent. Look at the terminal.")
	default:
	}
	select {
	case <-op.choice:
		// Not taken: taken back, so nothing was sent.
		return "", fail(Unavailable, "The session did not take the answer. Answer it in the terminal.")
	default:
		// A wait has it (handed now, or about to be).
		return PromptUnknown, nil
	}
}

// answerPrompter gives a choice to a Prompter plugin's prompt.
func (s *Service) answerPrompter(ctx context.Context, a task.Agent, p harness.Prompt, c harness.PromptChoice) (string, error) {
	plugin, native, ok := s.nativeOf(ctx, a.Originator)
	pr, can := plugin.(harness.Prompter)
	if !ok || !can {
		return PromptSettled, nil
	}
	ctx, cancel := context.WithTimeout(ctx, promptAnswerWait)
	defer cancel()
	err := pr.Answer(ctx, harness.Target{Originator: a.Originator, Native: native, Address: a.Address, StateDir: s.setup.StateDir}, p, c)
	switch {
	case err == nil:
		return PromptAnswered, nil
	case errors.Is(err, harness.ErrSettled):
		return PromptSettled, nil
	}
	return "", fail(Unavailable, "The answer's outcome is unknown: "+oneLine(clean(err.Error(), 300)))
}

// choiceLine is a choice for the log: the option, or a form's action and
// each answer's labels as a list (omitted for an empty optional one); free
// text is logged by its length only.
func choiceLine(c harness.PromptChoice) string {
	if c.Option != "" {
		return quote(c.Option)
	}
	var line string
	if c.Action != "" {
		line = "action " + quote(c.Action)
		if len(c.Answers) == 0 {
			return line
		}
		line += " "
	}
	var parts []string
	for _, a := range c.Answers {
		var labels []string
		for _, l := range a.Labels {
			if l != "" {
				labels = append(labels, quote(l))
			}
		}
		switch {
		case a.Text != "":
			parts = append(parts, fmt.Sprintf("text(%d bytes)", len(a.Text)))
		case len(labels) == 0:
			parts = append(parts, "omitted")
		default:
			parts = append(parts, "["+strings.Join(labels, " ")+"]")
		}
	}
	return line + "[" + strings.Join(parts, "; ") + "]"
}

// promptSink is a Prompter watch's sink for one session. The book is the one
// record of what the watch opened, on every removal path.
type promptSink struct {
	b          *promptBook
	originator string
}

func (k *promptSink) Open(p harness.Prompt) {
	if bp, err := boundPrompt(p); err == nil {
		_ = k.b.add(k.originator, bp, false, true)
	}
}

// Close is the harness's own report that the prompt was resolved: it is
// evidence, so a late answer is settled.
func (k *promptSink) Close(id string) {
	k.b.mu.Lock()
	defer k.b.mu.Unlock()
	if op, ok := k.b.open[k.originator][id]; ok && !op.hook {
		op.outcome = harness.HookSettled
		k.b.removeLocked(k.originator, id)
	}
}

// watchWaiting starts a Prompter's watch for each session the roster
// observed waiting on its user.
func (s *Service) watchWaiting(ctx context.Context, agents []task.Agent, observed map[string]harness.Observation) {
	for _, a := range agents {
		if a.Kind != task.KindSession || observed[a.Handle].Status != task.StatusWaitingOnUser {
			continue
		}
		plugin, native, ok := s.nativeOf(ctx, a.Originator)
		if p, can := plugin.(harness.Prompter); ok && can {
			s.watchPrompts(p, harness.Target{Originator: a.Originator, Native: native, Address: a.Address, StateDir: s.setup.StateDir})
		}
	}
}

// watchPrompts starts a Prompter's watch of a session its roster saw waiting on
// its user, unless one runs. The watch runs in the background, bounded by
// promptWatchWait.
func (s *Service) watchPrompts(p harness.Prompter, t harness.Target) {
	b := &s.prompts
	b.mu.Lock()
	if b.watching == nil {
		b.watching = map[string]bool{}
	}
	if b.watching[t.Originator] {
		b.mu.Unlock()
		return
	}
	b.watching[t.Originator] = true
	b.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), promptWatchWait)
		_ = p.WatchPrompts(ctx, t, &promptSink{b: b, originator: t.Originator})
		cancel()
		b.mu.Lock()
		defer b.mu.Unlock()
		for id, op := range b.open[t.Originator] {
			if !op.hook {
				b.removeLocked(t.Originator, id)
			}
		}
		delete(b.watching, t.Originator)
	}()
}
