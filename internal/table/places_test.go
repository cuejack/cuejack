package table

import (
	"context"
	"sync"
	"testing"
	"time"
)

// The reply's bytes went out and the send has not returned, with the other 15
// places held.
func TestPlaceFreeBeforeReplySent(t *testing.T) {
	t.Parallel()
	p := newPlaces(maxInflight)
	answer, done, ok := p.take()
	if !ok {
		t.Fatal("no place")
	}
	for range maxInflight - 1 {
		if _, _, ok := p.take(); !ok {
			t.Fatal("no place")
		}
	}
	out, held := make(chan struct{}), make(chan struct{})
	go func() {
		defer done()
		answer(func() {
			close(out) // the reply's bytes went out; the send has not returned
			<-held
		})
	}()
	<-out
	if _, _, ok := p.take(); !ok {
		t.Fatal("a request after a reply that went out is refused")
	}
	close(held)
}

// The negative control: sixteen requests not answered, or answered but
// waiting behind a reply held in its send.
func TestPlacesHoldWaitingReplies(t *testing.T) {
	t.Parallel()
	p := newPlaces(maxInflight)
	var answers []func(func())
	for range maxInflight {
		answer, _, ok := p.take()
		if !ok {
			t.Fatal("no place")
		}
		answers = append(answers, answer)
	}
	if _, _, ok := p.take(); ok {
		t.Fatal("a 17th request is admitted while 16 wait")
	}
	held, out := make(chan struct{}), make(chan struct{})
	go answers[0](func() { close(out); <-held })
	<-out
	for _, a := range answers[1:] {
		go a(func() {})
	}
	// The first reply's place is free; the others wait for their turn.
	if _, _, ok := p.take(); !ok {
		t.Fatal("the held reply's place is not free")
	}
	if _, _, ok := p.take(); ok {
		t.Fatal("a reply waiting for its turn lost its place")
	}
	close(held)
}

func TestPlaceFreedWithoutReply(t *testing.T) {
	t.Parallel()
	p := newPlaces(1)
	answer, done, _ := p.take()
	answer(func() {})
	done()
	if _, _, ok := p.take(); !ok {
		t.Fatal("no place after the reply")
	}
	if _, _, ok := p.take(); ok {
		t.Fatal("done freed a second place")
	}
	_, done, _ = newPlaces(1).take()
	done()
	done()
}

// With 15 other places held, the serving goroutine is descheduled just after
// the reply is queued. Control: the place count is back to the 15 held, and a
// later request is served too.
func TestHostReplyFreesPlaceBeforeQueued(t *testing.T) {
	gate, queued := make(chan struct{}), make(chan struct{})
	var once sync.Once
	hook := func(f frame) {
		if f.Op == opA2A && f.RPC != nil && f.RPC.Method == "" && f.RPC.ID == "1" {
			once.Do(func() { close(queued); <-gate })
		}
	}
	queuedHook.Store(&hook)
	t.Cleanup(func() { queuedHook.Store(nil) })
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	w := newWorld(t)
	v := gather(t, w, 0)
	alice := w.players[0]
	key, err := alice.rt.ownerKey()
	if err != nil {
		t.Fatal(err)
	}
	w.host.rt.mu.Lock()
	l := w.host.rt.hosted[v.ID][keyHex(key)]
	w.host.rt.mu.Unlock()
	if l == nil {
		t.Fatal("no host link")
	}
	for range maxInflight - 1 {
		l.places.free <- struct{}{} // fifteen other live requests
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	first, err := alice.rt.callHost(ctx, v.ID, SendParams{})
	if err != nil {
		t.Fatal(err)
	}
	<-queued
	if first.Error == nil || first.Error.Data.Reason != sendInvalid {
		t.Fatalf("first = %+v", first)
	}
	second, err := alice.rt.callHost(ctx, v.ID, SendParams{})
	release()
	if err != nil {
		t.Fatal(err)
	}
	if second.Error == nil || second.Error.Data.Reason != sendInvalid {
		t.Fatalf("the request after a read reply = %+v; want invalid, not busy", second.Error)
	}
	eventually(t, "places back to the 15 held", func() bool { return len(l.places.free) == maxInflight-1 })
	third, err := alice.rt.callHost(ctx, v.ID, SendParams{})
	if err != nil || third.Error == nil || third.Error.Data.Reason != sendInvalid {
		t.Fatalf("control = %+v, %v", third, err)
	}
	// The bound holds: with all 16 held, a request is busy.
	l.places.free <- struct{}{}
	busy, err := alice.rt.callHost(ctx, v.ID, SendParams{})
	if err != nil || busy.Error == nil || busy.Error.Data.Reason != sendBusy {
		t.Fatalf("17th = %+v, %v", busy, err)
	}
}
