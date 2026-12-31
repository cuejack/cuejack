package service

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/delivery"
	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/testenv"
)

func withFiles(t *testing.T, s *task.Store) *files.Store {
	t.Helper()
	fs, err := files.Open(testenv.StateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	s.SetFiles(fs)
	return fs
}

func uploadFile(t *testing.T, svc *Service, name, content string) string {
	t.Helper()
	u, err := svc.Upload(context.Background(), Agent, name, strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	return u.Token
}

// The daemon takes bytes, never a path (I10): a request that names a
// path, or a token it does not hold, is refused and records nothing; the
// caps hold again at the daemon.
func TestDaemonRefusesPathsAndChecksCaps(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	secret, err := os.CreateTemp(t.TempDir(), "secret")
	if err != nil {
		t.Fatal(err)
	}
	secret.WriteString("do not read")
	secret.Close()
	in := DelegateRequest{Originator: "orig", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool)}
	for name, c := range map[string]struct {
		files []string
		want  string
	}{
		"path":    {[]string{secret.Name()}, "Cuejack's local MCP server or CLI reads"},
		"expired": {[]string{UploadPrefix + "00"}, "uploaded more than 10 minutes ago"},
		"nine":    {[]string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}, "at most 8 files"},
	} {
		in.Files = c.files
		if _, err := svc.Delegate(ctx, Agent, in); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "Nothing was sent.") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if list, _, err := s.List(ctx, task.TaskFilter{Originator: "orig"}); err != nil || len(list) != 0 {
		t.Fatalf("a refused request recorded a task: %+v %v", list, err)
	}
	if _, err := svc.Upload(ctx, Agent, "big", bytes.NewReader(make([]byte, files.MaxFileBytes+1))); CodeOf(err) != InvalidArgument {
		t.Fatalf("over 8 MiB: %v", err)
	}
	full := bytes.Repeat([]byte("a"), files.MaxFileBytes)
	var tokens []string
	for i := range 3 {
		full[0] = byte('a' + i)
		u, err := svc.Upload(ctx, Agent, "full.bin", bytes.NewReader(full))
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, u.Token)
	}
	in.Files = tokens
	if _, err := svc.Delegate(ctx, Agent, in); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "over 16 MiB together") {
		t.Fatalf("over 16 MiB: %v", err)
	}
	used, err := fs.Usage()
	if err != nil {
		t.Fatal(err)
	}
	fs.SetQuota(used + 100)
	if _, err := svc.Upload(ctx, Agent, "more.txt", strings.NewReader(strings.Repeat("x", 200))); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "1 GiB") {
		t.Fatalf("over the quota: %v", err)
	}
}

// At a full budget an exact repeat of a request with files returns the
// original, and the same bytes upload again (an object that exists takes
// no room); only new bytes are refused, before a token, recording nothing.
func TestRepeatAtCapacity(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	tok := uploadFile(t, svc, "a.txt", "alpha")
	used, err := fs.Usage()
	if err != nil {
		t.Fatal(err)
	}
	fs.SetQuota(used) // full: a use takes no room
	in := DelegateRequest{Originator: "orig", Key: "k1", Profile: "fake", Brief: "b", Cwd: t.TempDir(), Worktree: new(bool), Files: []string{tok}}
	first, err := svc.Delegate(ctx, Agent, in)
	if err != nil {
		t.Fatal(err)
	}
	again, err := svc.Delegate(ctx, Agent, in)
	if err != nil || again.ID != first.ID {
		t.Fatalf("the repeat at capacity = %+v %v, want %s", again, err, first.ID)
	}
	if _, err := svc.Upload(ctx, Agent, "a.txt", strings.NewReader("alpha")); err != nil {
		t.Fatalf("the same bytes at capacity: %v", err)
	}
	if _, err := svc.Upload(ctx, Agent, "b.txt", strings.NewReader("beta")); CodeOf(err) != InvalidArgument || !strings.Contains(err.Error(), "1 GiB") || !strings.Contains(err.Error(), "Nothing was sent") {
		t.Fatalf("new bytes over the quota: %v", err)
	}
	if after, err := fs.Usage(); err != nil || after != used {
		t.Fatalf("usage after the refusal = %d %v, want %d", after, err, used)
	}
}

// The periodic sweep releases an abandoned upload's token past its TTL,
// so its object goes with no later upload.
func TestSweepReleasesExpiredUploads(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	tok := uploadFile(t, svc, "a.txt", "alpha")
	// An object another machine pushed is held the same way.
	o, hold, err := fs.Ingest(ctx, "b.txt", strings.NewReader("beta"))
	if err != nil {
		t.Fatal(err)
	}
	key := receivedKey(o.SHA256)
	svc.held.keep(key, task.File{}, hold)
	if _, _, err := svc.filesIn([]string{key}); CodeOf(err) != InvalidArgument {
		t.Fatalf("a pushed object's key as a token: %v", err)
	}
	if err := svc.SweepFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if used, err := fs.Usage(); err != nil || used != 9 {
		t.Fatalf("usage before their time = %d %v", used, err)
	}
	svc.held.mu.Lock()
	for _, k := range []string{tok, key} {
		u := svc.held.by[k]
		u.at = time.Now().Add(-2 * UploadTTL)
		svc.held.by[k] = u
	}
	svc.held.mu.Unlock()
	if err := svc.SweepFiles(ctx); err != nil {
		t.Fatal(err)
	}
	if used, err := fs.Usage(); err != nil || used != 0 {
		t.Fatalf("usage after the sweep = %d %v", used, err)
	}
}

// A peer message's files are A2A file parts after its text: the
// recipient's carry its copy as a file URI, and the note says when they go.
func TestPeerMessageFileParts(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	withFiles(t, s)
	ctx := context.Background()
	h := peers(t, svc, names, map[string]string{"s1": "lead", "s2": "review-bot"})
	tok := uploadFile(t, svc, "shot.png", "\x89PNG\r\n\x1a\nfake")
	r, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "review-bot", Text: "see", Files: []string{tok}})
	if err != nil {
		t.Fatal(err)
	}
	n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:s2"})
	if err != nil || len(n.Notices) != 1 {
		t.Fatal(n, err)
	}
	m := n.Notices[0].Message
	if len(m.Parts) != 2 || m.Parts[0].Kind != "text" || m.Parts[1].Kind != "file" || m.Parts[1].File.Name != "shot.png" ||
		m.Parts[1].File.MimeType != "image/png" || !strings.HasPrefix(m.Parts[1].File.URI, "file:///") || !strings.Contains(m.Metadata.FilesNote, "read-only, kept until 2") {
		t.Fatalf("%+v %+v", m.Parts, m.Metadata)
	}
	// A repeat by key with the same file returns the original.
	tok2 := uploadFile(t, svc, "shot.png", "\x89PNG\r\n\x1a\nfake")
	again, err := svc.Send(ctx, Agent, SendRequest{Originator: "pull:s1", To: "review-bot", Text: "see", Files: []string{tok2}, Key: r.Key})
	if err != nil || again.MessageID != r.MessageID {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	_ = h
}

// A token uploaded before an agent changed the file needs no check of its
// own: the message is accepted, an exact repeat answers it, and its
// recipient is told at each read that the file is gone, never given its path.
func TestSessionIsToldOfAChangedFile(t *testing.T) {
	t.Parallel()
	names := &sync.Map{}
	svc, s := openRoster(t, pullFake{names: names})
	withFiles(t, s)
	ctx := context.Background()
	peers(t, svc, names, map[string]string{"s1": "lead", "s2": "review-bot"})
	first := uploadFile(t, svc, "a.txt", "right")
	fs, release, err := svc.filesIn([]string{first})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	in := SendRequest{Originator: "pull:s1", To: "review-bot", Text: "see", Key: "one", Files: []string{uploadFile(t, svc, "second.txt", "right")}}
	if err := os.Chmod(fs[0].Path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fs[0].Path, []byte("wrong"), 0o600); err != nil {
		t.Fatal(err)
	}
	sent, err := svc.Send(ctx, Agent, in)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := svc.Send(ctx, Agent, in); err != nil || again.MessageID != sent.MessageID {
		t.Fatalf("the repeat: %+v %v", again, err)
	}
	for range 2 {
		n, err := svc.Notices(ctx, Agent, NoticesRequest{Originator: "pull:s2"})
		if err != nil || len(n.Notices) != 1 {
			t.Fatal(n, err)
		}
		if p := n.Notices[0].Message.Parts; len(p) != 2 || p[0].Text != "see" || p[1].File.URI != "" || p[1].File.Removed != "the file was lost or changed" {
			t.Fatalf("parts = %+v", p)
		}
	}
	uses, err := s.Uses(ctx, task.OwnerPeer, sent.MessageID)
	if err != nil || uses[sent.MessageID][0].EndedWhy != task.EndedMissing {
		t.Fatalf("recorded = %+v %v", uses, err)
	}
}

// A swarm's public result shows the finalizer's files, found by the
// published attempt before its id is hidden: in the caller's task view,
// its result notice and the digest line that notice makes.
func TestSwarmResultShowsTheFinalizerFiles(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	o, hold, err := fs.Ingest(context.Background(), "notes.txt", strings.NewReader("final notes"))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Release()
	p, ses, a := runningFinalizer(t, svc, s, "sw")
	if err := s.Import(ctx, ses, 2, 4, []task.Observation{
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done",
			Files: []task.File{{Name: "notes.txt", SHA256: o.SHA256, Size: o.Size, Media: o.Media, Path: o.Path}}}},
		{Kind: task.ObsTurnEnd, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	d, err := svc.Task(ctx, Agent, p.ID, TaskQuery{Originator: "me"})
	if err != nil || d.Report == nil || d.Report.AttemptID != "" || d.Report.Files == nil || len(d.Report.Files.Items) != 1 ||
		d.Report.Files.Items[0].Name != "notes.txt" || d.Report.Files.Items[0].Path == "" {
		t.Fatalf("caller's report = %+v %v", d.Report, err)
	}
	ns, err := s.Notices(ctx, "me", nil)
	if err != nil {
		t.Fatal(err)
	}
	var line string
	for _, n := range ns {
		if n.Kind == task.NoticeResult && n.LocalTaskID == p.ID {
			line = delivery.FileLines(n)
		}
	}
	if !strings.Contains(line, "notes.txt") {
		t.Fatalf("the result notice's digest lines = %q, notices %+v", line, ns)
	}
}

// fileResult gives originator "me" a swarm's result notice with one file.
func fileResult(t *testing.T, svc *Service, s *task.Store, fs *files.Store) files.Object {
	t.Helper()
	o, hold, err := fs.Ingest(context.Background(), "notes.txt", strings.NewReader("final notes"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hold.Release)
	_, ses, a := runningFinalizer(t, svc, s, "sw")
	if err := s.Import(context.Background(), ses, 2, 4, []task.Observation{
		{Kind: task.ObsReport, AttemptID: a.ID, Report: &task.ObservedReport{Outcome: "succeeded", Summary: "done",
			Files: []task.File{{Name: "notes.txt", SHA256: o.SHA256, Size: o.Size, Media: o.Media, Path: o.Path}}}},
		{Kind: task.ObsTurnEnd, Turn: 1}}); err != nil {
		t.Fatal(err)
	}
	return o
}

// A poll reads no file under the streams' lock, which every caller's poll,
// stream and subscription shares.
func TestPollReadsFilesOutsideTheLock(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	dir := filepath.Dir(fileResult(t, svc, s, fs).Path)
	if err := os.Chmod(dir, 0); err != nil { // so the check of the file logs
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o500)
	checked := false
	fs.SetLog(func(string, ...any) {
		checked = true
		if !svc.streams.mu.TryLock() {
			t.Error("the file is read under the streams' lock")
			return
		}
		svc.streams.mu.Unlock()
	})
	start, err := svc.PollEvents(ctx, Agent, EventsPollRequest{Originator: "me", Max: 4, FromNow: true})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := svc.PollEvents(ctx, Agent, EventsPollRequest{Originator: "me", Epoch: start.Epoch, Max: 4}); err != nil || len(p.Events) != 1 || !checked {
		t.Fatalf("poll = %+v %v, checked %v", p, err, checked)
	}
}

// A stream makes each event's text just before its own send: a file that
// changed after the pass read the ledger is told as gone.
func TestStreamChecksFilesAtEachSend(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	o := fileResult(t, svc, s, fs)
	start, err := svc.PollEvents(ctx, Agent, EventsPollRequest{Originator: "me", Max: 4, FromNow: true})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	err = svc.StreamEvents(ctx, Agent, EventsStreamRequest{Originator: "me", Epoch: start.Epoch, Heartbeat: time.Minute,
		// The binding is checked after the pass and before each event.
		Check: func(context.Context) error {
			os.Chmod(o.Path, 0o600)
			return os.WriteFile(o.Path, []byte("wrong"), 0o600)
		}}, func(_ context.Context, item StreamItem) error {
		if item.Kind == StreamEvent {
			text = item.Event.Text
			stop()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || strings.Contains(text, o.Path) || !strings.Contains(text, "removed (the file was lost or changed)") {
		t.Fatalf("%v, event:\n%s", err, text)
	}
}
