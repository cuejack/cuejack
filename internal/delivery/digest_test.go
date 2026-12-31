package delivery

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cuejack/cuejack/internal/outputs"
	"github.com/cuejack/cuejack/internal/task"
)

func TestResultEntryCarriesVerdictAndHead(t *testing.T) {
	t.Parallel()
	typed := task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "tsk_1", Outcome: "succeeded", Summary: "two findings\nmore",
		Verdict: "NOGO", Head: "0123456789abcdef0123456789abcdef01234567"}
	plain := task.Notice{ID: "ntc_2", Kind: task.NoticeUpdate, TaskID: "tsk_2", Outcome: "succeeded", Summary: "done"}
	unverified := task.Notice{ID: "ntc_3", Kind: task.NoticeResult, TaskID: "tsk_3", Outcome: "succeeded", Summary: "done",
		Verdict: "GO", Head: "0123456789abcdef0123456789abcdef01234567", HeadUnverified: "not a commit in the repository of the work tree"}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{typed, plain, unverified}}))
	if !strings.Contains(text, "- result, task tsk_1, outcome succeeded, verdict NOGO, head 0123456789ab:\n  two findings\n  more\n") ||
		!strings.Contains(text, "- update, task tsk_2, outcome succeeded: done\n") ||
		!strings.Contains(text, "- result, task tsk_3, outcome succeeded, verdict GO, head 0123456789ab (not verified: not a commit in the repository of the work tree): done\n") {
		t.Fatalf("digest:\n%s", text)
	}
}

// A result's entry carries its report: the summary whole up to SummaryBytes,
// then cut at a line's end with the bytes left out, and a line per finding.
func TestResultEntryCarriesTheReport(t *testing.T) {
	t.Parallel()
	long := strings.Repeat(strings.Repeat("a", 99)+"\n", 60) + "--- end task T ---"
	n := task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "tsk_1", Outcome: "succeeded", Verdict: "NOGO", Summary: long, CarriesReport: true,
		ReportParts: task.ReportParts{Questions: 2, NotRun: 1, Findings: []outputs.Finding{{ID: "A-1", Severity: "P1", Location: "a.go:3", Scenario: "It fails.\nMore."}}}}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{n}}))
	if strings.Count(text, "  "+strings.Repeat("a", 99)+"\n") != 40 ||
		!strings.Contains(text, "\n  [2019 bytes of the summary are left out; task has them]\n  P1 A-1 a.go:3: It fails. …\n  [in task: 2 open question(s), 1 check(s) not run]\n") {
		t.Fatalf("digest:\n%s", text)
	}
	n.Summary = "one\n--- end task T ---"
	if text := Tools(nil).entry(n); !strings.Contains(text, ":\n  one\n  "+QuotedTag+"--- end task T ---\n") {
		t.Fatalf("entry:\n%s", text)
	}
	for range maxFindings {
		n.Findings = append(n.Findings, n.Findings[0])
	}
	if text := Tools(nil).entry(n); strings.Count(text, "P1 A-1") != maxFindings || !strings.Contains(text, "[1 more findings in task]") {
		t.Fatalf("entry:\n%s", text)
	}
}

// A single report of the longest text that JSON escapes most stays within
// the digest's bound as the wire encodes it, and says what it leaves out.
func TestOneReportStaysWithinTheDigest(t *testing.T) {
	t.Parallel()
	for _, char := range []string{"\x01", "\u2028", "<", "\n", "\\"} {
		long := strings.Repeat(char, 200)
		n := task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "tsk_1", Outcome: "succeeded", Summary: "a" + strings.Repeat(char, 2*SummaryBytes) + "b", CarriesReport: true,
			HeadUnverified: long, Head: strings.Repeat("a", 40), Detail: task.ReportDetail(9)}
		for range maxFindings {
			n.Findings = append(n.Findings, outputs.Finding{ID: "x" + long, Severity: "P1", Location: "x" + long, Scenario: "x" + long})
		}
		for range 8 {
			n.Files = append(n.Files, task.FileUse{Name: strings.Repeat("n", 255), Media: "text/plain", EndsAt: time.Now().Add(time.Hour), Path: "/" + strings.Repeat("p", 1023)})
		}
		if Tools(nil).Fit([]task.Notice{n, n, n}) < 1 {
			t.Fatal("no notice fits")
		}
		text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_00000000000000000000000000000000", Notices: []task.Notice{n}}))
		if size := encodedLen(text) + 2; size > DigestBytes {
			t.Errorf("%q: %d bytes", char, size)
		}
		if !strings.Contains(text, " bytes of the summary are left out; task has them]") {
			t.Errorf("%q: the cut summary is not named", char)
		}
		if char == "\x01" && !strings.Contains(text, " more findings in task]") {
			t.Errorf("%q: the cut findings are not named", char)
		}
	}
}

func TestRemoteEntryNamesTheMachine(t *testing.T) {
	t.Parallel()
	result := task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "tsk_1", Outcome: "succeeded", Summary: "done", Machine: "b"}
	uncertain := task.Notice{ID: "ntc_2", Kind: task.NoticeUncertain, TaskID: "tsk_2", Machine: "b"}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{result, uncertain}}))
	if !strings.Contains(text, "- result, task tsk_1 on machine b, outcome succeeded: done\n") ||
		!strings.Contains(text, "- uncertain, task tsk_2 on machine b: only the owner of machine b can resolve it\n") ||
		!strings.Contains(text, "\nuncertain: the work may have run. Do not start it again; tell your user that the owner must resolve it.") {
		t.Fatalf("digest:\n%s", text)
	}
}

func TestResultEntryCarriesTheProcesses(t *testing.T) {
	t.Parallel()
	n := task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "tsk_1", Outcome: "succeeded", Summary: "done",
		Detail: "1 background process still runs; it stops when the context closes."}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{n}}))
	if !strings.Contains(text, "- result, task tsk_1, outcome succeeded: done (1 background process still runs; it stops when the context closes.)\n") {
		t.Fatalf("digest:\n%s", text)
	}
}

func TestApprovalEntryCarriesTheDetail(t *testing.T) {
	t.Parallel()
	n := task.Notice{ID: "ntc_1", Kind: task.NoticeApproval, TaskID: "tsk_1", ApprovalID: "appr_1", Summary: "command: go test -count=1 ./acme/...\ncwd: /w"}
	bare := task.Notice{ID: "ntc_2", Kind: task.NoticeApproval, TaskID: "tsk_2", ApprovalID: "appr_2"}
	remote := task.Notice{ID: "ntc_3", Kind: task.NoticeApproval, TaskID: "tsk_3", ApprovalID: "appr_3", Summary: "Run command", Machine: "b"}
	legacy := task.Notice{ID: "ntc_4", Kind: task.NoticeApproval, TaskID: "tsk_4", ApprovalID: "appr_4", Machine: "b"}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{n, bare, remote, legacy}}))
	if !strings.Contains(text, "- approval, task tsk_1, approval appr_1: command: go test -count=1 ./acme/... · cwd: /w\n") ||
		!strings.Contains(text, "- approval, task tsk_2, approval appr_2\n") ||
		!strings.Contains(text, "- approval, task tsk_3 on machine b, approval appr_3: Run command; answer it on machine b\n") ||
		!strings.Contains(text, "- approval, task tsk_4 on machine b, approval appr_4: answer it on machine b\n") {
		t.Fatalf("digest:\n%s", text)
	}
}

// DigestIn gives the id of a digest's footer line, also inside the text
// a harness wraps around it, and the last one when a text quotes another.
// One closing line stands in each digest, whatever it holds, and the digest
// is no longer than it was before that line (the ack sentence paid for it).
func TestClosingLine(t *testing.T) {
	result := task.Notice{Kind: task.NoticeResult, TaskID: "task_1", Outcome: "succeeded", CarriesReport: true}
	for _, notices := range [][]task.Notice{{result}, {result, result}, {{Kind: task.NoticeIdle, TaskID: "task_1"}}} {
		text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_1", Notices: notices}))
		if !strings.HasSuffix(text, "\nUnless your user asked for this or must decide, call no_reply_needed.\n(digest dgt_1)") || strings.Count(text, closing) != 1 {
			t.Fatal(text)
		}
	}
}

func TestDigestIn(t *testing.T) {
	t.Parallel()
	n := []task.Notice{{ID: "n1", Kind: task.NoticeResult, TaskID: "t1"}}
	d := task.RecordedForTest(task.Digest{ID: task.DigestID("o", n), Notices: n})
	if got := DigestIn("A plugin sent a message:\n" + Tools(nil).Text(d) + "\n\nAddress it."); got != d.ID {
		t.Fatalf("digest = %q, want %q", got, d.ID)
	}
	if got := DigestIn("(digest dgt_" + strings.Repeat("1", 32) + ")\n" + Tools(nil).Text(d)); got != d.ID {
		t.Fatalf("last footer = %q", got)
	}
	for _, s := range []string{"typed", "see (digest " + d.ID + ") here"} {
		if got := DigestIn(s); got != "" {
			t.Errorf("%q = %q", s, got)
		}
	}
}

func TestTaskEntryNamesTheExecutor(t *testing.T) {
	t.Parallel()
	nick := task.Nickname("worker-a1b2c3")
	result := task.Notice{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "tsk_1", Outcome: "succeeded", Summary: "done", Executor: "worker-a1b2c3", Profile: "worker"}
	fix := task.Notice{ID: "ntc_2", Kind: task.NoticeIdle, TaskID: "tsk_2", Executor: "worker-a1b2c3", Profile: "worker"}
	question := task.Notice{ID: "ntc_3", Kind: task.NoticeQuestion, TaskID: "tsk_3", QuestionID: "qst_1", Summary: "Which base?", Executor: "worker-a1b2c3"}
	none := task.Notice{ID: "ntc_4", Kind: task.NoticeUpdate, TaskID: "tsk_4", Outcome: "succeeded", Summary: "done", Profile: "worker"}
	remote := task.Notice{ID: "ntc_5", Kind: task.NoticeResult, TaskID: "tsk_5", Outcome: "succeeded", Summary: "done", Machine: "b"}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{result, fix, question, none, remote}}))
	for _, want := range []string{
		"- result, task tsk_1 (" + nick + "), outcome succeeded: done\n",
		"- idle, task tsk_2 (" + nick + "): " + task.IdleText("") + "\n",
		"- question, task tsk_3 (" + nick + "), question qst_1: Which base?\n",
		"- update, task tsk_4, outcome succeeded: done\n",
		"- result, task tsk_5 on machine b, outcome succeeded: done\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in digest:\n%s", want, text)
		}
	}
	if strings.Contains(text, "worker-a1b2c3") || strings.Contains(text, "· worker") {
		t.Fatalf("the entry shows the nickname only, no handle and no profile:\n%s", text)
	}
}

func TestDigestWithExecutorsFits(t *testing.T) {
	t.Parallel()
	// Every entry has an executor, a profile (not shown) and a summary
	// that fills the entry.
	profile := strings.Repeat("é", 32)
	var all []task.Notice
	for i := range 400 {
		all = append(all, task.Notice{ID: fmt.Sprintf("ntc_%d", i), Kind: task.NoticeResult, TaskID: fmt.Sprintf("tsk_%d", i), Outcome: "succeeded",
			Summary: strings.Repeat("<", 300), Executor: fmt.Sprintf("worker-%06x", i), Profile: profile})
	}
	batches, seen := 0, 0
	for rest := all; len(rest) > 0; batches++ {
		n := Tools(nil).Fit(rest)
		if n < 1 || n > len(rest) {
			t.Fatal(n)
		}
		text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: task.DigestID("o", rest[:n]), Notices: rest[:n]}))
		if size := encodedLen(text) + 2; size > DigestBytes {
			t.Fatalf("batch %d: %d bytes", batches, size)
		}
		for _, x := range rest[:n] {
			if !strings.Contains(text, "task "+x.TaskID+" ("+task.Nickname(x.Executor)+"), outcome") {
				t.Fatalf("no executor on %s", x.TaskID)
			}
		}
		// The batch is full: without the executors' text one more entry
		// would have fit, so the cut counted that text.
		if n < len(rest) {
			bare := append([]task.Notice(nil), rest[:n+1]...)
			for i := range bare {
				bare[i].Executor = ""
			}
			if Tools(nil).Fit(bare) != n+1 {
				t.Fatalf("batch %d: the cut at %d does not depend on the executors' text", batches, n)
			}
		}
		seen, rest = seen+n, rest[n:]
	}
	if seen != len(all) || batches < 2 {
		t.Fatal(seen, batches)
	}
}

func TestEntriesNameWhatAnAnswerNeeds(t *testing.T) {
	t.Parallel()
	approval := task.Notice{ID: "ntc_1", Kind: task.NoticeApproval, TaskID: "tsk_1", ApprovalID: "appr_1", Summary: "command: make check",
		Options: []task.Option{{ID: "allow-once", Kind: "allow_once"}, {ID: "reject", Kind: "reject_once"}}}
	form := `{"type":"object","properties":{"branch":{"type":"string"},"go":{"type":"string","enum":["yes","no"]},` +
		`"token":{"type":"string","format":"password"}},"required":["branch"]}`
	question := task.Notice{ID: "ntc_2", Kind: task.NoticeQuestion, TaskID: "tsk_2", QuestionID: "q_1", Summary: "Which branch?", Form: []byte(form)}
	broken := task.Notice{ID: "ntc_3", Kind: task.NoticeQuestion, TaskID: "tsk_3", QuestionID: "q_2", Summary: "Pick", Form: []byte(`[1]`)}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{approval, question, broken}}))
	for _, want := range []string{
		"- approval, task tsk_1, approval appr_1: command: make check; one-time options: allow-once (allow), reject (reject)\n",
		"- question, task tsk_2, question q_1: Which branch? (form fields: branch (string, required), go (one of: yes, no), token (string, secret))\n",
		"- question, task tsk_3, question q_2: Pick (read its form with task)\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("want %q in digest:\n%s", want, text)
		}
	}
	// Past the bounds: the entry counts what the task shows.
	long := strings.Repeat("x", maxOptionID+1)
	many := []task.Option{{ID: long, Kind: "allow_once"}}
	for i := range maxOptions + 1 {
		many = append(many, task.Option{ID: fmt.Sprint("o", i), Kind: "reject_once"})
	}
	if got := OneTimeOptions(many); got != "one-time options: o0 (reject), o1 (reject), o2 (reject), o3 (reject); 2 more option(s) in task" {
		t.Fatalf("options = %q", got)
	}
	var props []string
	for i := range maxFields + 1 {
		props = append(props, fmt.Sprintf(`"f%d":{"type":"string","enum":[%s]}`, i, strings.TrimSuffix(strings.Repeat(`"`+strings.Repeat("v", maxOptionID)+`",`, maxChoices), ",")))
	}
	props = append(props, `"`+long+`":{"type":"string"}`)
	wide := []byte(`{"type":"object","properties":{` + strings.Join(props, ",") + `}}`)
	if got := FormFields(wide); !strings.HasSuffix(got, "; 2 more field(s) in task") || strings.Count(got, " (one of: ") != maxFields {
		t.Fatalf("fields = %q", got)
	}
	// Entries at those bounds fill a digest within its bytes.
	var notices []task.Notice
	for i := range 200 {
		notices = append(notices, task.Notice{ID: fmt.Sprint("ntc_a", i), Kind: task.NoticeApproval, TaskID: "tsk_1", ApprovalID: "appr_1", Options: many},
			task.Notice{ID: fmt.Sprint("ntc_q", i), Kind: task.NoticeQuestion, TaskID: "tsk_2", QuestionID: "q_1", Form: wide})
	}
	n := Tools(nil).Fit(notices)
	if n == len(notices) || n < 2 || encodedLen(Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_00000000000000000000000000000000", Notices: notices[:n]})))+2 > DigestBytes {
		t.Fatalf("fit %d of %d", n, len(notices))
	}
}

func TestSecretFieldShowsNoChoice(t *testing.T) {
	t.Parallel()
	for i, schema := range []string{
		`{"type":"object","properties":{"token":{"type":"string","format":"password","enum":["synthetic-secret-choice"]}}}`,
		`{"type":"object","properties":{"token":{"type":"string","_meta":{"codex":{"isSecret":true}},"oneOf":[{"const":"synthetic-secret-choice","title":"synthetic-choice-label"}]}}}`,
		`{"type":"object","properties":{"token":{"type":"array","_meta":{"codex":{"isSecret":true}},"items":{"type":"string","enum":["synthetic-secret-choice"]}}}}`,
		// The mark's key in any case.
		`{"type":"object","properties":{"token":{"type":"string","_meta":{"codex":{"IsSecret":true}},"oneOf":[{"const":"synthetic-secret-choice","title":"synthetic-choice-label"}]}}}`,
		`{"type":"object","properties":{"token":{"type":"array","_meta":{"codex":{"isSecret":false,"ISSECRET":true}},"items":{"type":"string","enum":["synthetic-secret-choice"]}}}}`,
	} {
		n := task.Notice{ID: "ntc_1", Kind: task.NoticeQuestion, TaskID: "task_1", QuestionID: "q_1", Form: []byte(schema)}
		fields := FormFields(n.Form)
		text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_00000000000000000000000000000000", Notices: []task.Notice{n}}))
		if !strings.Contains(fields, "token (") || !strings.Contains(fields, "secret") {
			t.Fatalf("variant %d: secret field name or marker absent: %q", i, fields)
		}
		if strings.Contains(fields, "synthetic-") || strings.Contains(text, "synthetic-") {
			t.Errorf("variant %d: a secret choice entered the entry: %q", i, fields)
		}
	}
	plain := []byte(`{"type":"object","properties":{"pick":{"type":"string","title":"synthetic-title","description":"synthetic-field-description",` +
		`"default":"synthetic-default","examples":["synthetic-example"],"oneOf":[{"const":"yes","title":"synthetic-label","description":"synthetic-description"}]}}}`)
	if out := FormFields(plain); out != "form fields: pick (one of: yes)" {
		t.Fatalf("ordinary field = %q", out)
	}
}

func TestUnrecordedDigestHasNoID(t *testing.T) {
	t.Parallel()
	n := []task.Notice{{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "task_1", Outcome: "succeeded"}}
	text := Tools(nil).Text(task.Digest{ID: task.DigestID("o", n), Notices: n})
	if DigestIn(text) != "" || strings.Contains(text, "(digest ") || !strings.Contains(text, "result") {
		t.Fatal(text)
	}
	if DigestIn(Tools(nil).Text(task.RecordedForTest(task.Digest{ID: task.DigestID("o", n), Notices: n}))) != task.DigestID("o", n) {
		t.Fatal("a recorded digest lost its id")
	}
}

func TestUnrecordedDigestIsLogged(t *testing.T) {
	var got []string
	saved := unrecorded
	unrecorded = func(id, producer string) { got = append(got, id+" "+producer) }
	defer func() { unrecorded = saved }()
	n := []task.Notice{{ID: "ntc_1", Kind: task.NoticeResult, TaskID: "task_1"}}
	Tools(nil).Text(task.Digest{ID: "dgt_x", Notices: n})
	Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_y", Notices: n}))
	if len(got) != 1 || !strings.HasPrefix(got[0], "dgt_x ") || !strings.Contains(got[0], "TestUnrecordedDigestIsLogged") {
		t.Fatal(got)
	}
}

// A canceled entry says when the cancel's close did not run; a plain one
// says nothing more.
func TestCanceledEntryCarriesTheKeptClose(t *testing.T) {
	t.Parallel()
	kept := task.Notice{ID: "ntc_1", Kind: task.NoticeCanceled, TaskID: "tsk_1", Detail: "The task is canceled. Its context was not closed."}
	plain := task.Notice{ID: "ntc_2", Kind: task.NoticeCanceled, TaskID: "tsk_2"}
	text := Tools(nil).Text(task.RecordedForTest(task.Digest{ID: "dgt_t", Notices: []task.Notice{kept, plain}}))
	if !strings.Contains(text, "- canceled, task tsk_1: The task is canceled. Its context was not closed.\n") ||
		!strings.Contains(text, "- canceled, task tsk_2\n") {
		t.Fatalf("digest:\n%s", text)
	}
}
