package rc

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/wire/wiretest"
)

// argTypes are the owner channel's call arguments, one per type that a
// call decodes (decodeArgs): what the iPhone sends.
var argTypes = map[string]any{
	"pairArgs": pairArgs{}, "idArgs": idArgs{}, "cancelArgs": cancelArgs{}, "acceptArgs": acceptArgs{}, "decideArgs": decideArgs{}, "answerArgs": answerArgs{},
	"inputArgs": inputArgs{}, "federation.FilesHave": federation.FilesHave{}, "filePart": filePart{}, "stopArgs": stopArgs{}, "inputsArgs": inputsArgs{}, "conversationArgs": conversationArgs{},
	"itemArgs": itemArgs{}, "imageArgs": imageArgs{}, "promptArgs": promptArgs{}, "relayKeyArgs": relayKeyArgs{},
	"service.SettingsPatch": service.SettingsPatch{}, "service.PushRegistration": service.PushRegistration{},
	"service.PhoneConnections": service.PhoneConnections{}, "service.PushUnregistration": service.PushUnregistration{}, "service.PushActivityRegistration": service.PushActivityRegistration{},
	"service.PushActivityEnd": service.PushActivityEnd{}, "tableCreateArgs": tableCreateArgs{}, "tableCodeArgs": tableCodeArgs{},
	"limitsViewArgs": limitsViewArgs{}, "tableInviteArgs": tableInviteArgs{}, "tableJoinArgs": tableJoinArgs{}, "grantScopeArgs": grantScopeArgs{},
	"tableSeatArgs": tableSeatArgs{}, "connectionArgs": connectionArgs{}, "handleArgs": handleArgs{}, "tableKickArgs": tableKickArgs{},
	"usageViewArgs": usageViewArgs{},
}

// The shapes of the owner channel's call arguments are the recorded ones
// of this version (testdata/arg-shapes.txt). Every type that a call of
// this package decodes is in argTypes, found in the source: a new call's
// arguments cannot be left out. A change of a shape fails until it is
// recorded again (CUEJACK_WIRE_SHAPES=write), at a raised wire.Version
// when the other build would misread it.
func TestOpArgShapesAreRecorded(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			// The variables a decodeArgs call of this function fills, and
			// the type each declaration of such a variable names.
			decoded := map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok && len(c.Args) == 2 {
					if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "decodeArgs" {
						if u, ok := c.Args[1].(*ast.UnaryExpr); ok {
							if v, ok := u.X.(*ast.Ident); ok {
								decoded[v.Name] = true
							}
						}
					}
				}
				return true
			})
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if s, ok := n.(*ast.ValueSpec); ok && s.Type != nil {
					for _, id := range s.Names {
						if decoded[id.Name] {
							found[string(src[fset.Position(s.Type.Pos()).Offset:fset.Position(s.Type.End()).Offset])] = true
						}
					}
				}
				return true
			})
		}
	}
	if len(found) == 0 {
		t.Fatal("no decoded argument found in the source")
	}
	for n := range found {
		if _, ok := argTypes[n]; !ok {
			t.Errorf("%s is decoded as a call's arguments and the shape record lacks it", n)
		}
	}
	for n := range argTypes {
		if !found[n] {
			t.Errorf("%s is in the shape record and no call decodes it", n)
		}
	}
	wiretest.Record(t, "testdata/arg-shapes.txt", wiretest.Shapes(argTypes))
}
