package menubar

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cuejack/cuejack/internal/ownerview"
	"github.com/cuejack/cuejack/internal/service"
)

// finishedTimeout bounds one read, or the close of one workspace: the service
// bounds git's part of it.
const finishedTimeout = 15 * time.Second

// The states of a FinishedView.
const (
	FinishedReading = "reading"
	FinishedClosing = "closing"
	FinishedFailed  = "failed"
)

// FinishedView is the open line of the finished workspaces that session Holder
// has in the project at Path. Its rows follow Home's
// (followFinished). While it closes, Step of Steps runs. Result says what a
// close did, until the owner closes the line.
type FinishedView struct {
	Holder string        `json:"holder"`
	Path   string        `json:"path"`
	State  string        `json:"state,omitempty"`
	Rows   []FinishedRow `json:"rows"`
	Step   int           `json:"step,omitempty"`
	Steps  int           `json:"steps,omitempty"`
	Result string        `json:"result,omitempty"`
}

// FinishedRow is one workspace: Can and Why are the service's answer in words,
// Detail git's own.
type FinishedRow struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Can         bool   `json:"can,omitempty"`
	Why         string `json:"why,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Since       string `json:"since,omitempty"`
	folder      bool
}

// finishedWords says each case and reason of the service's closeCheck.
var finishedWords = map[string]string{
	service.CloseMerged:     "Merged",
	service.CloseNoChanges:  "No changes",
	service.CloseFolder:     "Folder, files stay",
	service.KeptOtherHolder: "Another session uses it",
	service.KeptOpenTask:    "A task is open",
	service.KeptMoreOpen:    "Too many conversations",
	service.KeptNotMerged:   "Commits not merged",
	service.KeptUncommitted: "Uncommitted files",
	service.KeptOperation:   "Git operation in progress",
	service.KeptHeadUnknown: "Branch not readable",
	service.KeptGitError:    "Git did not answer",
	service.KeptRecent:      "Folder, used in the last day",
	service.KeptChanged:     "Changed just now",
	service.KeptSessionOpen: "A session is open in it",
}

// finishedAt lists the workspaces of a line, as Home folds them.
func finishedAt(p ownerview.Presentation, holder, path string) (rows []FinishedRow) {
	for _, r := range p.Repositories {
		for _, w := range r.Workspaces {
			if r.Path == path && w.Card != nil && w.Card.Finished == holder {
				rows = append(rows, FinishedRow{WorkspaceID: w.ID, Name: cmp.Or(w.Card.Title, w.Label)})
			}
		}
	}
	return rows
}

// followFinished is the open line over p: when p folds other workspaces than
// the line has, it has those and is to read them; without any, only a result
// keeps it.
func followFinished(v *FinishedView, p ownerview.Presentation) *FinishedView {
	if v == nil {
		return nil
	}
	rows := finishedAt(p, v.Holder, v.Path)
	if len(rows) == 0 && v.Result == "" {
		return nil
	}
	if len(rows) == len(v.Rows) && !slices.ContainsFunc(rows, func(r FinishedRow) bool { return rowOf(v.Rows, r.WorkspaceID) < 0 }) {
		return v
	}
	n := FinishedView{Holder: v.Holder, Path: v.Path, Rows: rows, Result: v.Result}
	if len(rows) > 0 {
		n.State = FinishedReading
	}
	return &n
}

func rowOf(rows []FinishedRow, id string) int {
	return slices.IndexFunc(rows, func(r FinishedRow) bool { return r.WorkspaceID == id })
}

// answered is row r with the service's answer.
func (r FinishedRow) answered(w service.FinishedWorkspace) FinishedRow {
	r.Can, r.folder, r.Since, r.Detail = w.Case != "", w.Case == service.CloseFolder, w.Since, ""
	reason := w.Case
	if w.Kept != nil {
		reason, r.Detail = w.Kept.Reason, w.Kept.Detail
	}
	r.Why = cmp.Or(finishedWords[reason], reason)
	return r
}

// openFinished opens or closes a line.
func (c *Controller) openFinished(ctx context.Context, holder, path string, open bool) {
	c.Model.Finished = nil
	if !open {
		return
	}
	c.showFinished(FinishedView{Holder: holder, Path: path, State: FinishedReading, Rows: finishedAt(c.Model.Presentation, holder, path)})
	c.readFinished(ctx)
}

// finishedDue says that the open line has rows to read.
func (c *Controller) finishedDue(open bool) bool {
	return open && c.Model.Finished != nil && c.Model.Finished.State == FinishedReading
}

// readFinished asks the service about the line's rows. A failed read is a state
// of the line.
func (c *Controller) readFinished(ctx context.Context) Model {
	v := *c.Model.Finished
	var ids []string
	for _, r := range v.Rows {
		ids = append(ids, r.WorkspaceID)
	}
	got, err := within(ctx, finishedTimeout, func(ctx context.Context) (service.FinishedList, error) {
		return c.Client.Finished(ctx, service.FinishedRequest{WorkspaceIDs: ids})
	})
	if v.State = ""; err != nil || len(got.Workspaces) != len(ids) {
		v.State = FinishedFailed
	} else {
		var rows []FinishedRow
		for i, w := range got.Workspaces {
			if !w.Closed {
				rows = append(rows, v.Rows[i].answered(w))
			}
		}
		v.Rows = rows
	}
	c.Model.Finished = &v
	return c.Model
}

func (c *Controller) showFinished(v FinishedView) {
	c.Model.Finished = &v
	if c.show != nil {
		c.show()
	}
}

// closeFinished asks, then closes one after another the workspaces that the
// open line shows as ones that can close, and no other. The service checks each
// at its turn. The first call that fails ends the run.
func (c *Controller) closeFinished(ctx context.Context, ui UI) error {
	if c.Model.Finished == nil || c.Model.Finished.State != "" {
		return errors.New("open the list again")
	}
	v := *c.Model.Finished
	var can []FinishedRow
	for _, r := range v.Rows {
		if r.Can {
			can = append(can, r)
		}
	}
	if len(can) == 0 {
		return errors.New("no workspace of the list can close")
	}
	if !ask(ui, finishedSheet(can, len(v.Rows)-len(can))) {
		return nil
	}
	var kept []string
	closed, stopped := 0, ""
	v.State, v.Steps, v.Result = FinishedClosing, len(can), ""
	for i, r := range can {
		v.Step = i + 1
		c.showFinished(v)
		w, err := within(ctx, finishedTimeout, func(ctx context.Context) (service.FinishedWorkspace, error) {
			return c.Client.CloseFinished(ctx, r.WorkspaceID)
		})
		if err != nil {
			stopped = ". Stopped: no answer for " + quoted(r.Name)
			if n := len(can) - i - 1; n > 0 {
				stopped += fmt.Sprintf(", %d not tried", n)
			}
			break
		}
		// The shown model has the old rows: they are never changed in place.
		v.Rows = slices.Clone(v.Rows)
		if at := rowOf(v.Rows, r.WorkspaceID); w.Closed {
			closed++
			v.Rows = slices.Delete(v.Rows, at, at+1)
		} else {
			v.Rows[at] = r.answered(w)
			kept = append(kept, quoted(r.Name)+" ("+v.Rows[at].Why+")")
		}
	}
	v.Result = fmt.Sprintf("%d closed", closed)
	if len(kept) > 0 {
		v.Result += fmt.Sprintf(", %d kept: %s", len(kept), strings.Join(kept, ", "))
	}
	v.Result += stopped
	v.State, v.Step, v.Steps = "", 0, 0
	c.Model.Finished = &v
	return nil
}

func finishedSheet(can []FinishedRow, stay int) Sheet {
	s := Sheet{Title: "Close " + ownerview.Plural(len(can), "finished workspace") + "?", Act: fmt.Sprintf("Close %d", len(can)), Danger: true,
		Text: "Tasks, reports and commits stay. " + service.ClosingDeletes}
	if slices.ContainsFunc(can, func(r FinishedRow) bool { return !r.folder }) {
		s.Text += " " + service.RemovingDeletes
	}
	if stay == 1 {
		s.Text = "1 stays open. " + s.Text
	} else if stay > 1 {
		s.Text = fmt.Sprintf("%d stay open. ", stay) + s.Text
	}
	for _, r := range can {
		s.Facts = append(s.Facts, Fact{Name: r.Name, Value: r.Why})
	}
	return s
}
