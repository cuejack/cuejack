package task

import (
	"database/sql"
	"testing"
)

// A request's carried level is recorded on its task's chain root only by
// recordCarried, in the request's transaction after its effect: a newer
// revision replaces the level, an older one never restores an older level,
// a descendant names the root, and a context with a grant or without a
// carried level does not change (service-grants.md).
func TestRecordCarriedKeepsTheNewest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	root := f.delegate("root", "root", func(d *Delegate) { d.Origin = Origin{Risky: RiskyNever, AllMacs: true, Revision: 3} })
	child := f.delegate("child", "child", func(d *Delegate) { d.Origin = Origin{Context: root.ContextID} })
	plain := f.delegate("plain", "plain")
	record := func(c Carried) {
		t.Helper()
		if err := f.s.inTx(f.ctx, func(tx *sql.Tx) error { return recordCarried(f.ctx, tx, c) }); err != nil {
			t.Fatal(err)
		}
	}
	level := func(id string) Origin {
		t.Helper()
		o, err := f.s.ContextOrigin(f.ctx, f.get(id).ContextID)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	record(Carried{TaskID: child.ID, Risky: RiskyAsk, AllMacs: false, Revision: 5})
	if o := level(child.ID); o.Risky != RiskyAsk || o.AllMacs || o.Revision != 5 || o.Context != root.ContextID {
		t.Fatalf("after a newer request through the child: %+v", o)
	}
	record(Carried{TaskID: root.ID, Risky: RiskyNever, AllMacs: true, Revision: 4})
	if o := level(root.ID); o.Risky != RiskyAsk || o.Revision != 5 {
		t.Fatalf("an older request restored its level: %+v", o)
	}
	record(Carried{TaskID: plain.ID, Risky: RiskyNever, Revision: 9})
	if o := level(plain.ID); o.Risky != "" {
		t.Fatalf("a context without a carried level changed: %+v", o)
	}
}
