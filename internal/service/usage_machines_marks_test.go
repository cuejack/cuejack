package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/task"
)

func TestUsageMarksFit(t *testing.T) {
	t.Parallel()
	svc, _ := openTokenUsage(t)
	base := selfPart(t, svc, UsageByModel)
	full := func(n int64) UsageSum {
		k := KindSum{Tokens: &n}
		return UsageSum{Records: 1, Input: k, Output: k, CacheRead: k, CacheWrite: k, Reasoning: k}
	}
	a := *base.answer
	a.Groups = nil
	a.Total = UsageSum{}
	for i := range 200 {
		key := fmt.Sprintf("a%03d", i) + strings.Repeat("<", 50) + strings.Repeat("x", 74)
		g := UsageGroup{Key: key, UsageSum: full(math.MaxInt64)}
		a.Groups = append(a.Groups, g)
		a.Total.merge(g.UsageSum)
	}
	parts := []peerUsage{{machine: a.Machines[0], answer: &a}}
	for peer := range 16 {
		id := fmt.Sprintf("mch_%032x", peer+1)
		b := *base.answer
		b.Machines = append([]UsageMachine{}, base.answer.Machines...)
		b.Machines[0].ID = id
		b.Groups = nil
		b.Total = UsageSum{}
		for i := range 200 {
			key := fmt.Sprintf("z%02d%03d", peer, i) + strings.Repeat("<", 122)
			sum := full(math.MaxInt64)
			sum.Records = 8
			sum.UnknownRecords = map[string]int{"recovered": 1, "not_captured": 1, "absent": 1, "unreadable": 1, "cut": 1, "refused": 1, "unattributed": 1}
			for _, k := range sum.kinds() {
				k.Partial = true
			}
			g := UsageGroup{Key: key, UsageSum: sum}
			b.Groups = append(b.Groups, g)
			b.Total.merge(sum)
		}
		body, e := fitLinkUsage(&b, 200)
		if e != nil {
			t.Fatal(e)
		}
		decoded, e := readPeerUsage(body, id, federation.UsageQuery{By: UsageByModel, Limit: 200})
		if e != nil {
			t.Fatal(e)
		}
		if decoded.GroupsCut == nil {
			t.Fatalf("fixture peer did not cut: bytes=%d", len(body))
		}
		parts = append(parts, peerUsage{machine: decoded.Machines[0], answer: &decoded})
	}
	pre := UsageAnswer{By: UsageByModel}
	mergeUsage(&pre, parts)
	boundGroups(&pre, 200, UsageAnswerMax, usageSize)
	if usageSize(pre) > UsageAnswerMax {
		t.Fatal("unmarked control did not fit")
	}
	t.Logf("unmarked control bytes=%d", usageSize(pre))
	out := UsageAnswer{By: UsageByModel}
	mergeBounded(&out, parts, 200)
	var wire bytes.Buffer
	json.NewEncoder(&wire).Encode(out)
	t.Logf("groups=%d lacks=%d wire=%d max=%d cut=%+v", len(out.Groups), 0, wire.Len(), UsageAnswerMax, out.GroupsCut)
	if wire.Len() > UsageAnswerMax {
		t.Fatal("lacks was added after the last size bound")
	}
	// The mark is one boolean a group and one a machine: what it adds
	// is bounded, and it is in the size that chose the cut.
	marked, cutMachines := 0, 0
	for _, g := range out.Groups {
		if g.Lacking {
			marked++
			if !g.Input.Partial || !g.Reasoning.Partial {
				t.Fatalf("a lacking group is whole: %+v", g)
			}
		}
	}
	for _, m := range out.Machines {
		if m.GroupsCut {
			cutMachines++
		}
	}
	if marked != len(out.Groups) || marked != 200 || cutMachines != 16 || out.Rest == nil {
		t.Fatalf("%d of %d groups marked, %d machines cut", marked, len(out.Groups), cutMachines)
	}
	if add := wire.Len() - usageSize(pre); add > 15*marked+17*cutMachines {
		t.Fatalf("the marks add %d bytes", add)
	}
	// The local groups were whole before the mark, and the rest holds
	// only the peers' own sums: it is not marked by the mark.
	clean := UsageAnswer{By: UsageByModel}
	mergeBounded(&clean, parts[:1], 200)
	for _, g := range clean.Groups {
		if g.Lacking || g.Input.Partial {
			t.Fatalf("a group of one uncut machine is marked: %+v", g)
		}
	}
}

func TestUsageDecoderEquivalentForms(t *testing.T) {
	t.Parallel()
	svc, s := openTokenUsage(t)
	usageTurn(t, s, delegate(t, svc, "me", "one"), reported(row("model-<é", 30, 2)), false)
	raw, e := svc.LinkUsage(context.Background(), viewGrant, "1", UsageQuery{By: UsageByModel})
	if e != nil {
		t.Fatal(e)
	}
	id := machineID(t, s)
	q := federation.UsageQuery{By: UsageByModel}
	for name, body := range map[string][]byte{
		"normal":     raw,
		"whitespace": bytes.ReplaceAll(raw, []byte(","), []byte(",\n ")),
		"unicode":    bytes.ReplaceAll(raw, []byte("é"), []byte(`\u00e9`)),
		"html":       bytes.ReplaceAll(raw, []byte(`\u003c`), []byte("<")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, e := readPeerUsage(body, id, q); e != nil {
				t.Fatal(e)
			}
		})
	}
	var v any
	json.Unmarshal(raw, &v)
	reordered, _ := json.Marshal(v)
	if _, e := readPeerUsage(reordered, id, q); e != nil {
		t.Fatal("member order", e)
	}
	// Canonical required numbers have integer forms; omitempty zero members
	// and nil/empty optional lists are not emitted by this encoder.
	for name, body := range map[string][]byte{
		"float integer":  bytes.Replace(raw, []byte(`"records":1`), []byte(`"records":1.0`), 1),
		"optional zero":  bytes.Replace(raw, []byte(`"total":`), []byte(`"machine":"","total":`), 1),
		"optional empty": bytes.Replace(raw, []byte(`"total":`), []byte(`"groupsCut":null,"total":`), 1),
		"optional nil":   bytes.Replace(raw, []byte(`"total":`), []byte(`"rest":null,"total":`), 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, e := readPeerUsage(body, id, q); !errors.Is(e, errUsageUnreadable) {
				t.Fatalf("expected whole refusal, got %v", e)
			}
		})
	}
}

func TestUsageSnapshotExcludesKnownNewWork(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, store, m, h := viewWorkerFixture(t, true)
	early := "2020-01-01T00:00:00.000000000Z"
	since := "2021-01-01T00:00:00.000000000Z"
	// Both timestamps below are B's own clock, deliberately unlike A's now.
	snapshot := "2040-01-01T01:00:00.000000000Z"
	created := "2040-01-01T01:00:01.000000000Z"
	b := UsageAnswer{Since: since, NotCounted: []NotCounted{}, Machines: []UsageMachine{{ID: m.MachineID, State: UsageAnswered, History: h.Epoch, AsOf: snapshot, CapturedSince: early, ItemsSince: early, Coverage: UsageCoverageComplete, Ranges: usageRanges(since, "", early, early, true)}}}
	raw := linkUsageBody(b)
	peer, e := readPeerUsage(raw, m.MachineID, federation.UsageQuery{Since: since})
	if e != nil {
		t.Fatal(e)
	}
	// B took the snapshot above, then received/created a task, then A
	// committed its receipt, then A's own concurrent usage snapshot read it.
	f, _, e := store.CreateForward(ctx, m.PairingID, "o", "after-snapshot", task.ReceiptDelegate, strings.Repeat("d", 64), time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	spent := int64(40)
	taskUsage := &UsageAnswer{Total: UsageSum{Records: 1, Input: KindSum{Tokens: &spent}}}
	detail, _ := json.Marshal(TaskDetail{Task: Task{ID: "task_later", ContextID: "ctx_later", State: "completed", CreatedAt: created}, Usage: taskUsage})
	_, e = store.CommitControl(ctx, f.ID, task.Confirmed{TaskID: "task_later", ContextID: "ctx_later", Epoch: h.Epoch, Version: 1, Detail: detail}, nil)
	if e != nil {
		t.Fatal(e)
	}
	own, e := svc.localUsage(ctx, ledgerRead{sel: task.UsageSelection{Since: since}, now: time.Now(), machines: true, zone: utcZone})
	if e != nil {
		t.Fatal(e)
	}
	if len(own.NotCounted) != 1 || *own.NotCounted[0].Count != 1 {
		t.Fatal("local control", own.NotCounted)
	}
	out := UsageAnswer{Since: since}
	mergeBounded(&out, []peerUsage{{machine: own.Machines[0], answer: &own}, {machine: peer.Machines[0], answer: &peer}}, 0)
	rt, e := store.RemoteTaskOf(ctx, f.ID)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("peer asOf=%s stored peer detail=%s merged notCounted=%+v", snapshot, rt.Detail, out.NotCounted)
	// A fresh B snapshot actually containing the task is the control.
	fresh := peer
	fresh.Machines = append([]UsageMachine{}, peer.Machines...)
	fresh.Machines[0].AsOf = "2040-01-01T01:00:02.000000000Z"
	fresh.Total = taskUsage.Total
	control := UsageAnswer{Since: since}
	mergeBounded(&control, []peerUsage{{machine: own.Machines[0], answer: &own}, {machine: fresh.Machines[0], answer: &fresh}}, 0)
	if len(control.NotCounted) != 0 || tokensOf(control.Total.Input) != 40 {
		t.Fatal("fresh snapshot control", control)
	}
	if len(out.NotCounted) == 0 {
		t.Fatal("same history cleared known completed work whose peer creation time is after the peer snapshot")
	}
	if n := out.NotCounted[0]; *n.Count != 1 || n.Machine != m.MachineID || n.History != h.Epoch || n.Newest != "" || n.Untimed != 0 {
		t.Fatalf("the listed delegation = %+v", n)
	}
	if out.Machines[1].HistoryChanged {
		t.Fatal("a later task is not another history")
	}
	// A delegation whose reference has no creation time of the other
	// machine is never cleared, also by a later snapshot of the same
	// history; one with a time that does not parse is the same.
	g, _, e := store.CreateForward(ctx, m.PairingID, "o", "untimed", task.ReceiptDelegate, strings.Repeat("e", 64), time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := store.CommitControl(ctx, g.ID, task.Confirmed{TaskID: "task_untimed", ContextID: "ctx_untimed", Epoch: h.Epoch, Version: 1, Detail: json.RawMessage(`{"state":"working","createdAt":"soon"}`)}, nil); e != nil {
		t.Fatal(e)
	}
	own, e = svc.localUsage(ctx, ledgerRead{sel: task.UsageSelection{Since: since}, now: time.Now(), machines: true, zone: utcZone})
	if e != nil || len(own.NotCounted) != 1 || *own.NotCounted[0].Count != 2 || own.NotCounted[0].Untimed != 1 || own.NotCounted[0].Newest != created {
		t.Fatalf("a's own entry = %+v %v", own.NotCounted, e)
	}
	later := UsageAnswer{Since: since}
	mergeBounded(&later, []peerUsage{{machine: own.Machines[0], answer: &own}, {machine: fresh.Machines[0], answer: &fresh}}, 0)
	if len(later.NotCounted) != 1 || *later.NotCounted[0].Count != 1 {
		t.Fatalf("an untimed delegation was cleared: %+v", later.NotCounted)
	}
	// The newest is after the snapshot: the entry has one time, so all
	// of it stays listed for this read.
	before := UsageAnswer{Since: since}
	mergeBounded(&before, []peerUsage{{machine: own.Machines[0], answer: &own}, {machine: peer.Machines[0], answer: &peer}}, 0)
	if len(before.NotCounted) != 1 || *before.NotCounted[0].Count != 2 {
		t.Fatalf("the earlier snapshot: %+v", before.NotCounted)
	}
}
