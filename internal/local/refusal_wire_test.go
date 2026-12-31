package local

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/testenv"
)

// A refusal with many causes, or long quoted values, arrives whole through
// the client's read bound: its code and its text, with the cut said.
func TestLongRefusalCrossesTheSocket(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("/tmp", "cuejack-refusal-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	freshLedger(t, dir)
	testenv.Serve(t, func(ctx context.Context, ready io.Writer) error {
		return ServeWithOptions(ctx, dir, ready, Options{Config: host.ProfilesConfig(plugins, []host.Profile{fakeProfile})})
	})
	c := NewClient(dir, service.Agent)
	defer c.Close()
	ctx := context.Background()
	var members []service.MemberRequest
	for i := range 32 {
		members = append(members, service.MemberRequest{Name: service.Of("m" + strconv.Itoa(i)), Profile: service.Of("INVALID")})
	}
	_, err = c.Delegate(ctx, service.DelegateRequest{Originator: "me", Key: "swarm", Brief: "b", Cwd: dir,
		Members: service.MemberList{Set: true, Members: members}})
	e := (*service.Error)(nil)
	if !errors.As(err, &e) || e.Code != service.InvalidArgument || !strings.HasPrefix(e.Message, "members[0].profile INVALID is not a valid name.") ||
		!strings.HasSuffix(e.Message, " more fields are not valid: fix these and call again to see them.") {
		t.Fatalf("32 members: %v", err)
	}
	cwd := "/" + strings.Repeat("\x01", 900)
	_, err = c.Delegate(ctx, service.DelegateRequest{Originator: "me", Key: "cwd", Profile: "fake", Brief: "b", Cwd: cwd})
	if !errors.As(err, &e) || e.Code != service.InvalidArgument || !strings.HasPrefix(e.Message, `cwd "/\x01`) ||
		!strings.HasSuffix(e.Message, `"... is not an existing directory. Give the absolute path of a directory.`) {
		t.Fatalf("a long cwd of control characters: %v", err)
	}
}
