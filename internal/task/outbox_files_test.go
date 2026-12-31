package task

import (
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A message to another machine's task that may still go keeps its files
// on this machine (its request names them) until it leaves the queue; a
// send's copy keeps its own uses, 7 days.
func TestHeldMessageKeepsItsFiles(t *testing.T) {
	t.Parallel()
	i := newImportFixture(t)
	fs, err := files.Open(testenv.StateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	i.s.SetFiles(fs)
	o, hold, err := fs.Ingest(i.ctx, "a.txt", strings.NewReader("held bytes"))
	if err != nil {
		t.Fatal(err)
	}
	hold.Release()
	c, _, err := i.s.CreateControl(i.ctx, ForwardIn{PairingID: "pai_one1", Originator: "o", Kind: ReceiptMessage, Key: "km", Digest: strings.Repeat("9", 64),
		TaskID: "task_b1", Epoch: i.epoch, Request: `{"text":"see","files":[{"name":"a.txt","sha256":"` + o.SHA256 + `","size":10}]}`}, time.Minute)
	if err != nil || c.State != ForwardQueued {
		t.Fatalf("message: %+v %v", c, err)
	}
	collect := func() {
		t.Helper()
		if _, err := fs.Collect(func() (map[string]bool, error) { return i.s.LiveFiles(i.ctx) }); err != nil {
			t.Fatal(err)
		}
	}
	collect()
	if !stored(fs, o.SHA256) {
		t.Fatal("a queued message's file went")
	}
	if _, err := i.s.ExpireForwards(i.ctx, time.Now().Add(Hold+time.Minute)); err != nil {
		t.Fatal(err)
	}
	collect()
	if stored(fs, o.SHA256) {
		t.Fatal("a refused message's file stayed")
	}
	// A send's copy: its own use, 7 days, keeps the bytes.
	o2, hold2, err := fs.Ingest(i.ctx, "b.txt", strings.NewReader("sent bytes"))
	if err != nil {
		t.Fatal(err)
	}
	in := i.copyIn(i.peer("sa"), "k1", DeliveryQueue, "")
	in.Files = []File{{Name: "b.txt", SHA256: o2.SHA256, Size: o2.Size, Media: o2.Media, Path: o2.Path}}
	m, _, _, err := i.s.SendRemote(i.ctx, in, "pai_one1", "claude:sa", strings.Repeat("d", 64), true, Origin{})
	hold2.Release()
	if err != nil {
		t.Fatal(err)
	}
	uses, err := i.s.Uses(i.ctx, OwnerPeer, m.ID)
	if err != nil || len(uses[m.ID]) != 1 || !uses[m.ID][0].Live() || uses[m.ID][0].EndsAt.IsZero() {
		t.Fatalf("copy uses: %+v %v", uses, err)
	}
	collect()
	if !stored(fs, o2.SHA256) {
		t.Fatal("a sent copy's file went")
	}
}
