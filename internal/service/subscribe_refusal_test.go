package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/harness/openai"
	"github.com/cuejack/cuejack/internal/host"
)

// A refused subscription says its cause: a target over the store's limit
// for an active handle is invalid and no handle refusal; a handle that
// left before the write is refused by the fence as a handle refusal, as
// the handle check refuses it.
func TestSubscribeRefusalCauses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	plugins, err := newRegistry(stubPlugin{}, openai.New())
	if err != nil {
		t.Fatal(err)
	}
	svc := New(openFresh(t), host.ProfilesConfig(plugins, []host.Profile{fixtureProfile}), plugins)
	g, err := svc.CreateGrant(ctx, Owner, GrantRequest{Name: "ChatGPT"})
	if err != nil {
		t.Fatal(err)
	}
	bind := BindRequest{Connection: "grant:" + g.ID, Grant: g.ID}
	j, err := svc.Join(ctx, Agent, JoinRequest{Client: "tool", Surface: SurfaceGeneric, Connection: bind.Connection, Grant: g.ID, Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	bind.Handle = j.Handle
	subscribe := func(target string) error {
		_, err := svc.Subscribe(ctx, Agent, SubscribeRequest{Bind: bind, ID: "sub_0123456789", Target: json.RawMessage(target), Expires: time.Now().Add(time.Hour)})
		return err
	}
	big, _ := json.Marshal(map[string]string{"url": "https://example.com/cb?" + strings.Repeat("&", 1400)})
	if len(big) <= 8192 {
		t.Fatalf("the target must be over the limit: %d", len(big))
	}
	err = subscribe(string(big))
	if e, ok := err.(*Error); !ok || e.Code != InvalidArgument || e.HandleRefused || e.Message != subscriptionMessages.invalid {
		t.Fatalf("oversized target: %#v", err)
	}
	if err := subscribe(`{"url":"https://example.com/cb"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Leave(ctx, Agent, bind); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{"write": subscribe(`{"url":"https://example.com/cb"}`), "check": func() error {
		_, err := svc.BindJoined(ctx, Agent, bind)
		return err
	}()} {
		if e, ok := err.(*Error); !ok || e.Code != Conflict || !e.HandleRefused {
			t.Errorf("%s, a handle that left: %#v", name, err)
		}
	}
}
