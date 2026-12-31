package federation

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cutBody is a body that gives its bytes, then fails with err.
type cutBody struct {
	r   io.Reader
	err error
}

func (b *cutBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if errors.Is(err, io.EOF) {
		return n, b.err
	}
	return n, err
}

func (b *cutBody) Close() error { return nil }

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// refusalClient answers every call with status and body; a non-nil cut
// fails the body's read after its bytes.
func refusalClient(status int, body string, cut error) *Client {
	return NewClient(rtFunc(func(r *http.Request) (*http.Response, error) {
		var b io.ReadCloser = io.NopCloser(strings.NewReader(body))
		if cut != nil {
			b = &cutBody{r: strings.NewReader(body), err: cut}
		}
		return &http.Response{StatusCode: status, Header: http.Header{HeaderAPI: {API}}, Body: b}, nil
	}), "mch_"+strings.Repeat("b", 32), "mch_"+strings.Repeat("a", 32))
}

// A refusal is evidence only as one whole document read to a clean end
// within MaxBody: a cut read after a valid refusal, a second document past
// MaxBody, a field twice or in another spelling, an unknown field or no
// code is an *AnswerError, never a *StatusError, on every files route
// (have, push, pull) and on a request's 409 alike. A cut pull answer is
// an error too.
func TestRefusalIsOneWholeDocument(t *testing.T) {
	ctx := context.Background()
	const missing = `{"error":{"code":"not_found","message":"gone"},"reason":"files_missing"}`
	ref := FileRef{Name: "a", SHA256: strings.Repeat("a", 64), Size: 3}
	routes := map[string]func(*Client) error{
		"have": func(c *Client) error {
			_, err := c.FilesHave(ctx, "run", "hep", FilesHave{Files: []FileRef{ref}})
			return err
		},
		"push": func(c *Client) error {
			_, err := c.FilesPush(ctx, "run", "hep", ref, 0, []byte("abc"))
			return err
		},
		"pull": func(c *Client) error {
			_, err := c.FilesPull(ctx, "run", "task_1", ref.SHA256, 0, 512<<10)
			return err
		},
		"send": func(c *Client) error {
			_, err := c.Send(ctx, "run", "hep", Send{})
			return err
		},
	}
	for name, c := range map[string]struct {
		body string
		cut  error
	}{
		"unexpected EOF after a valid refusal": {missing, io.ErrUnexpectedEOF},
		"a read error after a valid refusal":   {missing, errors.New("reset")},
		"a second document past MaxBody":       {missing + strings.Repeat(" ", MaxBody-len(missing)) + `{}`, nil},
		"a body past MaxBody":                  {missing + strings.Repeat(" ", MaxBody), nil},
		"a second document":                    {missing + `{}`, nil},
		"duplicate reason fields":              {`{"error":{"code":"not_found"},"reason":"files_missing","reason":"files_missing"}`, nil},
		"conflicting reason fields":            {`{"error":{"code":"not_found"},"reason":"other","reason":"files_missing"}`, nil},
		"a reason in another spelling":         {`{"error":{"code":"not_found"},"reason":"other","Reason":"files_missing"}`, nil},
		"duplicate codes":                      {`{"error":{"code":"conflict","code":"not_found"},"reason":"files_missing"}`, nil},
		"two error objects":                    {`{"error":{"code":"conflict"},"error":{"code":"not_found"},"reason":"files_missing"}`, nil},
		"an unknown field":                     {`{"error":{"code":"not_found"},"reason":"files_missing","more":1}`, nil},
		"no code":                              {`{"error":{"message":"gone"},"reason":"files_missing"}`, nil},
		"a reason that is not a string":        {`{"error":{"code":"not_found"},"reason":1}`, nil},
		"not JSON":                             {`404 page not found`, nil},
		"an empty body":                        {``, nil},
	} {
		for route, call := range routes {
			err := call(refusalClient(404, c.body, c.cut))
			var se *StatusError
			var ae *AnswerError
			if errors.As(err, &se) || !errors.As(err, &ae) || ae.Status != 404 || FilesMissing(err, 404, "not_found") {
				t.Fatalf("%s, %s: %T %v", name, route, err, err)
			}
			if d := Diagnose(err); d.Kind != "status" || d.Code != 404 || d.Class != "unread" {
				t.Fatalf("%s, %s: diagnosis %s", name, route, d)
			}
		}
	}
	// The one whole refusal is evidence, on every route.
	for route, call := range routes {
		err := call(refusalClient(404, missing+"\n", nil))
		if !FilesMissing(err, 404, "not_found") {
			t.Fatalf("whole, %s: %v", route, err)
		}
	}
	// A pull's 200 answer is its whole body: a cut read is an error.
	if err := routes["pull"](refusalClient(200, "ab", io.ErrUnexpectedEOF)); err == nil {
		t.Fatal("a cut pull was taken")
	}
}

// One reader: in the package's code, a StatusError is made only by
// parseRefusal; in the client an answer body is read only by readBody
// or call's decode of a 200 value, a refusal only by parseRefusal, a request goes only from
// call, and the files routes, Send and Control reach B through it. So every route, the files
// routes and the outbox's 409 among them, reads its refusal through
// refusalOf.
func TestOneRefusalReader(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			callsCall := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CompositeLit:
					if id, ok := n.Type.(*ast.Ident); ok && id.Name == "StatusError" && name != "parseRefusal" {
						t.Errorf("%s: %s makes a StatusError", fset.Position(n.Pos()), name)
					}
				case *ast.SelectorExpr:
					if path != "client.go" {
						break
					}
					if n.Sel.Name == "ReadAll" && name != "readBody" {
						t.Errorf("%s: %s reads a body outside readBody", fset.Position(n.Pos()), name)
					}
					if n.Sel.Name == "NewDecoder" && name != "call" && name != "parseRefusal" {
						t.Errorf("%s: %s decodes outside the reader", fset.Position(n.Pos()), name)
					}
					if x, ok := n.X.(*ast.SelectorExpr); ok && x.Sel.Name == "http" && n.Sel.Name == "Do" && name != "call" {
						t.Errorf("%s: %s sends a request outside call", fset.Position(n.Pos()), name)
					}
					if n.Sel.Name == "Call" || n.Sel.Name == "call" {
						callsCall = true
					}
				}
				return true
			})
			switch name {
			case "FilesHave", "FilesPush", "FilesPull", "Send", "Control":
				if path == "client.go" && !callsCall {
					t.Errorf("%s does not go through call", name)
				}
			}
		}
	}
}

// What B holds of a file is one whole document read to a clean end: a
// second document after a have answer, or a cut after a push answer's
// complete value, is an error, never what B holds.
func TestFilesAnswerIsOneWholeDocument(t *testing.T) {
	ctx := context.Background()
	ref := FileRef{Name: "a", SHA256: strings.Repeat("a", 64), Size: 3}
	have := `{"files":[{"sha256":"` + ref.SHA256 + `","offset":0,"complete":true}]}`
	push := `{"sha256":"` + ref.SHA256 + `","offset":0,"complete":true}`
	haveOf := func(c *Client) error {
		_, err := c.FilesHave(ctx, "run", "hep", FilesHave{Files: []FileRef{ref}})
		return err
	}
	pushOf := func(c *Client) error {
		_, err := c.FilesPush(ctx, "run", "hep", ref, 0, []byte("abc"))
		return err
	}
	for name, c := range map[string]struct {
		call func(*Client) error
		body string
		cut  error
	}{
		"a second document on have":       {haveOf, have + `{}`, nil},
		"unexpected EOF after a have 200": {haveOf, have, io.ErrUnexpectedEOF},
		"a second document on push":       {pushOf, push + `{}`, nil},
		"unexpected EOF after a push 200": {pushOf, push, io.ErrUnexpectedEOF},
		"a push answer past MaxBody":      {pushOf, push + strings.Repeat(" ", MaxBody), nil},
	} {
		if err := c.call(refusalClient(200, c.body, c.cut)); err == nil {
			t.Fatalf("%s: taken", name)
		}
	}
	if err := haveOf(refusalClient(200, have+"\n", nil)); err != nil {
		t.Fatalf("whole have: %v", err)
	}
	if err := pushOf(refusalClient(200, push, nil)); err != nil {
		t.Fatalf("whole push: %v", err)
	}
}
