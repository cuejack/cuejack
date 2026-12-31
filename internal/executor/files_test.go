package executor_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

// pngFile writes a small synthetic PNG of one color and returns its path.
func pngFile(t *testing.T, dir, name string, c color.RGBA) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := range 8 {
		for y := range 8 {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// upload stores a file as a caller-side reader does and returns its token.
func (e *env) upload(path string) string {
	e.t.Helper()
	f, err := os.Open(path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	u, err := e.svc.Upload(e.ctx, service.Agent, filepath.Base(path), f)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.Token
}

func (e *env) images() []string {
	b, _ := os.ReadFile(filepath.Join(e.agent, "images.log"))
	return strings.Fields(strings.TrimSpace(string(b)))
}

// The whole path of files on one Mac: a
// brief's image goes to the executor natively and by path; the executor's
// task_done files reach the originator as read-only files; a reviewer
// delegated with referenceTaskIds gets its own uses of them natively, which
// outlive the worker's context (I1, I4, I7, I8).
func TestFilesEndToEnd(t *testing.T) {
	e := newEnv(t)
	in := filepath.Join(e.root, "in")
	if err := os.Mkdir(in, 0o700); err != nil {
		t.Fatal(err)
	}
	brief := pngFile(t, in, "brief.png", color.RGBA{0, 0, 255, 255})
	red := pngFile(t, in, "red.png", color.RGBA{255, 0, 0, 255})
	green := pngFile(t, in, "green.png", color.RGBA{0, 255, 0, 255})
	worker := e.delegate("fake:report fake:files="+red+","+green, func(in *service.DelegateRequest) { in.Files = []string{e.upload(brief)} })
	d := e.wait(worker, "completed", state(task.Completed))
	if e.prompts("Files (read-only, kept until this task's context closes):") != 1 || e.prompts("/brief.png (") != 1 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("the brief does not list its file:\n%s", b)
	}
	if im := e.images(); len(im) != 2 || im[0] != "image/png" {
		t.Fatalf("images = %v", im)
	}
	r := d.Report
	if r == nil || r.Files == nil || len(r.Files.Items) != 2 || r.Files.Items[0].Name != "red.png" || r.Files.Items[1].Name != "green.png" {
		t.Fatalf("report files = %+v", r)
	}
	for i, src := range []string{red, green} {
		f := r.Files.Items[i]
		want, _ := os.ReadFile(src)
		got, err := os.ReadFile(f.Path)
		if err != nil || !bytes.Equal(got, want) || f.Type != "image/png" {
			t.Fatalf("copy %d: %v %+v", i, err, f)
		}
		if st, err := os.Stat(f.Path); err != nil || st.Mode().Perm() != 0o400 {
			t.Fatalf("copy %d mode: %v %v", i, st.Mode(), err)
		}
	}
	// The spool holds nothing once the report is imported (I4): the driver
	// removes the files right after the import's commit, which the task's
	// state shows first.
	e.eventually("the spool emptied", func() bool {
		left, _ := filepath.Glob(filepath.Join(e.hostDir(worker), "spool", "sp_*"))
		return len(left) == 0
	})
	n := e.notices()
	if kinds(n) != "result" || n[0].Files == nil || len(n[0].Files.Items) != 2 || n[0].Files.Items[0].Path != r.Files.Items[0].Path {
		t.Fatalf("notices = %+v", n)
	}
	// The worker's own view of its brief has paths; the originator's has
	// names only (the sender's view).
	if d.BriefFiles == nil || len(d.BriefFiles.Items) != 1 || d.BriefFiles.Items[0].Path != "" {
		t.Fatalf("brief files = %+v", d.BriefFiles)
	}
	reviewer := e.delegate("fake:report review", func(in *service.DelegateRequest) { in.ReferenceTaskIDs = []string{worker.ID} })
	e.wait(reviewer, "completed", state(task.Completed))
	if im := e.images(); len(im) != 6 {
		t.Fatalf("the reviewer did not get the worker's images natively: %v", im)
	}
	uses, err := e.store.Uses(e.ctx, task.OwnerReference, reviewer.ID)
	if err != nil || len(uses[reviewer.ID]) != 2 || !uses[reviewer.ID][0].Live() {
		t.Fatalf("reference uses = %+v %v", uses, err)
	}
	shared := uses[reviewer.ID][0].Path
	if shared != r.Files.Items[0].Path || e.prompts(shared) != 1 {
		t.Fatal("the reviewer's brief does not name the shared file")
	}
	// The worker's context closes: its grants end; the files the reviewer was
	// granted too stay.
	if _, err := e.svc.Accept(e.ctx, service.Agent, worker.ID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Close(e.ctx, service.Agent, worker.ContextID, service.OriginatorRequest{Originator: "orig"}); err != nil {
		t.Fatal(err)
	}
	e.waitClosed(worker)
	if err := e.svc.SweepFiles(e.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("the reviewer's file went: %v", err)
	}
	after := e.task(worker.ID)
	if after.State != d.State || after.Report.Files.Items[0].Removed != "the task's context closed" {
		t.Fatalf("after close: %s %+v", after.State, after.Report.Files)
	}
}

// A sibling's send with files that the driver hands over (no steering, no
// admission hand-over) shows its files in the held message: the files go
// with the message on every path that shows it.
func TestSiblingSendHeldWithFiles(t *testing.T) {
	e := newEnv(t, "FAKE_ACP_STEER=none")
	note := filepath.Join(t.TempDir(), "abc.txt")
	if err := os.WriteFile(note, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := e.delegate("fake:report-on-go")
	e.running(b, 1)
	hb := e.executorOf(b.ContextID)
	a := e.delegate("fake:send=" + hb + " fake:files=" + note + " fake:report")
	e.wait(a, "completed", state(task.Completed))
	dir := e.hostDir(b)
	e.eventually("the sibling's message held", func() bool { return countRecords(dir, host.RecFollowUpHeld) == 1 })
	e.reportsLogged(1)
	e.goReport()
	d := e.wait(b, "completed", state(task.Completed))
	r := e.reportsLogged(3)[1:]
	if len(r) != 2 || !strings.Contains(r[0], "Not recorded: a message waits") || !strings.Contains(r[0], "abc.txt") {
		t.Fatalf("the held message shows no file: %q\n%s", r, e.dump(dir))
	}
	if len(d.Messages) != 1 || d.Messages[0].State != "sent" {
		t.Fatalf("messages = %+v", d.Messages)
	}
}

// A file changed after its upload and before the turn: the executor's
// prompt says that it is gone, next to the text that still names its path,
// gives no image of it, and the work goes on. The use ends missing.
func TestPromptSaysAFileIsGone(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	shot := pngFile(t, dir, "shot.png", color.RGBA{0, 0, 255, 255})
	good := pngFile(t, dir, "good.png", color.RGBA{0, 255, 0, 255})
	first := e.delegate("fake:report", func(in *service.DelegateRequest) { in.Files = []string{e.upload(shot)} })
	e.wait(first, "completed", state(task.Completed))
	uses, err := e.store.Uses(e.ctx, task.OwnerBrief, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	path, before := uses[first.ID][0].Path, len(e.images())
	tokens := []string{e.upload(shot), e.upload(good)}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1]++ // still a PNG of that size
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	second := e.delegate("fake:report", func(in *service.DelegateRequest) { in.Files = tokens })
	e.wait(second, "completed", state(task.Completed))
	if e.prompts("Files named above that are gone now (do not use their paths):") != 1 || e.prompts("- shot.png at "+path+": removed (the file was lost or changed)") != 1 {
		b, _ := os.ReadFile(filepath.Join(e.agent, "prompts.log"))
		t.Fatalf("the prompt does not say it:\n%s", b)
	}
	if n := len(e.images()) - before; n != 2 { // two words an image
		t.Fatalf("%d words of images of the second turn, want the whole one's 2", n)
	}
	if uses, err = e.store.Uses(e.ctx, task.OwnerBrief, second.ID); err != nil || uses[second.ID][0].EndedWhy != task.EndedMissing || !uses[second.ID][1].Live() {
		t.Fatalf("recorded = %+v %v", uses, err)
	}
}
