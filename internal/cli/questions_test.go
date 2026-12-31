package cli

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/menubar"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire"
)

// --field values are typed by the form, and "-" reads a secret from stdin.
func TestFormContent(t *testing.T) {
	t.Parallel()
	q := service.Question{Fields: []service.QuestionField{{Name: "color", Type: "string"}, {Name: "n", Type: "integer"},
		{Name: "ok", Type: "boolean"}, {Name: "tags", Type: "array"}, {Name: "token", Type: "string", Secret: true}}}
	got, err := formContent(q, []string{"color=red", "n=3", "ok=true", "tags=a, b", "token=-"}, strings.NewReader("s3cr3t<&>\n"))
	if err != nil || string(got) != `{"color":"red","n":3,"ok":true,"tags":["a","b"],"token":"s3cr3t<&>"}` {
		t.Fatalf("content = %s %v", got, err)
	}
	for _, bad := range []string{"color", "size=1", "n=three", "ok=maybe"} {
		if _, err := formContent(q, []string{bad}, strings.NewReader("")); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// A number keeps the digits typed.
func TestFormNumbersAreExact(t *testing.T) {
	q := service.Question{Fields: []service.QuestionField{{Name: "n", Type: "integer"}}}
	if got, err := formContent(q, []string{"n=9007199254740993"}, strings.NewReader("")); err != nil || string(got) != `{"n":9007199254740993}` {
		t.Fatalf("%s %v", got, err)
	}
	for _, bad := range []string{"n=inf", "n=0x10", "n="} {
		if got, err := formContent(q, []string{bad}, strings.NewReader("")); err == nil {
			t.Errorf("%s gives %s", bad, got)
		}
	}
}

// The commands that the menu bar shows for a form it cannot show work with
// this parser: they read the question and answer it as the owner.
func TestShownAnswerCommandsWork(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cj-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Join(dir, "owner"), 0o700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "owner", "owner.sock"))
	if err != nil {
		t.Fatal(err)
	}
	var answer service.AnswerRequest
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(wire.Header, wire.Text)
		if r.Method == "POST" {
			json.NewDecoder(r.Body).Decode(&answer)
		}
		json.NewEncoder(w).Encode(service.Question{ID: "que_1", Mode: "form", State: "pending", Fields: []service.QuestionField{{Name: "NAME", Type: "string"}}})
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	for _, line := range menubar.AnswerCommands("que_1") {
		words := strings.Fields(line)
		if _, stderr, err := run(dir, words[1:]...); words[0] != "cuejack" || err != nil {
			t.Errorf("%q: %v %s", line, err, stderr)
		}
	}
	if string(answer.Content) != `{"NAME":"VALUE"}` || answer.Reason == "" {
		t.Fatalf("answer %+v", answer)
	}
}
