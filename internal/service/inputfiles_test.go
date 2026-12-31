package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// fileInputs are the synthetic plugins of the input tests whose sessions open
// files by their paths.
type (
	filePush struct{ inputPush }
	fileConv struct{ convFake }
)

func (filePush) InputFiles() {}
func (fileConv) InputFiles() {}

func fileRef(name string, data []byte) federation.FileRef {
	sum := sha256.Sum256(data)
	return federation.FileRef{Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
}

// sendFile gives data to the Mac as device in parts of part bytes.
func sendFile(t *testing.T, svc *Service, device, name string, data []byte, part int) federation.FileRef {
	t.Helper()
	f := fileRef(name, data)
	for at := 0; ; at += part {
		h, err := svc.DeviceFilesPush(context.Background(), Owner, device, f, int64(at), data[at:min(at+part, len(data))])
		if err != nil {
			t.Fatal(err)
		}
		if h.Complete {
			return f
		}
	}
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A push session gets one input with its files: the paths in the text, the
// picture as an image too. A repeat of the key gives nothing again, whatever the
// Mac holds then; another file under the key is a conflict; a picture alone goes.
func TestOwnerInputCarriesFiles(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, filePush{inputPush{sess}})
	fs := withFiles(t, store)
	ctx := context.Background()
	to := pushSession(t, store, "t1")
	pic := sendFile(t, svc, "dev_1", "photo-1.png", pngOf(t, 40, 30), 50)
	doc := sendFile(t, svc, "dev_1", "crash.log", []byte("line one\nline two\n"), 7)
	in := InputRequest{To: to, Text: "look", Key: "k1", Files: []federation.FileRef{pic, doc}}
	out, err := svc.SendInput(ctx, Owner, "", in)
	if err != nil || out.State != task.InputDelivered || len(out.Images) != 1 || out.Images[0].Width != 40 || out.Images[0].Height != 30 ||
		len(out.Files) != 1 || out.Files[0].Name != "crash.log" || out.Files[0].Path != "" {
		t.Fatalf("%+v %v", out, err)
	}
	picPath, docPath := fs.SharedPath(pic.SHA256, "photo-1.png"), fs.SharedPath(doc.SHA256, "crash.log")
	text := sess.givenText[0]
	if !strings.HasPrefix(text, "[From the user · 2 files]\n\nlook\n\nFiles (read-only") || !strings.Contains(text, picPath) || !strings.HasSuffix(text, docPath+" (18 bytes)") {
		t.Fatalf("text = %q", text)
	}
	if got := sess.givenImages[0]; len(got) != 1 || got[0] != picPath {
		t.Fatalf("images = %q", got)
	}
	if b, err := os.ReadFile(docPath); err != nil || string(b) != "line one\nline two\n" {
		t.Fatalf("the agent reads %q %v", b, err)
	}

	// The Mac may hold nothing more: the repeat is still the same input.
	svc.dropDeviceFiles(ctx, "dev_1")
	if again, err := svc.SendInput(ctx, Owner, "", in); err != nil || again.ID != out.ID || !again.Deduplicated || len(sess.given) != 1 || len(again.Images) != 1 {
		t.Fatalf("repeat = %+v %v, given %d", again, err, len(sess.given))
	}
	other := in
	other.Files = in.Files[:1]
	if _, err := svc.SendInput(ctx, Owner, "", other); CodeOf(err) != Conflict || errors.Is(err, ErrFilesMissing) {
		t.Fatal("other files under a used key", err)
	}

	alone := InputRequest{To: to, Key: "k2", Files: []federation.FileRef{pic}}
	out, err = svc.SendInput(ctx, Owner, "", alone)
	if err != nil || !strings.HasPrefix(sess.givenText[1], "[From the user · 1 file]\n\nFiles (") {
		t.Fatalf("%v %q", err, sess.givenText)
	}
	if _, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Key: "k3"}); CodeOf(err) != InvalidArgument {
		t.Fatal("an empty input", err)
	}
}

// No input without all its files, and none in a session that takes none.
func TestOwnerInputNeedsItsFiles(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, filePush{inputPush{sess}})
	withFiles(t, store)
	ctx := context.Background()
	to := pushSession(t, store, "t1")
	here := sendFile(t, svc, "dev_1", "a.txt", []byte("alpha"), 5)
	gone := fileRef("b.txt", []byte("beta"))
	in := InputRequest{To: to, Text: "both", Key: "k1", Files: []federation.FileRef{here, gone}}
	if _, err := svc.SendInput(ctx, Owner, "", in); !errors.Is(err, ErrFilesMissing) {
		t.Fatal(err)
	}
	if _, err := store.RepeatedInput(ctx, task.OwnerInput{Key: "k1", To: to}); !errors.Is(err, task.ErrNotFound) || len(sess.given) != 0 {
		t.Fatal("a part of the message was recorded", err)
	}
	sendFile(t, svc, "dev_1", "b.txt", []byte("beta"), 4)
	if out, err := svc.SendInput(ctx, Owner, "", in); err != nil || out.State != task.InputDelivered || out.Deduplicated {
		t.Fatal(out, err)
	}

	plain, store2 := openRoster(t, inputPush{sess})
	withFiles(t, store2)
	to = pushSession(t, store2, "t1")
	in = InputRequest{To: to, Text: "x", Key: "k", Files: []federation.FileRef{sendFile(t, plain, "dev_1", "a.txt", []byte("alpha"), 5)}}
	if _, err := plain.SendInput(ctx, Owner, "", in); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "takes no files") {
		t.Fatal(err)
	}
}

// A pull session's poll hands the text with the paths. The conversation shows the
// owner's own words with the pictures and files, before its item and in it, and
// each picture is read by its ref, in this session only. Never a part of a message:
// one with a changed file is not given.
func TestPulledInputShowsItsFiles(t *testing.T) {
	t.Parallel()
	f := fileConv{convFake{src: &convSource{}}}
	svc, store := openRoster(t, f)
	fs := withFiles(t, store)
	ctx := context.Background()
	w := WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: []byte(`{"path":"/t"}`)}
	if _, err := svc.RegisterWaiter(ctx, Agent, w); err != nil {
		t.Fatal(err)
	}
	a, err := store.CurrentAgent(ctx, "conv:s1")
	if err != nil {
		t.Fatal(err)
	}
	pic := sendFile(t, svc, "dev_1", "photo-1.png", pngOf(t, 40, 30), 1000)
	doc := sendFile(t, svc, "dev_1", "crash.log", []byte("log"), 3)
	in, err := svc.SendInput(ctx, Owner, "", InputRequest{To: a.Handle, Text: "see", Key: "k1", Files: []federation.FileRef{pic, doc}})
	if err != nil || in.State != task.InputRecorded {
		t.Fatal(in, err)
	}
	w.Inputs = true
	p, err := svc.Poll(ctx, Agent, w, time.Second)
	if err != nil || p.Input == nil || !strings.Contains(p.Input.Text, fs.SharedPath(pic.SHA256, "photo-1.png")) || !strings.Contains(p.Input.Text, fs.SharedPath(doc.SHA256, "crash.log")) {
		t.Fatalf("%+v %v", p.Input, err)
	}
	for _, o := range []string{"sending", "delivered"} {
		if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "conv:s1", Waiter: "w1", InputID: in.ID, Outcome: o}); err != nil {
			t.Fatal(err)
		}
	}
	tail := readConv(t, svc, ConversationRequest{Handle: a.Handle, Epoch: "e"})
	if len(tail.Inputs) != 1 || tail.Inputs[0].Text != "see" || len(tail.Inputs[0].Images) != 1 || len(tail.Inputs[0].Files) != 1 {
		t.Fatalf("open = %+v", tail.Inputs)
	}
	// As the harness keeps it: the whole text, and an image of its own.
	f.add(harness.ConversationItem{Kind: "user", Text: strings.SplitN(p.Input.Text, "\n\n", 2)[1], Input: &harness.OwnerInputMark{ID: in.ID},
		Images: []harness.ConversationImage{{Ref: "own"}}})
	tail = readConv(t, svc, ConversationRequest{Handle: a.Handle, Epoch: "e"})
	if len(tail.Items) != 1 || len(tail.Inputs) != 0 {
		t.Fatalf("%+v", tail)
	}
	it := tail.Items[0]
	if it.Text != "see" || it.InputKey != "k1" || len(it.Images) != 1 || it.Images[0].Ref != in.Images[0].Ref || it.Images[0].Width != 40 ||
		len(it.Files) != 1 || it.Files[0].Name != "crash.log" || it.Files[0].Size != 3 {
		t.Fatalf("item = %+v", it)
	}
	read := func(handle, ref string) (ConversationImageData, error) {
		return svc.ConversationImage(ctx, Owner, ConversationImageRequest{Handle: handle, Ref: ref, Longest: 512, MaxBytes: 1 << 20})
	}
	if d, err := read(a.Handle, it.Images[0].Ref); err != nil || d.Width != 40 || len(d.Data) == 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := read(a.Handle, inputImageRef+"fu_"+strings.Repeat("0", 24)); CodeOf(err) != NotFound {
		t.Fatal(err)
	}

	changed := fs.SharedPath(doc.SHA256, "crash.log")
	if err := os.Chmod(changed, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, []byte("LOG"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := store.InputByID(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.userInput(ctx, rec, true); !errors.Is(err, errInputFileLost) {
		t.Fatal(err)
	}
}

// An upload goes on from what the Mac has, in any later call. A part at another
// place writes nothing and answers the length; bytes that are not the file's are
// not taken; a full store refuses in the owner's words; a revoked device leaves
// nothing, and one device keeps no more than its bound.
func TestDeviceUploadResumesAndIsBounded(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, filePush{inputPush{&inputSession{}}})
	fs := withFiles(t, store)
	ctx := context.Background()
	en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("0123456789"), 1000)
	f := fileRef("a.bin", data)
	push := func(f federation.FileRef, at int, b []byte) (federation.FileHeld, error) {
		return svc.DeviceFilesPush(ctx, Owner, dev.ID, f, int64(at), b)
	}
	have := func(f federation.FileRef) federation.FileHeld {
		t.Helper()
		h, err := svc.DeviceFilesHave(ctx, Owner, dev.ID, federation.FilesHave{Files: []federation.FileRef{f}})
		if err != nil {
			t.Fatal(err)
		}
		return h.Files[0]
	}
	if h, err := push(f, 0, data[:4000]); err != nil || h.Offset != 4000 || h.Complete {
		t.Fatal(h, err)
	}
	if h, err := push(f, 8000, data[8000:]); err != nil || h.Offset != 4000 {
		t.Fatal("a part past the end was taken", h, err)
	}
	if h := have(f); h.Offset != 4000 || h.Complete {
		t.Fatal(h)
	}
	if h, err := push(f, 4000, data[4000:]); err != nil || !h.Complete {
		t.Fatal(h, err)
	}
	bad := fileRef("b.bin", data[:100])
	if _, err := push(bad, 0, bytes.Repeat([]byte("x"), 100)); CodeOf(err) != InvalidArgument {
		t.Fatal(err)
	}

	used, err := fs.Usage()
	if err != nil {
		t.Fatal(err)
	}
	fs.SetQuota(used)
	if _, err := push(bad, 0, data[:100]); CodeOf(err) != Unavailable || !strings.HasSuffix(err.Error(), ": the Mac has no space for files") {
		t.Fatal(err)
	}
	fs.SetQuota(files.Quota)

	// Uploads side by side: each counts at its whole size from its first part on, so
	// the oldest goes and the others can end.
	big := make([]federation.FileRef, 5)
	chunk := make([]byte, files.Chunk)
	for i := range big {
		big[i] = fileRef("big.bin", []byte{byte(i)})
		big[i].Size = files.MaxFileBytes
	}
	for at := 0; at < 7<<20; at += len(chunk) {
		for i := range big {
			if h, err := push(big[i], at, chunk); err != nil || (h.Offset == 0) != (i == 0 && at > 0) {
				t.Fatal(i, at, h, err)
			}
			if i == 0 && at == 0 {
				// The first is the oldest by a minute: two parts written in one tick
				// of a file system's clock have the same age, and either can go.
				parts, err := os.ReadDir(fs.Root() + "/part")
				if err != nil || len(parts) != 1 {
					t.Fatal(parts, err)
				}
				old := time.Now().Add(-time.Minute)
				if err := os.Chtimes(filepath.Join(fs.Root(), "part", parts[0].Name()), old, old); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if have(big[0]).Offset != 0 || have(big[1]).Offset != 7<<20 || have(big[4]).Offset != 7<<20 {
		t.Fatal("the bound of one device's parts", have(big[0]), have(big[1]), have(big[4]))
	}

	if _, err := svc.RevokeDevice(ctx, Owner, dev.ID); err != nil {
		t.Fatal(err)
	}
	if parts, err := os.ReadDir(fs.Root() + "/part"); err != nil || len(parts) != 0 {
		t.Fatal("a revoked device's parts stay", parts, err)
	}
	if err := svc.SweepFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if used, err := fs.Usage(); err != nil || used != 0 {
		t.Fatal("a revoked device's files stay", used, err)
	}
}

// A phone that pairs again with its saved key ends its earlier device, and with it that
// device's uploads, as a revocation does. The files of a message that is recorded stay.
func TestPairingAgainDropsTheOldUploads(t *testing.T) {
	t.Parallel()
	svc, store, _, to := pullSession(t)
	fs := store.Files()
	ctx := context.Background()
	pair := func() Device {
		t.Helper()
		en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
		if err != nil {
			t.Fatal(err)
		}
		dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	push := func(dev Device, name, whole, part string) federation.FileRef {
		t.Helper()
		f := fileRef(name, []byte(whole))
		if _, err := svc.DeviceFilesPush(ctx, Owner, dev.ID, f, 0, []byte(part)); err != nil {
			t.Fatal(err)
		}
		return f
	}
	have := func(dev Device, f federation.FileRef) int64 {
		t.Helper()
		h, err := svc.DeviceFilesHave(ctx, Owner, dev.ID, federation.FilesHave{Files: []federation.FileRef{f}})
		if err != nil {
			t.Fatal(err)
		}
		return h.Files[0].Offset
	}
	old := pair()
	sent := push(old, "sent", "sent", "sent")
	if _, err := svc.SendInput(ctx, Owner, old.ID, InputRequest{To: to, Text: "read this", Key: "k1", Files: []federation.FileRef{sent}}); err != nil {
		t.Fatal(err)
	}
	push(old, "whole", "abc", "abc")
	push(old, "part", "wxyz", "wxy")
	dev := pair()
	if parts, err := os.ReadDir(fs.Root() + "/part"); err != nil || len(parts) != 0 {
		t.Fatal("the earlier device's parts stay", parts, err)
	}
	if err := svc.SweepFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if used, err := fs.Usage(); err != nil || used != int64(len("sent")) {
		t.Fatal("what stays is not the recorded message's file", used, err)
	}
	if f := push(dev, "part", "wxyz", "wxy"); have(dev, f) != 3 {
		t.Fatal("the new device's part is gone")
	}
}

// The pairing is recorded before the uploads go: a file lock that stays busy costs
// neither the pairing nor its answer.
func TestPairingDoesNotWaitForTheFiles(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, filePush{inputPush{&inputSession{}}})
	fs := withFiles(t, store)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pair := func() Device {
		t.Helper()
		en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
		if err != nil {
			t.Fatal(err)
		}
		dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
		if err != nil {
			t.Fatal(err)
		}
		return dev
	}
	old := pair()
	if err := files.WithLock(ctx, filepath.Dir(fs.Root()), func() error {
		if dev := pair(); dev.ID == old.ID || ctx.Err() != nil {
			t.Error("no answer in the call's time", ctx.Err())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The files of a message that waits for its session stay however long it waits;
// their seven days start at the hand-over, and the agent is told that date.
func TestWaitingInputKeepsItsFiles(t *testing.T) {
	t.Parallel()
	svc, store, w, to := pullSession(t)
	fs := store.Files()
	ctx := context.Background()
	f := sendFile(t, svc, "dev_1", "a.txt", []byte("hello"), 5)
	in, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "read this", Key: "k1", Files: []federation.FileRef{f}})
	if err != nil || in.State != task.InputRecorded {
		t.Fatal(in, err)
	}
	svc.dropDeviceFiles(ctx, "dev_1")
	sweep := func(in time.Duration) int64 {
		t.Helper()
		n, err := store.EndFileUses(ctx, time.Now().Add(in))
		if err == nil {
			err = svc.SweepFiles(ctx)
		}
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	const day = 24 * time.Hour
	if n := sweep(30 * day); n != 0 {
		t.Fatal("a waiting message lost its files", n)
	}
	path := fs.SharedPath(f.SHA256, f.Name)
	p, err := svc.Poll(ctx, Agent, w, time.Second)
	if err != nil || p.Input == nil || !strings.Contains(p.Input.Text, path) ||
		!strings.Contains(p.Input.Text, "Files (read-only, kept until "+time.Now().Add(7*day).Format("2006-01-02")+"):\n") {
		t.Fatalf("%+v %v", p.Input, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "hello" {
		t.Fatal(string(b), err)
	}
	if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "conv:s1", Waiter: "w1", InputID: in.ID, Outcome: "sending"}); err != nil {
		t.Fatal(err)
	}
	if n := sweep(7*day - time.Minute); n != 0 {
		t.Fatal("ended before its seven days", n)
	}
	if n := sweep(7*day + time.Minute); n != 1 {
		t.Fatal("not ended after its seven days", n)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// A file that is gone at the hand-over refuses the whole message with a reason,
// and the next message goes; a file that cannot be read now says nothing: the
// message waits and goes later.
func TestNoMessageWithoutAFile(t *testing.T) {
	t.Parallel()
	svc, store, w, to := pullSession(t)
	fs := store.Files()
	ctx := context.Background()
	send := func(key, body string) (InputView, string) {
		t.Helper()
		f := sendFile(t, svc, "dev_1", key+".txt", []byte(body), 5)
		in, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "see " + key, Key: key, Files: []federation.FileRef{f}})
		if err != nil {
			t.Fatal(err)
		}
		return in, fs.SharedPath(f.SHA256, f.Name)
	}
	poll := func() *PollInput {
		t.Helper()
		p, err := svc.Poll(ctx, Agent, w, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p.Input
	}
	lost, lostPath := send("k1", "alpha")
	_, path := send("k2", "bravo")
	changeInputFile(t, lostPath)
	if err := os.Remove(fs.ObjectPath(fileRef("", []byte("alpha")).SHA256)); err != nil {
		t.Fatal(err)
	}
	dir := path[:strings.LastIndexByte(path, '/')]
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	if got := poll(); got != nil {
		t.Fatalf("given: %+v", got)
	}
	if v, err := svc.Input(ctx, Owner, lost.ID); err != nil || v.State != task.InputRefused || v.Reason != inputFileLost {
		t.Fatalf("%+v %v", v, err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if got := poll(); got == nil || !strings.Contains(got.Text, path) {
		t.Fatalf("after it can be read: %+v", got)
	}

	// The same for a push session.
	sess := &inputSession{}
	push, store2 := openRoster(t, filePush{inputPush{sess}})
	fs2 := withFiles(t, store2)
	to2 := pushSession(t, store2, "t1")
	f := sendFile(t, push, "dev_1", "a.txt", []byte("alpha"), 5)
	path = fs2.SharedPath(f.SHA256, f.Name)
	rec, release, err := push.linkFiles(ctx, []federation.FileRef{f})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, _, err := store2.RecordInput(ctx, task.OwnerInput{Key: "k1", To: to2, Text: "x", Files: rec}); err != nil {
		t.Fatal(err)
	}
	in := InputRequest{To: to2, Text: "x", Key: "k1", Files: []federation.FileRef{f}}
	dir = path[:strings.LastIndexByte(path, '/')]
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := push.SendInput(ctx, Owner, "", in); CodeOf(err) != Unavailable || len(sess.given) != 0 {
		t.Fatal(err, sess.given)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	changeInputFile(t, path)
	if err := os.Remove(fs2.ObjectPath(f.SHA256)); err != nil {
		t.Fatal(err)
	}
	if v, err := push.SendInput(ctx, Owner, "", in); err != nil || v.State != task.InputRefused || v.Reason != inputFileLost || len(sess.given) != 0 {
		t.Fatalf("%+v %v %v", v, err, sess.given)
	}
}

// changeInputFile puts other bytes at a shared path, as an agent can.
func changeInputFile(t *testing.T, path string) {
	t.Helper()
	dir := path[:strings.LastIndexByte(path, '/')]
	for _, err := range []error{os.Chmod(dir, 0o700), os.Remove(path), os.WriteFile(path, []byte("other"), 0o400), os.Chmod(dir, 0o500)} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// pullSession is a pull session that takes files, with its waiter's poll.
func pullSession(t *testing.T) (*Service, *task.Store, WaiterRequest, string) {
	t.Helper()
	svc, store := openRoster(t, fileConv{convFake{src: &convSource{}}})
	withFiles(t, store)
	w := WaiterRequest{Originator: "conv:s1", Waiter: "w1", Address: []byte(`{"path":"/t"}`)}
	if _, err := svc.RegisterWaiter(context.Background(), Agent, w); err != nil {
		t.Fatal(err)
	}
	a, err := store.CurrentAgent(context.Background(), "conv:s1")
	if err != nil {
		t.Fatal(err)
	}
	w.Inputs = true
	return svc, store, w, a.Handle
}

// The owner's text goes as it is written, also before files.
func TestFilesKeepTheOwnersText(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, filePush{inputPush{sess}})
	withFiles(t, store)
	to := pushSession(t, store, "t1")
	f := sendFile(t, svc, "dev_1", "report.txt", []byte("hello"), 5)
	const text = "\n\nread this\n"
	if out, err := svc.SendInput(t.Context(), Owner, "", InputRequest{To: to, Text: text, Key: "k", Files: []federation.FileRef{f}}); err != nil || out.State != task.InputDelivered {
		t.Fatal(out, err)
	}
	if _, rest, ok := harness.OwnerInputIn(sess.givenText[0]); !ok || !strings.HasPrefix(rest, text+"\n\nFiles (") {
		t.Fatalf("%q", rest)
	}
}

// The text of an owner input with files, in the form that Claude Code's row
// reads back: the plugin test "owner rows" imports the same table.
func TestInputTextFixture(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../../integrations/claude-code/notices/tests/fixtures/input-files.js")
	if err != nil {
		t.Fatal(err)
	}
	_, raw, ok := bytes.Cut(src, []byte("export default "))
	if !ok {
		t.Fatal("no export line")
	}
	var table struct {
		Until string
		Cases []struct {
			Name, Device, ID, Text, Given string
			Files                         []struct {
				Name, Path string
				Size       int64
			}
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) < 5 {
		t.Fatal(len(table.Cases), err)
	}
	until, err := time.ParseInLocation("2006-01-02", table.Until, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		var uses []task.FileUse
		for _, f := range c.Files {
			uses = append(uses, task.FileUse{Name: f.Name, Size: f.Size, Path: f.Path, OwnerKind: task.OwnerInputUse, EndsAt: until})
		}
		if got := InputText(task.OwnerInput{ID: c.ID, DeviceName: c.Device, Text: c.Text}, uses, c.ID == "", false); got != c.Given {
			t.Errorf("%s:\n%s\nwant:\n%s", c.Name, got, c.Given)
		}
	}
}

// What a paired phone that breaks the rules gets: each request is refused, or
// gives it nothing, and none leaves more than the device's bounds.
func TestDeviceUploadRefusals(t *testing.T) {
	t.Parallel()
	svc, store := openRoster(t, filePush{inputPush{&inputSession{}}})
	fs := withFiles(t, store)
	ctx := context.Background()
	to := pushSession(t, store, "t1")
	data := []byte("0123456789")
	f := fileRef("a.bin", data)
	push := func(dev string, f federation.FileRef, at int64, b []byte) (federation.FileHeld, error) {
		return svc.DeviceFilesPush(ctx, Owner, dev, f, at, b)
	}
	sized := func(n int64) federation.FileRef { g := f; g.Size = n; return g }
	refused := func(what string, err error) {
		t.Helper()
		if CodeOf(err) != InvalidArgument {
			t.Errorf("%s: %v", what, err)
		}
	}

	for _, sha := range []string{"", "../../etc/passwd", strings.Repeat("G", 64), strings.ToUpper(f.SHA256), f.SHA256 + "0", f.SHA256[:62] + "/x"} {
		_, err := push("dev_1", federation.FileRef{SHA256: sha, Size: 1}, 0, []byte("x"))
		refused("hash "+sha, err)
	}
	for _, n := range []int64{-1, files.MaxFileBytes + 1, 1 << 62} {
		_, err := push("dev_1", sized(n), 0, nil)
		refused("size", err)
	}
	// Past the end the caller gave, and an offset that overflows.
	for _, at := range []int64{-1, 5, 11, 1<<63 - 1} {
		_, err := push("dev_1", f, at, data)
		refused("a part past the end", err)
	}

	// A size that is too small: the bytes to it are not the file. Too large: it
	// is never whole. Then the right one goes.
	_, err := push("dev_1", sized(4), 0, data[:4])
	refused("too small", err)
	if h, err := push("dev_1", sized(20), 0, data); err != nil || h.Complete {
		t.Fatal("too large", h, err)
	}
	if h, err := push("dev_1", f, 0, data); err != nil || !h.Complete {
		t.Fatal("the right size", h, err)
	}
	svc.dropDeviceFiles(ctx, "dev_1")
	if err := svc.SweepFiles(ctx); err != nil {
		t.Fatal(err)
	}

	// Overlapping parts write nothing; bytes that are not the file's end it.
	if h, err := push("dev_1", f, 0, data[:6]); err != nil || h.Offset != 6 {
		t.Fatal(h, err)
	}
	for _, at := range []int64{0, 3, 5} {
		if h, err := push("dev_1", f, at, []byte("xxxx")); err != nil || h.Offset != 6 || h.Complete {
			t.Fatal("an overlap", at, h, err)
		}
	}
	// Another device does not reach that part, by the same hash.
	if h, err := push("dev_2", f, 6, data[6:]); err != nil || h.Offset != 0 || h.Complete {
		t.Fatal("another device's part", h, err)
	}
	in := InputRequest{To: to, Text: "x", Key: "k1", Files: []federation.FileRef{f}}
	if _, err := svc.SendInput(ctx, Owner, "", in); !errors.Is(err, ErrFilesMissing) {
		t.Fatal("a message with a part of a file", err)
	}
	_, err = push("dev_1", f, 6, []byte("xxxx"))
	refused("bytes of another file", err)
	if h, err := push("dev_1", f, 0, data); err != nil || !h.Complete {
		t.Fatal("after a wrong hash", h, err)
	}
	if b, err := os.ReadFile(fs.ObjectPath(f.SHA256)); err != nil || !bytes.Equal(b, data) {
		t.Fatal(b, err)
	}

	// Names are of the message, and none reaches the folder.
	for _, name := range []string{"", ".", "..", "../a", "a/b", "/etc/passwd", "a\x00b", "a\nb", "a\x1b[2J", strings.Repeat("a", 129), "a\xff"} {
		in.Files = []federation.FileRef{{Name: name, SHA256: f.SHA256, Size: f.Size}}
		_, err := svc.SendInput(ctx, Owner, "", in)
		refused("name "+name, err)
	}
	in.Files = nil
	for range files.MaxFiles + 1 {
		in.Files = append(in.Files, f)
	}
	_, err = svc.SendInput(ctx, Owner, "", in)
	refused("nine files", err)

	// Many uploads of one byte: the bound is a count too.
	svc.dropDeviceFiles(ctx, "dev_1")
	for i := range 3 * maxDeviceFiles {
		g := fileRef("", []byte{1, byte(i)})
		if _, err := push("dev_1", g, 0, []byte{1}); err != nil {
			t.Fatal(err)
		}
		if _, err := push("dev_1", fileRef("", []byte{2, byte(i)}), 0, []byte{2, byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
	parts, err := os.ReadDir(fs.Root() + "/part")
	if err != nil || len(parts) > maxDeviceFiles+1 { // and dev_2's own
		t.Fatal("unfinished uploads", len(parts), err)
	}
	svc.held.mu.Lock()
	held := len(svc.held.by)
	svc.held.mu.Unlock()
	if held > maxDeviceFiles {
		t.Fatal("whole files that no message names", held)
	}
}

// A picture whose header claims a huge size costs its bytes, not its pixels.
func TestPictureThatClaimsAHugeSize(t *testing.T) {
	t.Parallel()
	sess := &inputSession{}
	svc, store := openRoster(t, filePush{inputPush{sess}})
	withFiles(t, store)
	ctx := t.Context()
	to := pushSession(t, store, "t1")
	b := pngOf(t, 4, 4)
	binary.BigEndian.PutUint32(b[16:], 100_000)
	binary.BigEndian.PutUint32(b[20:], 100_000)
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	f := sendFile(t, svc, "dev_1", "huge.png", b, len(b))
	out, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Key: "k", Files: []federation.FileRef{f}})
	if err != nil || len(out.Images) != 1 || out.Images[0].Width != 100_000 {
		t.Fatalf("%+v %v", out, err)
	}
	d, err := svc.ConversationImage(ctx, Owner, ConversationImageRequest{Handle: to, Ref: out.Images[0].Ref, Longest: 512, MaxBytes: 1 << 20})
	if err != nil || !d.TooLarge || len(d.Data) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
}

// One device's messages that wait hold at most its bound of files.
func TestWaitingFilesAreBounded(t *testing.T) {
	t.Parallel()
	svc, _, w, to := pullSession(t)
	ctx := t.Context()
	en, err := svc.EnrollDevice(ctx, Owner, EnrollRequest{Name: "phone"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := svc.PairDevice(ctx, Owner, PairRequest{Code: en.Code, Key: strings.Repeat("ab", 32)})
	if err != nil {
		t.Fatal(err)
	}
	send := func(i int) error {
		data := bytes.Repeat([]byte{byte(i)}, files.MaxFileBytes)
		f := fileRef("big.bin", data)
		for at := 0; at < len(data); at += files.Chunk {
			if _, err := svc.DeviceFilesPush(ctx, Owner, dev.ID, f, int64(at), data[at:at+files.Chunk]); err != nil {
				t.Fatal(err)
			}
		}
		_, err := svc.SendInput(ctx, Owner, dev.ID, InputRequest{To: to, Text: "x", Key: string(rune('a' + i)), Files: []federation.FileRef{f}})
		return err
	}
	for i := range 4 {
		if err := send(i); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := send(4); CodeOf(err) != Conflict || !strings.Contains(err.Error(), "32 MB of files already wait") {
		t.Fatal(err)
	}
	p, err := svc.Poll(ctx, Agent, w, 0)
	if err != nil || p.Input == nil {
		t.Fatal(p, err)
	}
	if _, err := svc.InputReport(ctx, Agent, InputReportRequest{Originator: "conv:s1", Waiter: "w1", InputID: p.Input.ID, Outcome: "sending"}); err != nil {
		t.Fatal(err)
	}
	if err := send(4); err != nil {
		t.Fatal("after a session took one", err)
	}
}

// Waiting files of a session that the owner hid: its return within seven days
// brings the message back, else the message is refused with a reason.
func TestWaitingInputOfAHiddenSession(t *testing.T) {
	t.Parallel()
	svc, store, w, to := pullSession(t)
	ctx := t.Context()
	f := sendFile(t, svc, "dev_1", "a.txt", []byte("hello"), 5)
	in, err := svc.SendInput(ctx, Owner, "", InputRequest{To: to, Text: "x", Key: "k", Files: []federation.FileRef{f}})
	if err != nil {
		t.Fatal(err)
	}
	forget := func(days int, ended int64, state, reason string) {
		t.Helper()
		if _, err := svc.ForgetAgent(ctx, Owner, ForgetAgentRequest{Agent: to, Reason: "done"}); err != nil {
			t.Fatal(err)
		}
		n, err := store.EndFileUses(ctx, time.Now().Add(time.Duration(days)*24*time.Hour))
		if err != nil || n != ended {
			t.Fatal(n, err)
		}
		if got, err := svc.Input(ctx, Owner, in.ID); err != nil || got.State != state || got.Reason != reason {
			t.Fatal(got, err)
		}
	}
	forget(6, 0, task.InputRecorded, "")
	if err := store.ContactAgent(ctx, "conv:s1", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, err := store.EndFileUses(ctx, time.Now().Add(365*24*time.Hour)); err != nil || n != 0 {
		t.Fatal("a session that came back", n, err)
	}
	if p, err := svc.Poll(ctx, Agent, w, 0); err != nil || p.Input == nil {
		t.Fatal(p, err)
	}
	forget(8, 1, task.InputRefused, task.InputForgotten)
}
