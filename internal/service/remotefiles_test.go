package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/files"
)

// fakePeer answers federation calls with handle's status and body, as a
// machine of this wire version; calls records the paths asked. A non-nil
// cut fails each body's read after its bytes.
type fakePeer struct {
	handle func(r *http.Request, body []byte) (int, string)
	calls  []string
	cut    error
}

type cutReader struct {
	r   io.Reader
	err error
}

func (c cutReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if errors.Is(err, io.EOF) {
		err = c.err
	}
	return n, err
}

func (p *fakePeer) client() *federation.Client {
	return federation.NewClient(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		p.calls = append(p.calls, r.URL.Path)
		status, out := p.handle(r, body)
		var rd io.Reader = strings.NewReader(out)
		if p.cut != nil {
			rd = cutReader{r: rd, err: p.cut}
		}
		return &http.Response{StatusCode: status, Header: http.Header{federation.HeaderAPI: {federation.API}}, Body: io.NopCloser(rd)}, nil
	}), "mch_"+strings.Repeat("b", 32), "mch_"+strings.Repeat("a", 32))
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func held(sha string, offset int64, complete bool) string {
	b, _ := json.Marshal(federation.FileHeld{SHA256: sha, Offset: offset, Complete: complete})
	return string(b)
}

// Every answer of a push is checked against the file it is for before it
// is used: a complete answer for another hash, or a length past the file,
// is an error and nothing is sent on it. A stop states only what the
// machine confirmed: read again, else "at least" with the last part
// uncertain. The error, as logged, carries counts and the diagnosis, never
// the peer's text.
func TestPushChecksEveryAnswer(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	data := bytes.Repeat([]byte("x"), files.Chunk+10)
	o, hold, err := fs.Ingest(ctx, "a.bin", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Release()
	ref := federation.FileRef{Name: "a.bin", SHA256: o.SHA256, Size: o.Size}
	other := strings.Repeat("c", 64)
	for name, answer := range map[string]func(path string, n int) (int, string){
		"have for another hash":   func(string, int) (int, string) { return 200, `{"files":[` + held(other, 0, true) + `]}` },
		"have past the end":       func(string, int) (int, string) { return 200, `{"files":[` + held(ref.SHA256, ref.Size+1, false) + `]}` },
		"push complete elsewhere": nil,
	} {
		t.Run(name, func(t *testing.T) {
			p := &fakePeer{}
			n := 0
			p.handle = func(r *http.Request, _ []byte) (int, string) {
				n++
				if answer != nil {
					return answer(r.URL.Path, n)
				}
				if r.URL.Path == federation.FilesHavePath {
					return 200, `{"files":[` + held(ref.SHA256, 0, false) + `]}`
				}
				return 200, held(other, 0, true)
			}
			err := svc.pushFiles(ctx, p.client(), "run", "hep", []federation.FileRef{ref})
			if !errors.Is(err, federation.ErrFilesAnswer) {
				t.Fatalf("got %v", err)
			}
		})
	}
	// The push's answer is lost after B wrote: a read again confirms it.
	p := &fakePeer{}
	pushes := 0
	p.handle = func(r *http.Request, _ []byte) (int, string) {
		if r.URL.Path == federation.FilesPushPath {
			pushes++
			return 500, `{"error":{"code":"internal","message":"PEER-SECRET-TEXT"}}`
		}
		if pushes == 0 {
			return 200, `{"files":[` + held(ref.SHA256, 0, false) + `]}`
		}
		return 200, `{"files":[` + held(ref.SHA256, files.Chunk, false) + `]}`
	}
	err = svc.pushFiles(ctx, p.client(), "run", "hep", []federation.FileRef{ref})
	if msg := pushNote("b", err).Error(); !strings.Contains(msg, "holds 524 KB of 524 KB") {
		t.Fatalf("confirmed: %s", msg)
	}
	if strings.Contains(err.Error(), "PEER-SECRET-TEXT") || !strings.Contains(err.Error(), "status code=500") {
		t.Fatalf("logged error: %s", err)
	}
	// The read again fails too: only what was confirmed, said uncertain.
	pushes = 0
	p.handle = func(r *http.Request, _ []byte) (int, string) {
		if r.URL.Path == federation.FilesPushPath || pushes > 0 {
			pushes++
			return 503, `{"error":{"code":"unavailable","message":"busy"}}`
		}
		return 200, `{"files":[` + held(ref.SHA256, 0, false) + `]}`
	}
	err = svc.pushFiles(ctx, p.client(), "run", "hep", []federation.FileRef{ref})
	if msg := pushNote("b", err).Error(); !strings.Contains(msg, "holds at least 0 bytes of 524 KB") || !strings.Contains(msg, "may have arrived") {
		t.Fatalf("uncertain: %s", msg)
	}
}

// A pull checks the part and each answer against the file's size before
// it slices or appends, and takes files_missing only as one whole refusal
// with the pull's status and code (404 not_found): anything else keeps the
// file retryable. A notice's files over 16 MiB in all are refused whole.
func TestPullChecksEvidence(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	data := []byte("abc")
	f := federation.NoticeFile{Name: "a.txt", SHA256: shaHex(data), Size: 3, Media: "text/plain"}
	const machine = "mch_" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	// An interrupted part of 4 bytes for a file of 3.
	part := filepath.Join(fs.Root(), "part", machine+"-"+f.SHA256+"-3")
	if err := os.WriteFile(part, []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &fakePeer{handle: func(*http.Request, []byte) (int, string) { return 200, "abc" }}
	if _, err := svc.pullFile(ctx, p.client(), "run", machine, "task_1", f); err == nil || len(p.calls) != 0 {
		t.Fatalf("long part: %v, calls %v", err, p.calls)
	}
	if b, _ := os.ReadFile(part); string(b) != "abcd" {
		t.Fatalf("part changed: %q", b)
	}
	os.Remove(part)
	// An answer longer than the rest of the file.
	p.handle = func(*http.Request, []byte) (int, string) { return 200, "abcdef" }
	if _, err := svc.pullFile(ctx, p.client(), "run", machine, "task_1", f); err == nil || stored(fs, f.SHA256) {
		t.Fatalf("long answer: %v", err)
	}
	const missing = `{"error":{"code":"not_found","message":"gone"},"reason":"files_missing"}`
	for name, c := range map[string]struct {
		status int
		body   string
		gone   bool
		cut    error
	}{
		"whole 404":                            {404, missing, true, nil},
		"unexpected EOF after a valid refusal": {404, missing, false, io.ErrUnexpectedEOF},
		"a second document past MaxBody":       {404, missing + strings.Repeat(" ", federation.MaxBody-len(missing)) + `{}`, false, nil},
		"duplicate reason fields":              {404, `{"error":{"code":"not_found"},"reason":"other","reason":"files_missing"}`, false, nil},
		"500 with the reason":                  {500, `{"error":{"code":"not_found","message":"gone"},"reason":"files_missing"}`, false, nil},
		"409 on a pull":                        {409, `{"error":{"code":"conflict","message":"gone"},"reason":"files_missing"}`, false, nil},
		"a second document":                    {404, `{"error":{"code":"not_found","message":"gone"},"reason":"files_missing"}{"more":1}`, false, nil},
		"another code":                         {404, `{"error":{"code":"conflict","message":"gone"},"reason":"files_missing"}`, false, nil},
	} {
		p.handle = func(*http.Request, []byte) (int, string) { return c.status, c.body }
		p.cut = c.cut
		gone, err := svc.pullFile(ctx, p.client(), "run", machine, "task_1", f)
		if gone != c.gone || (c.gone && err != nil) || (!c.gone && err == nil) {
			t.Fatalf("%s: gone %v, %v", name, gone, err)
		}
	}
	p.cut = nil
	// The pull itself completes: bytes checked by their hash.
	p.handle = func(*http.Request, []byte) (int, string) { return 200, "abc" }
	if gone, err := svc.pullFile(ctx, p.client(), "run", machine, "task_1", f); gone || err != nil || !stored(fs, f.SHA256) {
		t.Fatalf("pull: %v %v", gone, err)
	}
	big := federation.NoticeFile{Name: "b.bin", SHA256: strings.Repeat("d", 64), Size: files.MaxFileBytes}
	if err := checkNoticeFiles(federation.Notice{ID: "n", Files: []federation.NoticeFile{big, big, {Name: "c", SHA256: big.SHA256, Size: 1}}}); err == nil {
		t.Fatal("files over 16 MiB in all were taken")
	}
	// The outbox's files_missing is the request's whole 409 conflict only.
	const conflict = `{"error":{"code":"conflict","message":"m"},"reason":"files_missing"}`
	for _, c := range []struct {
		body string
		cut  error
		want bool
	}{
		{conflict, nil, true},
		{conflict + ` {}`, nil, false},
		{conflict, io.ErrUnexpectedEOF, false},
		{conflict + strings.Repeat(" ", federation.MaxBody-len(conflict)) + `{}`, nil, false},
		{`{"error":{"code":"conflict"},"reason":"files_missing","reason":"files_missing"}`, nil, false},
		{`{"error":{"code":"unavailable","message":"m"},"reason":"files_missing"}`, nil, false},
	} {
		p.handle = func(*http.Request, []byte) (int, string) { return 409, c.body }
		p.cut = c.cut
		_, err := p.client().Send(ctx, "run", "hep", federation.Send{})
		if filesMissing(err) != c.want {
			t.Fatalf("%.80s (cut %v): %v", c.body, c.cut, err)
		}
	}
}

// stored reports whether an object's bytes are on disk.
func stored(fs *files.Store, sha string) bool {
	_, err := os.Stat(fs.ObjectPath(sha))
	return err == nil
}

// A file an agent changed never leaves as if it were whole: a push stops
// before any byte of it and says it was changed, and a request that names it
// waits until the bytes come again.
func TestChangedFileIsNotSent(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	o, hold, err := fs.Ingest(ctx, "a.txt", strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Release()
	if err := os.Chmod(o.Path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.Path, []byte("ABC"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &fakePeer{handle: func(r *http.Request, _ []byte) (int, string) {
		if r.URL.Path != federation.FilesHavePath {
			t.Errorf("sent %s", r.URL.Path)
		}
		return 200, `{"files":[` + held(o.SHA256, 0, false) + `]}`
	}}
	err = svc.pushFiles(ctx, p.client(), "run", "hep", []federation.FileRef{{Name: "a.txt", SHA256: o.SHA256, Size: 3}})
	if !errors.Is(err, errFileChangedHere) || !strings.Contains(pushNote("b", err).Error(), "changed after Cuejack stored it") {
		t.Fatalf("push: %v", err)
	}
	// The gate takes no request on it: the sender pushes the bytes again.
	if _, _, err := svc.linkFiles(ctx, []federation.FileRef{{Name: "a.txt", SHA256: o.SHA256, Size: 3}}); !errors.Is(err, ErrFilesMissing) {
		t.Fatalf("gate: %v", err)
	}
}

// The one size check holds for an object A already has: a notice that
// declares another size for its hash fails the pull, and nothing counts
// it ready.
func TestPullHeldObjectSize(t *testing.T) {
	t.Parallel()
	svc, s := open(t)
	fs := withFiles(t, s)
	ctx := context.Background()
	o, hold, err := fs.Ingest(ctx, "a.txt", strings.NewReader("abc"))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Release()
	const machine = "mch_" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	p := &fakePeer{handle: func(*http.Request, []byte) (int, string) { return 200, "a" }}
	for _, size := range []int64{1, 4} {
		f := federation.NoticeFile{Name: "a.txt", SHA256: o.SHA256, Size: size}
		gone, err := svc.pullFile(ctx, p.client(), "run", machine, "task_1", f)
		if gone || !errors.Is(err, files.ErrSizeDiffers) || len(p.calls) != 0 {
			t.Fatalf("size %d: gone %v, %v, calls %v", size, gone, err, p.calls)
		}
	}
	f := federation.NoticeFile{Name: "a.txt", SHA256: o.SHA256, Size: 3}
	if gone, err := svc.pullFile(ctx, p.client(), "run", machine, "task_1", f); gone || err != nil {
		t.Fatalf("its own size: %v %v", gone, err)
	}
}

// A wait counts each missing object once, whatever names it has, less
// what its part holds.
func TestFilesWaitCountsEachObjectOnce(t *testing.T) {
	t.Parallel()
	_, s := open(t)
	fs := withFiles(t, s)
	const machine = "mch_" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	sha := shaHex([]byte("abc"))
	two := []federation.NoticeFile{{Name: "a.txt", SHA256: sha, Size: 3}, {Name: "b.txt", SHA256: sha, Size: 3}}
	if n := need(fs, machine, two); n != 3 {
		t.Fatalf("two names, one object: %d", n)
	}
	if err := os.WriteFile(filepath.Join(fs.Root(), "part", machine+"-"+sha+"-3"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := need(fs, machine, two); n != 2 {
		t.Fatalf("with a part of 1 byte: %d", n)
	}
}

// A pairing's wait for room ends with its import worker: a pairing that
// is no longer active keeps none.
func TestFilesWaitEndsWithItsWorker(t *testing.T) {
	t.Parallel()
	svc, _ := open(t)
	svc.waits.set("pair_gone", filesWait("b", 3))
	svc.importWorker(context.Background(), "pair_gone", func(string, error) {})
	if w := svc.waits.get("pair_gone"); w != nil {
		t.Fatalf("the wait stayed: %+v", w)
	}
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
