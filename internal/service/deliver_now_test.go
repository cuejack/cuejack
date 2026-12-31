package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/task"
)

// tellEnv is one pull originator with one executor task that runs.
type tellEnv struct {
	t     *testing.T
	svc   *Service
	store *task.Store
	ses   *session
	lead  string
	n     int
}

func tellSetup(t *testing.T) *tellEnv {
	t.Helper()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	h := peers(t, svc, names, map[string]string{"lead": "lead"})
	tk := delegate(t, svc, "pull:lead", "teller")
	return &tellEnv{t: t, svc: svc, store: store, ses: started(t, store, tk), lead: h["lead"]}
}

func (e *tellEnv) send(text string, ask bool) {
	e.t.Helper()
	e.n++
	to := e.lead
	if ask {
		to = ""
	}
	e.ses.add(task.Observation{Kind: task.ObsSend, AttemptID: e.ses.att, Send: &task.ObservedSend{SendID: fmt.Sprintf("s%d", e.n), To: to, Text: text, Ask: ask, At: task.Stamp(time.Now())}})
}

// deliver takes one automatic delivery on route and acknowledges it,
// returning its notices.
func (e *tellEnv) deliver(route string) []task.Notice {
	e.t.Helper()
	ctx := context.Background()
	switch route {
	case "push":
		d, err := e.store.BeginDigest(ctx, "pull:lead", "pull", task.DigestOptions{Fit: delivery.Tools(nil).Fit})
		if err != nil || d == nil {
			if err != nil {
				e.t.Fatal(err)
			}
			return nil
		}
		if _, _, err := e.store.DeliverDigest(ctx, "pull:lead", d.ID, ""); err != nil {
			e.t.Fatal(err)
		}
		return d.Notices
	case "hook":
		d, err := e.store.HandDigest(ctx, "pull:lead", "pull", "turn", task.DigestOptions{Fit: delivery.Tools(nil).Fit})
		if err != nil {
			e.t.Fatal(err)
		}
		if d == nil {
			return nil
		}
		return d.Notices
	}
	p, err := e.svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:lead", Waiter: "wlead"}, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	refs := make([]task.NoticeRef, len(p.Notices))
	out := make([]task.Notice, len(p.Notices))
	for i, n := range p.Notices {
		refs[i] = task.NoticeRef{ID: n.ID, RouteVersion: n.RouteVersion}
		out[i] = task.Notice{ID: n.ID, Kind: n.Kind}
		if n.Message != nil {
			out[i].Message = &task.PeerMessage{ID: n.Message.MessageID, AskTask: n.Message.Metadata.AskTask}
		}
	}
	if len(refs) > 0 {
		if err := e.store.Ack(ctx, "pull:lead", refs); err != nil {
			e.t.Fatal(err)
		}
	}
	return out
}

func TestExecutorTellGoesOnEveryRoute(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"push", "hook", "poll"} {
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			e := tellSetup(t)
			e.send("information", false)
			got := e.deliver(route)
			if len(got) != 1 || got[0].Kind != task.NoticeMessage || got[0].Message == nil || got[0].Message.AskTask != "" {
				t.Fatalf("%s: %+v", route, got)
			}
			if again := e.deliver(route); len(again) != 0 {
				t.Fatalf("%s again: %+v", route, again)
			}
		})
	}
}

func TestNoNotificationMode(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, store := openRoster(t, pullFake{names: names})
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"sender": "lead", "receiver": "worker"})
	receipt, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:sender", To: h["receiver"], Text: "information", Delivery: task.DeliveryQueue})
	if err != nil {
		t.Fatal(err)
	}
	poll, err := svc.Poll(ctx, Agent, WaiterRequest{Originator: "pull:receiver", Waiter: "wreceiver"}, 0)
	if err != nil || len(poll.Notices) != 1 || poll.Notices[0].Message.MessageID != receipt.MessageID || strings.Contains(poll.Text, "Routine") {
		t.Fatal(poll, err)
	}
	view, err := svc.OwnerSettings(ctx, Owner)
	if _, ok := view.Fields["notificationMode"]; err != nil || ok {
		t.Fatal(view, err)
	}
	_ = store
}

func TestSettingsUpdateWakesDelivery(t *testing.T) {
	t.Parallel()
	svc, store := open(t)
	ctx := context.Background()
	wake, stop := store.Wake(task.WakeDelivery)
	defer stop()
	cur, _ := svc.Settings(ctx, Owner)
	if _, err := svc.UpdateSettings(ctx, Owner, SettingsPatch{Revision: &cur.Revision, Orbit: new(false)}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wake:
	default:
		t.Fatal("a settings update did not wake automatic selection")
	}
}
