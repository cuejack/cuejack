package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/wire"
)

// Files between paired machines (federation-files.md).

// upload stores data on d as an agent's upload, as the relay does, and
// returns its token.
func (d *fedDaemon) upload(t *testing.T, name string, data []byte) string {
	t.Helper()
	u, err := d.agent().Upload(context.Background(), name, data)
	if err != nil {
		t.Fatal(err)
	}
	return u.Token
}

// patterned is n bytes that differ by seed.
func patterned(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7) + seed
	}
	return b
}

func shaOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// copies are the bytes of d's read-only copies named name.
func (d *fedDaemon) copies(name string) [][]byte {
	paths, _ := filepath.Glob(filepath.Join(d.dir, files.Dir, "in", "*", name))
	var out [][]byte
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// hasCopy says whether d has one copy named name with exactly data.
func (d *fedDaemon) hasCopy(name string, data []byte) bool {
	c := d.copies(name)
	return len(c) == 1 && bytes.Equal(c[0], data)
}

// part is the length of d's part of a file, -1 for none.
func (d *fedDaemon) part(sha string) int64 {
	paths, _ := filepath.Glob(filepath.Join(d.dir, files.Dir, "part", "*-"+sha+"-*"))
	if len(paths) != 1 {
		return -1
	}
	info, err := os.Stat(paths[0])
	if err != nil {
		return -1
	}
	return info.Size()
}

// A delegate to another machine carries its files there before the
// request, and the report's files come back before its notice: each
// machine shows its own copies, never the other's paths. An exact repeat
// sends nothing again. B's pull gives only files of a live use of a report
// of the link's tasks; a file B no longer gives imports as removed.
func TestFederationDelegateFilesBothWays(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	out := bytes.Repeat([]byte("report output line\n"), 40000) // over one chunk
	outPath := filepath.Join(r.b.dir, "out.txt")
	if err := os.WriteFile(outPath, out, 0o600); err != nil {
		t.Fatal(err)
	}
	big := patterned(files.Chunk*2+files.Chunk/2, 1) // three chunks
	note := []byte("a short note")
	req := r.request("k1", "fake:report fake:files="+outPath)
	req.Files = []string{r.a.upload(t, "plot.bin", big), r.a.upload(t, "note.txt", note)}
	r.a.faults.setOn("", federation.FilesPushPath)
	tk, err := r.a.agent().Delegate(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if n := r.a.faults.count(); n != 4 {
		t.Fatalf("%d pushes, want 4 (three chunks and one)", n)
	}
	if !r.b.hasCopy("plot.bin", big) || !r.b.hasCopy("note.txt", note) {
		t.Fatalf("copies on b: %d %d", len(r.b.copies("plot.bin")), len(r.b.copies("note.txt")))
	}
	var n []service.Notice
	eventually(t, "the result notice on A", func() bool { n = r.a.pending("o1"); return len(n) > 0 })
	if n[0].Files == nil || len(n[0].Files.Items) != 1 || n[0].Files.Items[0].Name != "out.txt" ||
		!strings.HasPrefix(n[0].Files.Items[0].Path, r.a.dir) || !strings.Contains(n[0].Files.Note, "read-only, kept until 2") {
		t.Fatalf("result notice: %+v", n[0].Files)
	}
	if b, err := os.ReadFile(n[0].Files.Items[0].Path); err != nil || !bytes.Equal(b, out) {
		t.Fatalf("A's copy: %d bytes %v", len(b), err)
	}
	d, err := r.a.agent().Task(ctx, tk.ID, service.TaskQuery{Originator: "o1"})
	if err != nil || d.Report == nil || d.Report.Files == nil || d.Report.Files.Items[0].Path != n[0].Files.Items[0].Path {
		t.Fatalf("task on A: %+v %v", d.Report, err)
	}
	if d.BriefFiles == nil || len(d.BriefFiles.Items) != 2 || d.BriefFiles.Items[0].Path != "" || d.BriefFiles.Items[0].Name != "plot.bin" {
		t.Fatalf("A sees b's paths or no brief files: %+v", d.BriefFiles)
	}
	// An exact repeat finds its forward: nothing is pushed or sent again.
	req.Files = []string{r.a.upload(t, "plot.bin", big), r.a.upload(t, "note.txt", note)}
	r.a.faults.setOn("", federation.FilesHavePath)
	again, err := r.a.agent().Delegate(ctx, req)
	if err != nil || again.ID != tk.ID || r.a.faults.count() != 0 || len(r.b.tasks()) != 1 {
		t.Fatalf("repeat: %+v %v, %d have calls", again, err, r.a.faults.count())
	}
	// B gives only files of a live use of a report of the link's tasks.
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := c.FilesPull(ctx, h.RuntimeID, tk.ID, shaOf(out), files.Chunk, files.Chunk); err != nil || !bytes.Equal(b, out[files.Chunk:min(len(out), 2*files.Chunk)]) {
		t.Fatalf("pull: %d bytes %v", len(b), err)
	}
	for what, q := range map[string][2]string{"a brief file": {tk.ID, shaOf(note)}, "another task": {"task_other", shaOf(out)}} {
		_, err := c.FilesPull(ctx, h.RuntimeID, q[0], q[1], 0, files.Chunk)
		var se *federation.StatusError
		if !errors.As(err, &se) || se.Reason != federation.ReasonFilesMissing {
			t.Fatalf("pull of %s: %v", what, err)
		}
	}
	// A file whose use ended on B before A imported its notice imports as
	// removed, with why; the page is not blocked. A is blind to B's stream
	// while B ends it.
	other := filepath.Join(r.b.dir, "other.txt")
	if err := os.WriteFile(other, []byte("other output"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.faults.setBlind("", "")
	tk2, err := r.a.agent().Delegate(ctx, r.request("k2", "fake:report fake:files="+other))
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the second report on b", func() bool {
		d, err := r.b.owner().Task(ctx, tk2.ID, service.TaskQuery{})
		return err == nil && d.Report != nil
	})
	if _, err := r.b.owner().CloseContext(ctx, tk2.ContextID, service.OriginatorRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := r.b.svc.Load().SweepFiles(ctx); err != nil {
		t.Fatal(err)
	}
	r.a.faults.set("")
	eventually(t, "the second result on A", func() bool { n = r.a.pending("o1"); return len(n) > 1 })
	if f := n[1].Files; f == nil || len(f.Items) != 1 || f.Items[0].Path != "" || f.Items[0].Removed == "" {
		t.Fatalf("removed file: %+v", f)
	}
}

// A push cut after B wrote a chunk keeps what arrived: the call says how
// much and that nothing was sent; the repeat sends the rest only. A
// delegate whose reply is lost after B committed it settles by its key and
// pushes nothing again.
func TestFederationFilesCutAndResume(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	big := patterned(files.Chunk*2+files.Chunk/2, 2)
	req := r.request("k1", "with files")
	req.Files = []string{r.a.upload(t, "plot.bin", big)}
	r.a.faults.setOn("drop-reply", federation.FilesPushPath)
	_, err := r.a.agent().Delegate(ctx, req)
	// What B confirmed: the lost answer's chunk, read again.
	wantCode(t, err, service.Unavailable, "Machine b holds 524 KB of 1.3 MB of the files now. Nothing was sent")
	if n := len(r.b.tasks()); n != 0 || r.b.part(shaOf(big)) != files.Chunk {
		t.Fatalf("after the cut: %d tasks on b, part %d", n, r.b.part(shaOf(big)))
	}
	r.a.faults.setOn("", federation.FilesPushPath)
	req.Files = []string{r.a.upload(t, "plot.bin", big)}
	tk, err := r.a.agent().Delegate(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if n := r.a.faults.count(); n != 2 {
		t.Fatalf("%d pushes after the cut, want the 2 chunks left", n)
	}
	if !r.b.hasCopy("plot.bin", big) || r.b.part(shaOf(big)) != -1 {
		t.Fatalf("b: copy %d, part %d", len(r.b.copies("plot.bin")), r.b.part(shaOf(big)))
	}
	// A message to the task there carries its file the same way: pushed
	// before its forward is claimed.
	msg := []byte("a file for the message")
	if _, err := r.a.agent().Message(ctx, tk.ID, service.MessageRequest{Originator: "o1", Text: "see", Files: []string{r.a.upload(t, "msg.txt", msg)}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the message's file on b", func() bool { return r.b.hasCopy("msg.txt", msg) })
	// Cut after the effect: B committed, A lost the reply.
	r.a.faults.setBlind("drop-reply", federation.DelegatePath)
	req2 := r.request("k2", "more files")
	small := []byte("small file")
	req2.Files = []string{r.a.upload(t, "small.txt", small)}
	_, err = r.a.agent().Delegate(ctx, req2)
	wantCode(t, err, service.Unavailable, "may have reached machine b")
	r.a.faults.setOn("", federation.FilesPushPath)
	req2.Files = []string{r.a.upload(t, "small.txt", small)}
	var again service.Task
	untilKnown(t, "the settled delegate", func() error { again, err = r.a.agent().Delegate(ctx, req2); return err })
	if err != nil || again.ID == tk.ID || len(r.b.tasks()) != 2 || r.a.faults.count() != 0 || !r.b.hasCopy("small.txt", small) {
		t.Fatalf("settled: %+v %v, %d tasks on b, %d pushes", again, err, len(r.b.tasks()), r.a.faults.count())
	}
}

// B refuses a request whose files it does not hold, files_missing, and
// writes nothing: the same key commits once the files are there. An exact
// repeat returns its receipt first, also when B no longer holds the file.
func TestFederationFilesMissing(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("file b does not have yet")
	ref := federation.FileRef{Name: "f.txt", SHA256: shaOf(data), Size: int64(len(data))}
	key := "fwd_" + strings.Repeat("ab", 16)
	in := federation.Delegate{Key: key, Profile: "fake", Cwd: r.proj, Brief: "b", Worktree: &off, Files: []federation.FileRef{ref}}
	_, err = c.Delegate(ctx, h.RuntimeID, h.Epoch, in)
	var se *federation.StatusError
	if !errors.As(err, &se) || se.Reason != federation.ReasonFilesMissing || len(r.b.tasks()) != 0 {
		t.Fatalf("missing: %v, %d tasks", err, len(r.b.tasks()))
	}
	held, err := c.FilesHave(ctx, h.RuntimeID, h.Epoch, federation.FilesHave{Files: []federation.FileRef{ref}})
	if err != nil || held.Files[0].Complete || held.Files[0].Offset != 0 {
		t.Fatalf("have: %+v %v", held, err)
	}
	if got, err := c.FilesPush(ctx, h.RuntimeID, h.Epoch, ref, 0, data); err != nil || !got.Complete {
		t.Fatalf("push: %+v %v", got, err)
	}
	rc, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, in)
	if err != nil || rc.Outcome != federation.Committed || !r.b.hasCopy("f.txt", data) {
		t.Fatalf("after the push: %+v %v", rc, err)
	}
	// B loses the object (its copy stays): the exact repeat answers first.
	if err := os.Remove(filepath.Join(r.b.dir, files.Dir, "objects", ref.SHA256)); err != nil {
		t.Fatal(err)
	}
	again, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, in)
	if err != nil || again.Outcome != federation.Committed || again.Task.TaskID != rc.Task.TaskID {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	// A request of another key with that file is files_missing again.
	in.Key = "fwd_" + strings.Repeat("cd", 16)
	if _, err := c.Delegate(ctx, h.RuntimeID, h.Epoch, in); !errors.As(err, &se) || se.Reason != federation.ReasonFilesMissing {
		t.Fatalf("other key: %v", err)
	}
	// A message to the link's task with a file it does not hold either.
	_, err = c.Control(ctx, h.RuntimeID, h.Epoch, federation.Control{Key: "fwd_" + strings.Repeat("ef", 16), Kind: federation.ControlMessage,
		TaskID: rc.Task.TaskID, Text: "see", Files: []federation.FileRef{ref}})
	if !errors.As(err, &se) || se.Reason != federation.ReasonFilesMissing {
		t.Fatalf("message: %v", err)
	}
}

// A revoked grant pushes and asks nothing more: its part stays unused.
func TestFederationFilesRevokedGrant(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newFedRun(t)
	big := patterned(files.Chunk+10, 3)
	req := r.request("k1", "with files")
	req.Files = []string{r.a.upload(t, "plot.bin", big)}
	r.a.faults.setOn("drop-reply", federation.FilesPushPath)
	_, err := r.a.agent().Delegate(ctx, req)
	wantCode(t, err, service.Unavailable, "Nothing was sent")
	r.a.faults.set("")
	c := linkClient(t, r.a, r.b, r.m)
	h, err := c.Health(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.owner().RevokeMachine(ctx, "mini"); err != nil {
		t.Fatal(err)
	}
	ref := federation.FileRef{Name: "plot.bin", SHA256: shaOf(big), Size: int64(len(big))}
	if _, err := c.FilesPush(ctx, h.RuntimeID, h.Epoch, ref, files.Chunk, big[files.Chunk:]); status(err) != 401 {
		t.Fatalf("push after revoke: %v", err)
	}
	if _, err := c.FilesHave(ctx, h.RuntimeID, h.Epoch, federation.FilesHave{Files: []federation.FileRef{ref}}); status(err) != 401 {
		t.Fatalf("have after revoke: %v", err)
	}
	if _, err := c.FilesPull(ctx, h.RuntimeID, "task_x", ref.SHA256, 0, files.Chunk); status(err) != 401 {
		t.Fatalf("pull after revoke: %v", err)
	}
	req.Files = []string{r.a.upload(t, "plot.bin", big)}
	if _, err := r.a.agent().Delegate(ctx, req); err == nil {
		t.Fatal("a delegate after the revoke went")
	}
	if n := len(r.b.tasks()); n != 0 || r.b.part(ref.SHA256) != files.Chunk || len(r.b.copies("plot.bin")) != 0 {
		t.Fatalf("b: %d tasks, part %d", n, r.b.part(ref.SHA256))
	}
}

// A send with files while the other machine is down is held; the drain
// pushes the files, then the message, when it is back. A refusal
// files_missing puts it back in the queue, and the next pass sends it. An
// interrupt with files while it is down sends nothing.
func TestFederationSendFilesWhileAway(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newMsgRun(t)
	data := patterned(files.Chunk+100, 4)
	send := func(key, delivery string) (service.SendReceipt, error) {
		return r.a.svc.Load().Send(ctx, service.Agent, service.SendRequest{Originator: "claude:sa", To: r.hb, Text: "see the file", Key: key,
			Delivery: delivery, Files: []string{r.a.upload(t, "shot.bin", data)}})
	}
	r.b.halt()
	got, err := send("k1", "queue")
	if err != nil || got.Status != task.ForwardQueued || !strings.Contains(got.Note, "Cuejack sends its files, then it, to machine b") {
		t.Fatalf("held: %+v %v", got, err)
	}
	_, err = send("ki", "interrupt")
	wantCode(t, err, service.Unavailable, "Nothing was sent")
	// B is back, but refuses the request files_missing: it stays queued.
	r.a.faults.setOn("files-missing", federation.SendPath)
	r.b.start()
	eventually(t, "the files on b", func() bool {
		_, err := os.Stat(filepath.Join(r.b.dir, files.Dir, "objects", shaOf(data)))
		return err == nil
	})
	eventually(t, "the forward queued again", func() bool {
		got, err = send("k1", "queue")
		return err == nil && got.Status == task.ForwardQueued
	})
	if len(r.b.messageNotices("claude:sb")) != 0 {
		t.Fatal("a message reached b")
	}
	r.a.faults.set("")
	var m service.Notice
	eventually(t, "the message with its file on b", func() bool {
		_, _ = send("k1", "queue") // a repeat wakes the drain
		ns := r.b.messageNotices("claude:sb")
		if len(ns) == 1 {
			m = ns[0]
		}
		return len(ns) == 1
	})
	parts := m.Message.Parts
	if len(parts) != 2 || parts[1].File == nil || parts[1].File.Name != "shot.bin" || !strings.HasPrefix(parts[1].File.URI, "file://"+r.b.dir) {
		t.Fatalf("on b: %+v", parts)
	}
	if !r.b.hasCopy("shot.bin", data) {
		t.Fatalf("b's copy: %d", len(r.b.copies("shot.bin")))
	}
}

// A delegating Mac of the wire version before files (8) is refused before
// it reads B's stream: it can never import, nor acknowledge, a notice
// whose files it would ignore. The same Mac at this
// version imports it with its files.
func TestFederationOlderBuildGetsNoFilesNotice(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	a, b := newFedDaemon(t), newFedDaemon(t)
	b.execute()
	var older atomic.Bool
	base := a.opts.FederationTransport
	a.opts.FederationTransport = func(rt http.RoundTripper) http.RoundTripper {
		wrapped := base(rt)
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if older.Load() {
				r.Header.Set(federation.HeaderAPI, "8")
			}
			return wrapped.RoundTrip(r)
		})
	}
	r := runOf(t, a, b)
	if wire.Version < 9 {
		t.Fatalf("wire version %d: notices with files need 9", wire.Version)
	}
	out := filepath.Join(r.b.dir, "out.txt")
	if err := os.WriteFile(out, []byte("report output"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.faults.setBlind("", "")
	if _, err := r.a.agent().Delegate(ctx, r.request("k1", "fake:report fake:files="+out)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "b's notice", func() bool { e, _, _, _ := r.stream(); return e == 1 })
	older.Store(true)
	r.a.faults.set("")
	// The older build's own calls: B refuses each before it reads it.
	tr := roomTransport(t, r.b, r.m.Address, pairingKey(t, r.a, r.m).Private())
	c := federation.NewClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		req.Header.Set(federation.HeaderAPI, "8")
		return tr.RoundTrip(req)
	}), r.m.MachineID, r.a.list().Identity.MachineID)
	if _, err := c.Notices(ctx, "", "", 0, 0); status(err) != http.StatusUpgradeRequired {
		t.Fatalf("pull of the older build: %v", err)
	}
	if _, err := c.Ack(ctx, "", "", 1); status(err) != http.StatusUpgradeRequired {
		t.Fatalf("ack of the older build: %v", err)
	}
	time.Sleep(testenv.Scale(time.Second)) // A's worker pulls meanwhile
	if _, acked, imported, _ := r.stream(); acked != 0 || imported != 0 {
		t.Fatalf("the older build moved the stream: acked %d, imported %d", acked, imported)
	}
	older.Store(false)
	r.settled(t, 1)
	if n := r.a.pending("o1"); len(n) != 1 || n[0].Files == nil || n[0].Files.Items[0].Path == "" {
		t.Fatalf("after the update: %+v", n)
	}
}

// No room on A for a report's files: the notices before it are imported,
// it and those after it wait with the cursor before it and the bytes
// that arrived, and the owner's machine list says why and how much, also
// after the machine answered health reads. Room again, everything comes.
func TestFederationFilesWaitForRoom(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	out := filepath.Join(r.b.dir, "out.bin")
	data := patterned(files.Chunk+100, 5)
	if err := os.WriteFile(out, data, 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.faults.setBlind("", "")
	for i, brief := range []string{"fake:report first", "fake:report fake:files=" + out, "fake:report last"} {
		if _, err := r.a.agent().Delegate(ctx, r.request(fmt.Sprintf("k%d", i), brief)); err != nil {
			t.Fatal(err)
		}
		eventually(t, "b's notice", func() bool { e, _, _, _ := r.stream(); return e == int64(i+1) })
	}
	// A's files folder is full: a sparse filler of 1 GiB.
	filler := filepath.Join(r.a.dir, files.Dir, "tmp", "filler")
	f, err := os.Create(filler)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(files.Quota); err != nil {
		t.Fatal(err)
	}
	f.Close()
	r.a.faults.set("")
	var wait *service.FilesWait
	eventually(t, "the wait in machine list", func() bool {
		p := r.a.list().Paired
		if len(p) == 1 {
			wait = p[0].FilesWait
		}
		return wait != nil
	})
	if wait.Bytes != int64(len(data)) || !strings.Contains(wait.Text, "Files from machine b wait for room on this computer: they need 524 KB more") {
		t.Fatalf("wait: %+v", wait)
	}
	if _, _, imported, _ := r.stream(); imported != 1 {
		t.Fatalf("imported %d, want the notice before the wait", imported)
	}
	// Health reads go on meanwhile; the wait stays, and so does the cursor.
	time.Sleep(testenv.Scale(3 * time.Second))
	if p := r.a.list().Paired[0]; p.FilesWait == nil || p.NoticesImported != 1 {
		t.Fatalf("after health reads: %+v", p)
	}
	if err := os.Remove(filler); err != nil {
		t.Fatal(err)
	}
	r.settled(t, 3)
	if p := r.a.list().Paired[0]; p.FilesWait != nil {
		t.Fatalf("the wait stayed: %+v", p.FilesWait)
	}
	if !r.a.hasCopy("out.bin", data) {
		t.Fatalf("A's copy: %d", len(r.a.copies("out.bin")))
	}
}

// A wait for room is shown only while its pairing is active: removed
// during the wait, the pairing lists no wait.
func TestFederationFilesWaitEndsWithPairing(t *testing.T) {
	pairParallel(t)
	ctx := context.Background()
	r := newExecRun(t)
	out := filepath.Join(r.b.dir, "out.bin")
	if err := os.WriteFile(out, patterned(100, 7), 0o600); err != nil {
		t.Fatal(err)
	}
	r.a.faults.setBlind("", "")
	if _, err := r.a.agent().Delegate(ctx, r.request("k0", "fake:report fake:files="+out)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "b's notice", func() bool { e, _, _, _ := r.stream(); return e == 1 })
	filler := filepath.Join(r.a.dir, files.Dir, "tmp", "filler")
	f, err := os.Create(filler)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(filler)
	if err := f.Truncate(files.Quota); err != nil {
		t.Fatal(err)
	}
	f.Close()
	r.a.faults.set("")
	eventually(t, "the wait in machine list", func() bool {
		p := r.a.list().Paired
		return len(p) == 1 && p[0].FilesWait != nil
	})
	if _, err := r.a.owner().RemoveMachine(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if p := r.a.list().Paired; len(p) != 1 || p[0].State != "removed" || p[0].FilesWait != nil {
		t.Fatalf("after the removal: %+v", p)
	}
}
