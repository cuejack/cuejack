package executor_test

import (
	"testing"

	"github.com/cuejack/cuejack/internal/host"
	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/task"
)

func TestSessionSpecCarriesTheContextTitle(t *testing.T) {
	e := newEnv(t)
	titled := e.delegate("fake:report please", func(r *service.DelegateRequest) { r.Title = "Review the parser" })
	untitled := e.delegate("fake:report please")
	for _, c := range []struct {
		tk   service.Task
		want string
	}{{titled, "Review the parser"}, {untitled, "fake-report-please"}} {
		e.wait(c.tk, "completed", state(task.Completed))
		spec, err := host.ReadSpec(plugins, e.hostDir(c.tk))
		if err != nil {
			t.Fatal(err)
		}
		if spec.Title != c.want {
			t.Fatalf("spec title %q, want %q", spec.Title, c.want)
		}
	}
}
