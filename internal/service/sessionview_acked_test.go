package service

import (
	"context"
	"testing"

	"github.com/cuejack/cuejack/internal/task"
)

func TestSessionViewNoticeAcknowledgedAt(t *testing.T) {
	t.Parallel()
	e := digestSetup(t)
	ctx := context.Background()
	acked := e.reported("acked", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	gone := e.reported("gone", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	d1 := e.push()
	if err := e.store.DigestSent(ctx, d1.ID, d1.Sequence); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range d1.Notices {
		ids = append(ids, n.ID)
	}
	if _, err := e.svc.Ack(ctx, Agent, AckRequest{Originator: "pull:lead", IDs: ids}); err != nil {
		t.Fatal(err)
	}
	open := e.reported("open", task.ObservedReport{Outcome: "succeeded", Summary: "done"})
	d2 := e.push()
	if err := e.store.DigestSent(ctx, d2.ID, d2.Sequence); err != nil {
		t.Fatal(err)
	}
	var at string
	if err := e.rawScan(`SELECT acked_at FROM notices WHERE task_id=?`, []any{acked.ID}, &at); err != nil || at == "" {
		t.Fatal(at, err)
	}
	e.raw(`DELETE FROM notices WHERE task_id=?`, gone.ID)
	n := e.view("lead").Sessions[0].Notices
	if len(n) != 3 || n[0].Notice.TaskID != open.ID || n[0].AcknowledgedAt != "" ||
		n[1].Evidence != EvidenceGone || n[1].AcknowledgedAt != "" ||
		n[2].Notice.TaskID != acked.ID || n[2].AcknowledgedAt != at {
		t.Fatalf("%+v", n)
	}
}
