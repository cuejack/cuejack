package service

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/task"
)

// uncounted are the fields the revision leaves out (counted), by their place
// in the status. Every other field counts. A field added inside a left-out
// value fails the test until it is listed here, on purpose.
var uncounted = []string{
	"Run", "Commits",
	"Repositories.Workspaces.Agents.Reply.ID", "Repositories.Workspaces.Agents.Reply.At", "Repositories.Workspaces.Agents.Reply.Line",
	"EndedApprovals.ID",
	"EndedApprovals.TaskID",
	"EndedApprovals.DigestRequest.Choice",
	"EndedApprovals.DigestRequest.By",
	"EndedApprovals.DigestRequest.End",
	"EndedApprovals.DigestRequest.Wait",
	"EndedApprovals.Tool",
	"EndedApprovals.Caller",
	"EndedApprovals.Decider",
	"Machines.Reads",
	"Machines.ObservedAt",
	"Machines.UpdatedSecondsAgo",
	"Machines.UnreachableSince",
	"Machines.RetryMillis",
	"Machines.Error",
	"Machines.View",
	"Repositories.Workspaces.Agents.LastSeen", // a connected agent's counts
	"Repositories.Workspaces.Agents.Step",
	"Repositories.Workspaces.Agents.Tasks.Activity.At",
	"Repositories.Workspaces.Agents.Tasks.Activity.Text",
	"Repositories.Workspaces.Agents.Tasks.Now.At",
	"Repositories.Workspaces.Agents.Tasks.Now.Text",
	"Repositories.Workspaces.Swarms.SwarmRoster.Members.Step",
}

// fullStatus is a status with every field set, one item in each list, and the
// field at the path changed set to another value. It returns every path.
func fullStatus(t *testing.T, changed string) (Status, []string) {
	t.Helper()
	var paths []string
	var fill func(v reflect.Value, path string)
	fill = func(v reflect.Value, path string) {
		if v.Type() == reflect.TypeFor[Status]() && path != "" { // a machine's view, whole
			paths = append(paths, path)
			if path == changed {
				v.Set(reflect.ValueOf(Status{Revision: "b"}))
			}
			return
		}
		if v.Type() == reflect.TypeFor[time.Time]() {
			paths = append(paths, path)
			v.Set(reflect.ValueOf(time.Unix(map[bool]int64{false: 1, true: 2}[path == changed], 0).UTC()))
			return
		}
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				fill(v.Field(i), strings.TrimPrefix(path+"."+v.Type().Field(i).Name, "."))
			}
			return
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), path)
			return
		case reflect.Slice:
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			fill(v.Index(0), path)
			return
		case reflect.Map:
			item := reflect.New(v.Type().Elem()).Elem()
			fill(item, path)
			v.Set(reflect.MakeMap(v.Type()))
			v.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), item)
			return
		}
		paths = append(paths, path)
		other := path == changed
		switch v.Kind() {
		case reflect.String:
			v.SetString(map[bool]string{false: "a", true: "b"}[other])
		case reflect.Bool:
			v.SetBool(!other)
		case reflect.Int, reflect.Int64:
			v.SetInt(map[bool]int64{false: 1, true: 2}[other])
		case reflect.Float64:
			v.SetFloat(map[bool]float64{false: 1, true: 2}[other])
		default:
			t.Fatalf("%s: this test cannot fill a %s", path, v.Type())
		}
	}
	var st Status
	fill(reflect.ValueOf(&st).Elem(), "")
	return st, paths
}

func mustRevision(t *testing.T, st Status) string {
	t.Helper()
	rev, err := revision(st)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

// Changing each field of a full status in turn moves the revision, but for
// the listed ones.
func TestRevisionCountsAllButTheListedFields(t *testing.T) {
	t.Parallel()
	st, paths := fullStatus(t, "")
	base := mustRevision(t, st)
	var out []string
	for _, p := range paths {
		other, _ := fullStatus(t, p)
		if mustRevision(t, other) == base {
			out = append(out, p)
		}
	}
	for _, p := range out {
		if !slices.Contains(uncounted, p) {
			t.Errorf("%s does not move the revision and is not listed: count it, or list it on purpose", p)
		}
	}
	for _, p := range uncounted {
		if !slices.Contains(paths, p) {
			t.Errorf("%s is listed as left out and is no field of the status", p)
		} else if !slices.Contains(out, p) {
			t.Errorf("%s is listed as left out and moves the revision", p)
		}
	}
	connected := func(changed string) string {
		st, _ := fullStatus(t, changed)
		st.Repositories[0].Workspaces[0].Agents[0].Status = task.StatusConnected
		return mustRevision(t, st)
	}
	if connected("") == connected("Repositories.Workspaces.Agents.LastSeen") {
		t.Error("a connected agent's last contact does not move the revision")
	}
}

// Two readers hash one snapshot at once and it stays as it was: under -race a
// write to it, also one that is put back, fails.
func TestRevisionLeavesTheSnapshotAlone(t *testing.T) {
	t.Parallel()
	st, _ := fullStatus(t, "")
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() { _, _ = revision(st) })
	}
	wg.Wait()
	if want, _ := fullStatus(t, ""); !reflect.DeepEqual(st, want) {
		t.Errorf("the revision changed its snapshot: %+v", st)
	}
}
