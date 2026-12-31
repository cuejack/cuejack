package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
	"github.com/cuejack/cuejack/internal/worktree"
)

// The branches view of tasks (TasksQuery.View) is the orchestrator's one
// status read and its resume digest: per workspace with an open task of
// the caller, the branch, its head now, the last head a reviewer approved,
// the review rounds, the open findings and who each open task waits for.
const ViewBranches = "branches"

// Bounds of the branches view.
const (
	// BranchesBytes bounds the branches as JSON encodes them; at least one
	// branch is always shown.
	BranchesBytes = 32 << 10
	// branchFindings and branchTasks bound each branch's lists.
	branchFindings = 20
	branchTasks    = 20
	// branchPages bounds the open task pages one read takes (100 tasks a
	// page).
	branchPages = 5
	// branchContexts bounds the contexts with typed reports one branch reads.
	branchContexts = 20
	// branchIdle bounds the idle workspaces one read takes, and
	// branchCloseContexts the open contexts of one workspace it judges.
	branchIdle          = 100
	branchCloseContexts = 100
	// branchGit bounds all git reads of one view together, well under the
	// socket's 10 s write bound: what is not read by then is unknown and its
	// entry stays. branchAtOnce idle entries are read at once, so one slow
	// repository does not use up the others' time.
	branchGit    = 5 * time.Second
	branchAtOnce = 8
)

// Who a task waits for.
const (
	WaitsOwner        = "owner"
	WaitsOrchestrator = "orchestrator"
	WaitsWorker       = "worker"
	WaitsReviewer     = "reviewer"
	WaitsExecutor     = "executor"
)

// HeadFromDirectory marks a branch and head read from a directory
// workspace's checkout.
const HeadFromDirectory = "directory"

// Branch is one workspace with an open task of the caller, or one context
// without a workspace. Head is the branch's commit now ("" with
// HeadUnknown when git could not read it).
type Branch struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	Name        string `json:"name,omitempty"`
	Path        string `json:"path,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Head        string `json:"head,omitempty"`
	HeadUnknown string `json:"headUnknown,omitempty"`
	// HeadFrom is HeadFromDirectory when Branch and Head were read from a
	// directory workspace's checkout now, not recorded.
	HeadFrom     string `json:"headFrom,omitempty"`
	ApprovedHead string `json:"approvedHead,omitempty"`
	// GoHead is the head every counted reviewer is GO on when it is not
	// a commit of the branch now, so not approved; GoNotCounted says why.
	GoHead       string `json:"goHead,omitempty"`
	GoNotCounted string `json:"goNotCounted,omitempty"`
	Rounds       int    `json:"rounds"`
	// HistoryTruncated: the branch has more contexts with typed reports
	// than one read takes; the findings may be incomplete and no head is
	// approved.
	HistoryTruncated bool         `json:"historyTruncated,omitempty"`
	OpenFindings     []string     `json:"openFindings,omitempty"`
	MoreFindings     int          `json:"moreFindings,omitempty"`
	WaitsFor         []string     `json:"waitsFor"`
	Tasks            []BranchTask `json:"tasks"`
	MoreTasks        int          `json:"moreTasks,omitempty"`
	// Merged: the branch has commits of its own and its base has every
	// one of them now; MergedUnknown says why git could not tell. Neither
	// is set for a branch without a commit of its own or a workspace
	// without a base branch.
	Merged        bool   `json:"merged,omitempty"`
	MergedUnknown string `json:"mergedUnknown,omitempty"`
	// CloseTaskIDs name, for each open context of the workspace that an
	// accept with close closes now (task.ContextTasks.Closable), its
	// reports not accepted, else its newest task: one accept with close
	// of them closes those contexts. KeptContexts are the other open
	// contexts, each with why it stays; MoreContexts counts open contexts
	// the read left out.
	CloseTaskIDs []string      `json:"closeTaskIds,omitempty"`
	KeptContexts []KeptContext `json:"keptContexts,omitempty"`
	MoreContexts int           `json:"moreContexts,omitempty"`
	// CloseCheck, on an entry without an open task, says why Closable does
	// not offer it; closeCase why it does.
	CloseCheck *CloseCheck `json:"closeCheck,omitempty"`
	closeCase  string
	// since is a directory workspace's WorkspaceRest, when closeCheck read it.
	since time.Time
	// contexts are the workspace's open contexts as the close judges them
	// (task.ContextTasks), read after the rows; offer builds CloseTaskIDs
	// and KeptContexts from them and the rows the entry shows.
	contexts []task.ContextTasks
}

// KeptContext is an open context whose close the entry does not offer,
// and why (Reason). For KeptReportsNotShown, TaskIDs are reports to
// accept that are not rows of the entry (the oldest keptTaskIDs; MoreTaskIDs
// counts the others). Next is the step that makes the close offered.
type KeptContext struct {
	ContextID   string   `json:"contextId"`
	Reason      string   `json:"reason"`
	TaskIDs     []string `json:"taskIds,omitempty"`
	MoreTaskIDs int      `json:"moreTaskIds,omitempty"`
	Next        string   `json:"next,omitempty"`
}

// Reasons of a KeptContext: KeptOpenTask, a task in it is not ended or
// waits (a question, an approval, the owner); KeptOtherHolder, another
// session holds it or a task in it; KeptReportsNotShown, a report its
// close accepts is not a row of the entry with its report;
// KeptOverBound, its ids do not fit one accept's 100 ids with the ids
// offered before it. A set of more than 100 is never offered: an entry
// shows at most 20 rows, so its reports are KeptReportsNotShown.
const (
	KeptOpenTask        = "openTask"
	KeptOtherHolder     = "otherHolder"
	KeptReportsNotShown = "reportsNotShown"
	KeptOverBound       = "overAcceptBound"
)

// Next steps of a KeptContext.
const (
	nextNotShown  = "Read these tasks with task and accept them without close. Then read branches again."
	nextAfterThis = "Accept closeTaskIds with close first. Then read branches again."
)

// acceptIDs is the most ids one accept takes; keptTaskIDs
// the most ids a KeptContext names.
const (
	acceptIDs   = 100
	keptTaskIDs = 5
)

// BranchTask is one open task of a branch. Role is reviewer when its
// context reported a verdict, worker when it reported typed fields without
// one, else "" (unknown). WaitsFor is who acts next: its executor (by
// role) while it runs, the orchestrator for a report to read, a no-report
// turn or an approval or question it can answer, else the owner.
type BranchTask struct {
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId"`
	Title     string `json:"title,omitempty"`
	Role      string `json:"role,omitempty"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	// Refused is Task.Refused: the provider refused its idle turn.
	Refused bool   `json:"refused,omitempty"`
	Waiting string `json:"waiting,omitempty"`
	// Turn is task.TurnEnding while its report is in and its turn still
	// runs.
	Turn       string `json:"turn,omitempty"`
	WaitsFor   string `json:"waitsFor"`
	ApprovalID string `json:"approvalId,omitempty"`
	QuestionID string `json:"questionId,omitempty"`
	Verdict    string `json:"verdict,omitempty"`
	Head       string `json:"head,omitempty"`
	// HeadUnverified says why its report's head is not verified.
	HeadUnverified string `json:"headUnverified,omitempty"`
}

// branches builds the branches view for originator who.
func (s *Service) branches(ctx context.Context, who string) (TaskPage, error) {
	open, more, err := s.allTasks(ctx, task.TaskFilter{Originator: who, Open: true})
	if err != nil {
		return TaskPage{}, translate(err, taskMessages)
	}
	if s.afterRows != nil {
		s.afterRows()
	}
	approvals, err := s.store.WaitingApprovals(ctx, who, ids(open, func(t task.Task) bool { return t.Reason == task.ReasonApproval }))
	if err != nil {
		return TaskPage{}, translate(err, taskMessages)
	}
	questions, err := s.store.WaitingQuestions(ctx, who, ids(open, func(t task.Task) bool { return t.State == task.InputRequired }))
	if err != nil {
		return TaskPage{}, translate(err, taskMessages)
	}
	// One entry per workspace with an open task, or per context without one.
	var order []string
	groups := map[string][]task.Task{}
	for _, t := range open {
		key := "c/" + t.ContextID
		if t.Workspace != nil {
			key = "w/" + t.Workspace.ID
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], t)
	}
	git, cancel := context.WithTimeout(ctx, branchGit)
	defer cancel()
	var list []Branch
	for _, key := range order {
		t := groups[key][0]
		b, err := s.branch(ctx, git, who, t.Workspace, t.ContextID, groups[key], approvals, questions)
		if err != nil {
			return TaskPage{}, translate(err, taskMessages)
		}
		list = append(list, b)
	}
	// Then one entry per workspace whose open contexts have no open task
	// of the caller: what an accept with close can close.
	idle, idleMore, err := s.store.IdleWorkspaces(ctx, who, branchIdle)
	if err != nil {
		return TaskPage{}, translate(err, taskMessages)
	}
	more = more || idleMore
	idle = slices.DeleteFunc(idle, func(iw task.IdleWorkspace) bool { _, ok := groups["w/"+iw.WorkspaceID]; return ok })
	read := make([]Branch, len(idle))
	if err := atOnce(len(idle), func(i int) error {
		w, err := s.store.Workspace(ctx, idle[i].ContextID)
		if err == nil {
			read[i], err = s.branch(ctx, git, who, w, idle[i].ContextID, nil, approvals, questions)
		}
		return err
	}); err != nil {
		return TaskPage{}, translate(err, taskMessages)
	}
	list = append(list, read...)
	// Branches that wait for the owner or the orchestrator come first.
	slices.SortStableFunc(list, func(a, b Branch) int { return acts(a) - acts(b) })
	for i := range list {
		list[i] = fit(list[i])
	}
	out := TaskPage{Closable: closableOf(list), Tasks: []Task{}, Branches: []Branch{}, More: more}
	// The array's brackets and commas count: 1 + each entry and its comma.
	size := 1
	for i, b := range list {
		enc, _ := json.Marshal(b)
		if size += len(enc) + 1; size > BranchesBytes && i > 0 {
			out.Omitted = len(list) - i
			break
		}
		out.Branches = append(out.Branches, b)
	}
	return out, nil
}

// atOnce runs read for 0 to n-1, at most branchAtOnce together, and gives the
// first error by number.
func atOnce(n int, read func(int) error) error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	slots := make(chan struct{}, branchAtOnce)
	for i := range n {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			errs[i] = read(i)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// fit makes a branch fit BranchesBytes alone in its array, as JSON encodes
// it (escaping can grow an item sixfold): it drops its oldest tasks,
// counted in MoreTasks.
func fit(b Branch) Branch {
	// The close offer follows the rows left.
	fits := func() bool { offer(&b); enc, _ := json.Marshal(b); return len(enc)+2 <= BranchesBytes }
	offer(&b)
	for len(b.Tasks) > 1 && !fits() {
		b.Tasks, b.MoreTasks = b.Tasks[1:], b.MoreTasks+1
	}
	return b
}

// headNow reads a workspace's branch and its commit now: a worktree's
// recorded branch, or the branch checked out in a directory workspace
// (from is HeadFromDirectory). unknown is git's error, never a guess; a
// directory outside git has none of them.
func headNow(ctx context.Context, w *task.Workspace) (branch, head, unknown, from string) {
	switch {
	case w.Kind == task.WorktreeKind && w.Branch != "":
		head, err := worktree.Head(ctx, w.Repo, w.Branch)
		if err != nil {
			return w.Branch, "", oneLine(clean(gitText(err), 300)), ""
		}
		return w.Branch, head, "", ""
	case w.Kind == task.DirectoryKind:
		branch, head, err := worktree.DirectoryHead(ctx, w.Path)
		switch {
		case errors.Is(err, worktree.ErrNotRepo):
		case err != nil:
			return "", "", oneLine(clean(gitText(err), 300)), HeadFromDirectory
		default:
			return branch, head, "", HeadFromDirectory
		}
	}
	return "", "", "", ""
}

// notOnBranch says why head is not a commit of the branch b shows now: ""
// when it is the branch's head or in its history. A head git cannot check
// is not counted either.
func notOnBranch(ctx context.Context, w *task.Workspace, b Branch, head string) string {
	switch {
	case w == nil || b.Head == "" && b.HeadUnknown == "":
		return "no branch to check it against"
	case b.Head == "":
		return "the branch head is unknown"
	}
	dir := w.Repo
	if w.Kind == task.DirectoryKind {
		dir = w.Path
	}
	ok, err := worktree.IsCommit(ctx, dir, head)
	if err == nil && !ok {
		return "not a commit in the repository"
	}
	if err == nil {
		ok, err = worktree.InHistory(ctx, dir, head, b.Head)
	}
	switch {
	case err != nil:
		return "git could not check it: " + oneLine(clean(err.Error(), 300))
	case !ok:
		return "not in the history of the branch head"
	}
	return ""
}

// merged says whether a worktree's branch has commits of its own and its
// base branch or the repository's default one has every one of them now: its
// head is not the commit the worktree was created at, and hasMerged. unknown is
// git's error or an unknown head, never a guess. A directory workspace and a
// branch with no commit of its own get neither.
func (s *Service) merged(ctx context.Context, w *task.Workspace, b Branch) (ok bool, unknown string) {
	switch {
	case w.Kind != task.WorktreeKind || b.Head == w.Commit:
		return false, ""
	case b.Head == "":
		if b.HeadUnknown != "" {
			return false, "the branch head is unknown"
		}
		return false, ""
	}
	ok, err := s.hasMerged(ctx, w, w.Branch, b.Head)
	if err != nil {
		return false, "git could not check it: " + oneLine(clean(err.Error(), 300))
	}
	return ok, ""
}

// hasMerged reports whether the base of w, or the repository's default one, has
// commit, which branch holds. Most work is in its own base: the default one is
// read only when that does not prove it.
func (s *Service) hasMerged(ctx context.Context, w *task.Workspace, branch, commit string) (bool, error) {
	p := plan(*w)
	p.Branch = branch
	if ok, err := worktree.Merged(ctx, p, commit); ok && err == nil {
		return true, nil
	}
	var err error
	if p.DefaultBase, err = s.defaultBase(ctx, w.Repo); err != nil {
		return false, err
	}
	return worktree.Merged(ctx, p, commit)
}

// openContexts reads a workspace's open contexts as who's close judges them
// (task.ContextTasks), over the whole ledger; more counts those left out.
func (s *Service) openContexts(ctx context.Context, who, workspaceID string) (list []task.ContextTasks, more int, _ error) {
	ids, more, err := s.store.OpenContexts(ctx, workspaceID, branchCloseContexts)
	if err != nil || len(ids) == 0 {
		return nil, more, err
	}
	list, err = s.store.ContextTasks(ctx, who, ids, 1)
	return list, more, err
}

// offer builds b's CloseTaskIDs and KeptContexts. A context is offered only
// with its whole set (ContextTasks.CloseIDs) and only when every report the
// set accepts is a row of b that shows it ended with its report: the rows
// were read before the contexts, so a report that landed between the reads,
// or a row the entry cut, keeps the context out. The offered sets together
// fit one accept.
func offer(b *Branch) {
	b.CloseTaskIDs, b.KeptContexts = nil, nil
	shown := map[string]bool{}
	for _, t := range b.Tasks {
		if task.Terminal(t.State) {
			shown[t.TaskID] = true
		}
	}
	for _, c := range b.contexts {
		k := KeptContext{ContextID: c.ID}
		switch {
		case c.Foreign:
			k.Reason = KeptOtherHolder
		case !c.Closable():
			k.Reason = KeptOpenTask
		default:
			var missing []string
			for _, id := range c.Unaccepted {
				if !shown[id] {
					missing = append(missing, id)
				}
			}
			set := c.CloseIDs()
			switch {
			case len(missing) > 0:
				k.Reason, k.Next = KeptReportsNotShown, nextNotShown
				k.TaskIDs, k.MoreTaskIDs = missing[:min(len(missing), keptTaskIDs)], max(len(missing)-keptTaskIDs, 0)
			case len(b.CloseTaskIDs)+len(set) > acceptIDs:
				k.Reason, k.Next = KeptOverBound, nextAfterThis
			default:
				b.CloseTaskIDs = append(b.CloseTaskIDs, set...)
				continue
			}
		}
		b.KeptContexts = append(b.KeptContexts, k)
	}
}

// standing is workspace w's branch now and its open contexts as who's close
// judges them; with idle also whether it can close (closeCheck).
func (s *Service) standing(ctx, git context.Context, who string, w *task.Workspace, idle bool) (b Branch, err error) {
	b.WorkspaceID, b.Name, b.Path, b.Branch = w.ID, w.Name, w.Path, w.Branch
	var at worktree.Standing
	var atErr error
	if idle && w.Kind != task.DirectoryKind {
		at, atErr = worktree.ReadStanding(git, plan(*w))
	}
	if at.Head != "" && at.Branch == w.Branch {
		b.Head = at.Head // one git read less
	} else if branch, head, unknown, from := headNow(git, w); branch != "" || head != "" || unknown != "" {
		b.Branch, b.Head, b.HeadUnknown, b.HeadFrom = branch, head, unknown, from
	}
	b.Merged, b.MergedUnknown = s.merged(git, w, b)
	if b.contexts, b.MoreContexts, err = s.openContexts(ctx, who, w.ID); err == nil && idle {
		b.closeCase, b.CloseCheck, err = s.closeCheck(ctx, git, w, &b, at, atErr)
	}
	return b, err
}

// branch is one group's view of its newest open tasks, in ledger order, with
// the review state from the typed reports of its contexts. git bounds its git
// reads.
func (s *Service) branch(ctx, git context.Context, who string, w *task.Workspace, contextID string, tasks []task.Task, approvals map[string]task.Waiting,
	questions map[string]task.Waiting) (Branch, error) {
	var b Branch
	if w != nil {
		var err error
		if b, err = s.standing(ctx, git, who, w, len(tasks) == 0); err != nil {
			return Branch{}, err
		}
	}
	reports, rounds, more, err := s.store.BranchReports(ctx, who, b.WorkspaceID, contextID, branchContexts)
	if err != nil {
		return Branch{}, err
	}
	b.Rounds, b.HistoryTruncated = rounds, more
	roles := map[string]string{}
	// Per reviewer context only its latest verdict counts, and a closed
	// context none. The approved head needs every counted context at GO
	// on one head and the whole history read.
	var findings []string
	approved, agree := "", true
	for _, c := range reports {
		switch {
		case c.Verdicts > 0:
			roles[c.ContextID] = WaitsReviewer
		case c.Typed > 0:
			roles[c.ContextID] = WaitsWorker
		}
		if c.Closed || c.Latest == nil {
			continue
		}
		if c.Latest.Verdict != outputs.GO {
			agree = false
			for _, id := range c.Latest.IDs() {
				if !slices.Contains(findings, id) {
					findings = append(findings, id)
				}
			}
			continue
		}
		if approved != "" && approved != c.Latest.Head {
			agree = false
		}
		approved = c.Latest.Head
	}
	if agree && !more && approved != "" {
		if why := notOnBranch(git, w, b, approved); why != "" {
			b.GoHead, b.GoNotCounted = approved, why
		} else {
			b.ApprovedHead = approved
		}
	}
	if len(findings) > branchFindings {
		b.MoreFindings, findings = len(findings)-branchFindings, findings[:branchFindings]
	}
	b.OpenFindings = findings
	b.Tasks = []BranchTask{}
	b.WaitsFor = []string{}
	for _, t := range tasks {
		title := t.Title
		if title == "" {
			title = Title(t.Brief)
		}
		bt := BranchTask{TaskID: t.ID, ContextID: t.ContextID, Title: title, Role: roles[t.ContextID], State: t.State,
			Reason: t.Reason, Refused: t.Idle != nil && t.Idle.Refused, Waiting: t.Waiting, Turn: t.Turn, ApprovalID: approvals[t.ID].First(), QuestionID: questions[t.ID].First()}
		if r := t.Result; r != nil {
			bt.Verdict, bt.Head, bt.HeadUnverified = r.Outputs.Verdict, r.Outputs.Head, r.Outputs.HeadUnverified
		}
		bt.WaitsFor = waitsFor(t, bt)
		if !slices.Contains(b.WaitsFor, bt.WaitsFor) {
			b.WaitsFor = append(b.WaitsFor, bt.WaitsFor)
		}
		b.Tasks = append(b.Tasks, bt)
	}
	// The newest tasks stay: the current round.
	if n := len(b.Tasks) - branchTasks; n > 0 {
		b.Tasks, b.MoreTasks = b.Tasks[n:], n
	}
	slices.SortStableFunc(b.WaitsFor, func(x, y string) int { return rank(x) - rank(y) })
	return b, nil
}

// waitsFor is who acts next on an open task.
func waitsFor(t task.Task, bt BranchTask) string {
	switch t.State {
	case task.Submitted, task.Working:
		switch bt.Role {
		case WaitsReviewer, WaitsWorker:
			return bt.Role
		}
		return WaitsExecutor
	case task.InputRequired:
		switch t.Reason {
		case task.ReasonNoReport:
			return WaitsOrchestrator
		case task.ReasonApproval:
			if bt.ApprovalID != "" {
				return WaitsOrchestrator
			}
		case task.ReasonQuestion:
			if bt.QuestionID != "" {
				return WaitsOrchestrator
			}
		}
		// Owner resolution, or an approval or question escalated to the owner.
		return WaitsOwner
	}
	// Ended with a report not accepted yet.
	return WaitsOrchestrator
}

func rank(w string) int {
	return slices.Index([]string{WaitsOwner, WaitsOrchestrator, WaitsWorker, WaitsReviewer, WaitsExecutor}, w)
}

// acts is 0 for a branch that waits for the owner or the orchestrator.
func acts(b Branch) int {
	if len(b.WaitsFor) > 0 && rank(b.WaitsFor[0]) <= rank(WaitsOrchestrator) {
		return 0
	}
	return 1
}

// allTasks reads up to branchPages pages of tasks; more reports that the
// read stopped before the end.
func (s *Service) allTasks(ctx context.Context, f task.TaskFilter) ([]task.Task, bool, error) {
	var out []task.Task
	for range branchPages {
		page, more, err := s.store.List(ctx, f)
		if err != nil {
			return nil, false, err
		}
		out = append(out, page...)
		if !more {
			return out, false, nil
		}
		f.After = page[len(page)-1].Sequence
	}
	return out, true, nil
}

func ids(list []task.Task, keep func(task.Task) bool) []string {
	var out []string
	for _, t := range list {
		if keep(t) {
			out = append(out, t.ID)
		}
	}
	return out
}

// gitText is a git failure as its caller reads it: the error and, for a
// local probe, git's own message, which says what to fix.
// It goes only into an answer or a view, never a log or a stored status.
func gitText(err error) string {
	if m := worktree.GitMessage(err); m != "" {
		return err.Error() + ": " + m
	}
	return err.Error()
}
