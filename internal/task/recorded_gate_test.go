package task

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// By construction: the footer names an id only for a Recorded digest
// (delivery.Tools.TextWith), and only the code that writes or reads the
// digest's row marks one. This gate checks the code holds that: the mark is
// set only there, the test helper is called from no production file, and the
// footer's text is written only in delivery's footer (and its fit measure).
func TestRecordedDigestGate(t *testing.T) {
	t.Parallel()
	markers := []string{"scanDigestRow", "beginDigest", "recordHanded", "RecordedForTest", "Recorded"}
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "_references", "node_modules", ".git", "bin", "apps", "integrations":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		inTask := f.Name.Name == "task" && strings.HasPrefix(rel, "internal/task/")
		for _, decl := range f.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			name := ""
			if fn != nil {
				name = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.Ident:
					// Any use of the test mark in a production file, also
					// unqualified inside this package, but its declaration.
					if x.Name == "RecordedForTest" && (fn == nil || x != fn.Name) {
						t.Errorf("%s: %s uses RecordedForTest", rel, cmpName(name))
					}
				case *ast.SelectorExpr:
					if inTask && x.Sel.Name == "recorded" && !slices.Contains(markers, name) {
						t.Errorf("%s: %s sets or reads the recorded mark; only %v may", rel, name, markers)
					}
				case *ast.KeyValueExpr:
					if k, ok := x.Key.(*ast.Ident); ok && inTask && k.Name == "recorded" && !slices.Contains(markers, name) {
						t.Errorf("%s: %s makes a recorded digest; only %v may", rel, name, markers)
					}
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						if s, err := strconv.Unquote(x.Value); err == nil && strings.Contains(s, "(digest ") &&
							!(rel == "internal/delivery/digest.go" && (name == "footer" || fn == nil)) {
							t.Errorf("%s: %s writes a digest footer outside delivery's footer", rel, cmpName(name))
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func cmpName(name string) string {
	if name == "" {
		return "a declaration"
	}
	return name
}
