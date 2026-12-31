package local

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/files"
	"github.com/cuejack/cuejack/internal/testenv"
)

type replyTransport struct {
	status int
	body   string
}

func (r replyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: r.status, Body: io.NopCloser(strings.NewReader(r.body)), Header: http.Header{}}, nil
}

// An upload takes only one complete reply with a token: null, an empty
// object, two documents, a cut reply or an oversized one are no upload.
func TestUploadReplyIsOneToken(t *testing.T) {
	up := func(status int, body string) error {
		c := &Client{http: &http.Client{Transport: replyTransport{status, body}}}
		_, err := c.Upload(context.Background(), "a.txt", []byte("a"))
		return err
	}
	if err := up(200, `{"token":"upload_abc","name":"a.txt"}`); err != nil {
		t.Fatalf("valid reply: %v", err)
	}
	for name, body := range map[string]string{
		"null":      `null`,
		"empty":     `{}`,
		"bare":      `{"token":"upload_"}`,
		"other":     `{"token":"x"}`,
		"two":       `{"token":"upload_abc"}{"token":"upload_def"}`,
		"cut":       `{"token":"upload_abc"`,
		"oversized": `{"token":"upload_abc","name":"` + strings.Repeat("a", maxUploadReply) + `"}`,
	} {
		if err := up(200, body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	err := up(400, `{"code":"invalid_argument","message":"no"}{"code":"x"}`)
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Errorf("two error documents: %v", err)
	}
}

// One shared name that an agent replaced with a read-only folder does not
// stop the daemon's start.
func TestStartGoesOnPastABadName(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "cj-badname-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testenv.RemoveTree(root) })
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	freshLedger(t, root)
	fs, err := files.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	o, h, err := fs.Ingest(context.Background(), "a.txt", strings.NewReader("right"))
	if err != nil {
		t.Fatal(err)
	}
	h.Release()
	if err := errors.Join(os.Chmod(filepath.Dir(o.Path), 0o700), os.Remove(o.Path), os.Mkdir(o.Path, 0o700),
		os.WriteFile(filepath.Join(o.Path, "child"), []byte("keep"), 0o400), os.Chmod(o.Path, 0o500)); err != nil {
		t.Fatal(err)
	}
	stop := testenv.Serve(t, func(ctx context.Context, ready io.Writer) error { return ServeWithOptions(ctx, root, ready, Options{}) })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
