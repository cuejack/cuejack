package rc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/relay"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/usageview/viewtest"
)

// usageOwner answers the usage read of a rig from the synthetic record
// set (viewtest) and counts the reads. With hold, a read waits for its
// context's end and fails as the owner service does; fail, when set, is every read's error.
type usageOwner struct {
	rc.Owner
	reader *viewtest.Reader
	reads  atomic.Int32
	hold   bool
	fail   error
}

func (u *usageOwner) UsageZone(zone string) (string, *time.Location, error) {
	return u.reader.UsageZone(zone)
}

func (u *usageOwner) Usage(ctx context.Context, q service.UsageQuery) (service.UsageAnswer, error) {
	u.reads.Add(1)
	if u.hold {
		// As rc.OwnerService gives a read that its context ended.
		<-ctx.Done()
		return service.UsageAnswer{}, &service.Error{Code: service.Unavailable, Message: "The call ended before an answer."}
	}
	if u.fail != nil {
		return service.UsageAnswer{}, u.fail
	}
	return u.reader.Usage(ctx, q)
}

func (*usageOwner) HarnessName(key string) string { return plugins.DisplayName(key) }

// usageRig is a rig whose usage read is u's, at the synthetic set's time.
func usageRig(t *testing.T, u *usageOwner) (*rig, *peer) {
	t.Helper()
	if u.reader == nil {
		u.reader = &viewtest.Reader{Rows: viewtest.Base()}
	}
	r := newRigWith(t, rigOptions{owner: func(o rc.Owner) rc.Owner { u.Owner = o; return u }})
	rc.SetClock(r.server, func() time.Time { return viewtest.Now })
	p, _ := r.device("phone")
	return r, p
}

func errorOf(t *testing.T, body string) string {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &e); err != nil || e.Error == "" {
		t.Fatalf("no error envelope: %s", body)
	}
	return e.Error
}

func TestUsageViewDocument(t *testing.T) {
	t.Parallel()
	u := &usageOwner{}
	_, p := usageRig(t, u)
	for _, c := range []struct {
		args string
		sel  usageview.Selection
		seq  int64
	}{
		{`{"period":"today","by":"model","zone":"UTC","seq":7}`, usageview.Selection{Period: "today", By: "model", Zone: "UTC"}, 7},
		{`{"period":"30d","by":"machine","machine":"m_mini","zone":"UTC","seq":9007199254740992}`,
			usageview.Selection{Period: "30d", By: "machine", Machine: "m_mini", Zone: "UTC"}, 1 << 53},
		{`{"period":"range","from":"2026-10-24","to":"2026-11-06","by":"harness","zone":"UTC","seq":0}`,
			usageview.Selection{Period: "range", From: "2026-10-24", To: "2026-11-06", By: "harness", Zone: "UTC"}, 0},
	} {
		before := u.reads.Load()
		body := p.expect(c.args, "usage.view", c.args, 200)
		if n := u.reads.Load() - before; n != 1 {
			t.Fatalf("%s: %d reads, want one", c.args, n)
		}
		want, err := usageview.Read(context.Background(), &viewtest.Reader{Rows: viewtest.Base(), Names: plugins}, c.sel, c.seq, viewtest.Now)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := service.EncodeJSON(&b, want); err != nil {
			t.Fatal(err)
		}
		if body != b.String() {
			t.Fatalf("%s: the phone's document is not the owner's:\n%s\n%s", c.args, body, b.String())
		}
		var got usageview.View
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.Selection != c.sel || got.Seq != c.seq || got.Zone != "UTC" {
			t.Fatalf("%s: %+v %d %q %v", c.args, got.Selection, got.Seq, got.Zone, err)
		}
	}
}

func TestUsageViewChecksBeforeTheRead(t *testing.T) {
	t.Parallel()
	u := &usageOwner{}
	r, p := usageRig(t, u)
	for name, args := range map[string]string{
		"unknown field":   `{"period":"today","by":"model","zone":"UTC","seq":1,"device":"other"}`,
		"no zone":         `{"period":"today","by":"model","seq":1}`,
		"unknown zone":    `{"period":"today","by":"model","zone":"Mars/Olympus","seq":1}`,
		"no period":       `{"by":"model","zone":"UTC","seq":1}`,
		"bad period":      `{"period":"year","by":"model","zone":"UTC","seq":1}`,
		"bad grouping":    `{"period":"today","by":"task","zone":"UTC","seq":1}`,
		"range crossed":   `{"period":"range","from":"2026-11-06","to":"2026-10-24","by":"model","zone":"UTC","seq":1}`,
		"range too long":  `{"period":"range","from":"2026-07-01","to":"2026-11-06","by":"model","zone":"UTC","seq":1}`,
		"range in future": `{"period":"range","from":"2026-11-10","to":"2026-11-20","by":"model","zone":"UTC","seq":1}`,
		"negative seq":    `{"period":"today","by":"model","zone":"UTC","seq":-1}`,
		"seq over 2^53":   `{"period":"today","by":"model","zone":"UTC","seq":9007199254740993}`,
		"seq as text":     `{"period":"today","by":"model","zone":"UTC","seq":"1"}`,
	} {
		errorOf(t, p.expect(name, "usage.view", args, 400))
	}
	if n := u.reads.Load(); n != 0 {
		t.Fatalf("%d usage reads for refused asks", n)
	}
	// The real service refuses a zone name it does not know, and names
	// no other zone.
	real, phone := newRig(t), (*peer)(nil)
	phone, _ = real.device("phone")
	if msg := errorOf(t, phone.expect("real unknown zone", "usage.view", `{"period":"today","by":"model","zone":"Mars/Olympus","seq":1}`, 400)); !strings.Contains(msg, "zone") {
		t.Fatalf("unknown zone: %q", msg)
	}
	devices, err := r.svc.Devices(context.Background(), service.Owner)
	if err != nil || len(devices.Devices) != 1 {
		t.Fatal(devices, err)
	}
	if _, err := r.svc.RevokeDevice(context.Background(), service.Owner, devices.Devices[0].ID); err != nil {
		t.Fatal(err)
	}
	p.callID("usage.view", `{"period":"today","by":"model","zone":"UTC","seq":2}`)
	p.closed(relay.CloseRevoked)
	if n := u.reads.Load(); n != 0 {
		t.Fatalf("%d usage reads for a revoked device", n)
	}
}

func TestUsageViewFitsOneMessage(t *testing.T) {
	t.Parallel()
	if usageview.Max > rc.ReplyRoom {
		t.Fatalf("a view of %d bytes does not fit a reply's room of %d", usageview.Max, rc.ReplyRoom)
	}
	args, _ := json.Marshal(map[string]any{"period": "range", "from": viewtest.LargestSelection.From, "to": viewtest.LargestSelection.To, "by": "model", "zone": "UTC", "seq": 1 << 53})
	u := &usageOwner{reader: &viewtest.Reader{Edit: viewtest.Largest(128)}}
	_, p := usageRig(t, u)
	reply := p.call("usage.view", string(args))
	var v usageview.View
	if err := json.Unmarshal(reply.Body, &v); err != nil || reply.Status != 200 {
		t.Fatalf("%d %v", reply.Status, err)
	}
	if len(v.Groups) != 50 || v.Rest == nil || len(v.Days) != 90 || len(v.Spark) != 7 || len(v.Machines) != 17 || len(v.Away) != 16 || len(v.Figure.Reasons) != 3 {
		t.Fatalf("not the largest view: %d groups, %d days, %d machines", len(v.Groups), len(v.Days), len(v.Machines))
	}
	frame, err := reply.Encode()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the largest view: body %d bytes, reply message %d bytes of %d (the view's own bound: %d)", len(reply.Body), len(frame), relay.MaxMessage, usageview.Max)
	if len(frame) > relay.MaxMessage/4 {
		t.Fatalf("the largest view takes %d bytes of a message", len(frame))
	}
	// Keys that no ledger holds make a document over the view's bound.
	over := &usageOwner{reader: &viewtest.Reader{Edit: viewtest.Largest(4096)}}
	_, q := usageRig(t, over)
	reply = q.call("usage.view", string(args))
	if frame, err = reply.Encode(); err != nil || reply.Status != 503 || len(frame) > 1024 {
		t.Fatalf("over the bound: %d, %d bytes, %v", reply.Status, len(frame), err)
	}
	if msg := errorOf(t, string(reply.Body)); !strings.Contains(msg, "256 KiB") {
		t.Fatalf("over the bound: %q", msg)
	}
	if n := over.reads.Load(); n != 1 {
		t.Fatalf("%d reads", n)
	}
}

func TestUsageViewWaitBound(t *testing.T) {
	if rc.UsageViewWait >= 15*time.Second || rc.UsageViewWait <= 8*time.Second {
		t.Fatalf("the wait %s must cover the read's 8 s and end before the device's 15 s", rc.UsageViewWait)
	}
	defer rc.SetUsageWait(200 * time.Millisecond)()
	u := &usageOwner{hold: true}
	_, p := usageRig(t, u)
	start := time.Now()
	errorOf(t, p.expect("held", "usage.view", `{"period":"today","by":"model","zone":"UTC","seq":1}`, 503))
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the refusal took %s", d)
	}
	u.hold = false
	p.expect("after", "usage.view", `{"period":"today","by":"model","zone":"UTC","seq":2}`, 200)
}

func TestUsageViewNotSupportedIsTyped(t *testing.T) {
	t.Parallel()
	u := &usageOwner{fail: &service.Error{Code: service.NotFound, Message: "No paired machine has this name or id."}}
	r, p := usageRig(t, u)
	// What an older build does with the op: the channel's 404.
	if msg := errorOf(t, p.expect("older build", "usage.view.next", `{"period":"today","by":"model","zone":"UTC","seq":1}`, 404)); msg == "" {
		t.Fatal("no sentence")
	}
	if msg := errorOf(t, p.expect("unknown machine", "usage.view", `{"period":"today","by":"model","machine":"gone","zone":"UTC","seq":1}`, 400)); !strings.Contains(msg, "No paired machine") {
		t.Fatalf("unknown machine: %q", msg)
	}
	u.fail = &service.Error{Code: service.Unavailable, Message: "The usage read did not give the day series of the view."}
	errorOf(t, p.expect("failed read", "usage.view", `{"period":"today","by":"model","zone":"UTC","seq":2}`, 503))
	// The real service: an unknown machine is 400 too.
	_ = r
	real := newRig(t)
	phone, _ := real.device("phone")
	errorOf(t, phone.expect("real unknown machine", "usage.view", `{"period":"today","by":"model","machine":"mch_gone","zone":"UTC","seq":3}`, 400))
	phone.expect("real", "usage.view", `{"period":"7d","by":"model","machine":"this","zone":"Asia/Shanghai","seq":4}`, 200)
}
