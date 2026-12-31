package wire_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/rc"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
	"github.com/cuejack/cuejack/internal/usageview"
	"github.com/cuejack/cuejack/internal/wire"
	"github.com/cuejack/cuejack/internal/wire/wiretest"
)

// The Swift mirror is the same number.
func TestMirrors(t *testing.T) {
	const mirror = "../../apps/ios/CuejackKit/Sources/CuejackKit/Wire.swift"
	testenv.PhoneApp(t, mirror)
	b, err := os.ReadFile(mirror)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`static let version = (\d+)`).FindSubmatch(b)
	if m == nil || string(m[1]) != wire.Text {
		t.Fatalf("Wire.swift names version %q, Go %s", m, wire.Text)
	}
}

// federationWire is every struct that internal/federation/wire.go
// declares: the requests and answers between Macs. TestShapesAreRecorded
// refuses a declared one that is missing here.
var federationWire = map[string]any{
	"federation.Scopes": federation.Scopes{}, "federation.PairRequest": federation.PairRequest{}, "federation.PairAnswer": federation.PairAnswer{},
	"federation.PairBack": federation.PairBack{}, "federation.Health": federation.Health{}, "federation.UsageQuery": federation.UsageQuery{},
	"federation.UsageSpan": federation.UsageSpan{}, "federation.Usage": federation.Usage{}, "federation.Readings": federation.Readings{},
	"federation.OwnerDocument": federation.OwnerDocument{}, "federation.OwnerEntry": federation.OwnerEntry{}, "federation.Providers": federation.Providers{},
	"federation.Origin": federation.Origin{}, "federation.Delegate": federation.Delegate{}, "federation.Receipt": federation.Receipt{},
	"federation.Send": federation.Send{}, "federation.Sent": federation.Sent{}, "federation.Control": federation.Control{}, "federation.View": federation.View{},
	"federation.Task": federation.Task{}, "federation.Tasks": federation.Tasks{}, "federation.Pull": federation.Pull{}, "federation.NoticePage": federation.NoticePage{},
	"federation.Notice": federation.Notice{}, "federation.Ack": federation.Ack{}, "federation.Acked": federation.Acked{}, "federation.Refusal": federation.Refusal{},
	"federation.Code": federation.Code{}, "federation.FileRef": federation.FileRef{}, "federation.NoticeFile": federation.NoticeFile{},
	"federation.FilesHave": federation.FilesHave{}, "federation.FileHeld": federation.FileHeld{}, "federation.FilesHeld": federation.FilesHeld{},
}

// answers are the documents that the federation answers carry inside
// their envelopes, the owner channel's view and the owner socket's main
// reads (the menu bar and the CLI read these).
var answers = map[string]any{
	"service.UsageAnswer": service.UsageAnswer{}, "service.Readings": service.Readings{}, "service.Status": service.Status{},
	"service.RuntimeHealth": service.RuntimeHealth{}, "service.DigestView": service.DigestView{}, "service.SessionView": service.SessionView{}, "rc.View": rc.View{}, "usageview.View": usageview.View{}, "limitsview.View": limitsview.View{},
}

// notCovered is what crosses a boundary of the version and is not
// recorded here, said so rather than left out silently:
// the owner socket's request bodies (the CLI's and the menu bar's, one
// per route of internal/local/api.go) and the answers of its other
// routes; the owner channel's other answers beside rc.View. The owner
// channel's call arguments are recorded by rc's TestOpArgShapesAreRecorded.
var notCovered = []string{"owner socket requests", "owner socket answers but Status, RuntimeHealth, UsageAnswer, DigestView, SessionView, views", "owner channel answers but rc.View"}

// The shapes of every federation wire type, requests too, and of the
// answers above, member by member, are the recorded ones of this version
// (testdata/shapes.txt); record again with CUEJACK_WIRE_SHAPES=write. A
// struct that wire.go declares and the list lacks fails too.
func TestShapesAreRecorded(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "../federation/wire.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.TypeSpec); ok && s.Name.IsExported() {
			if _, isStruct := s.Type.(*ast.StructType); isStruct {
				if _, ok := federationWire["federation."+s.Name.Name]; !ok {
					t.Errorf("federation.%s is a wire type that the shape record lacks", s.Name.Name)
				}
			}
		}
		return true
	})
	all := map[string]any{}
	for k, v := range federationWire {
		all[k] = v
	}
	for k, v := range answers {
		all[k] = v
	}
	lines := wiretest.Shapes(all)
	for _, n := range notCovered {
		lines = append(lines, "not covered: "+n)
	}
	if slices.Contains(lines, "") {
		t.Fatal("an empty line")
	}
	wiretest.Record(t, "testdata/shapes.txt", lines)
}
