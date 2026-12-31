package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/task"
)

// TokensReport is the tokens body of a usage report: the items a session's
// integration captured, each forwarded as its fields, with the session they
// were captured in. Session is the native key ("<plugin>:<id>"); it stays
// with the queued items across a continuation or a /clear. Cut counts the
// observations the sender dropped. Home is the harness home the session runs
// in, when the integration states it.
type TokensReport struct {
	Session        string            `json:"session"`
	Integration    string            `json:"integration"`
	HarnessVersion string            `json:"harnessVersion"`
	Projection     string            `json:"projection"`
	Home           string            `json:"home,omitempty"`
	Items          []json.RawMessage `json:"items"`
	Cut            int               `json:"cut,omitempty"`
}

// SpoolReport is the body of one spool file: the load that captured the item,
// for a harness whose sessions have waiters, and the tokens body. It states
// no role.
type SpoolReport struct {
	Waiter string       `json:"waiter,omitempty"`
	Tokens TokensReport `json:"tokens"`
}

// Item refusals that the service gives before the ledger.
const (
	refusedCut   = "cut"    // over a bound: counted, no numbers
	refusedNoKey = "no_key" // the decoder read no identity: counted, not stored
)

// Spool refusals the service counts.
const (
	spoolInvalid     = "invalid"        // not one JSON document of the body's form
	spoolNotReporter = "not_a_reporter" // the session's plugin reports no usage items
)

// wireSize is the size of v as the wire encodes it: the local API's encoder,
// EncodeJSON (compact, no HTML escaping), without the newline it ends a
// document with. The Mod's JSON.stringify gives the same bytes, and so does a
// spool file's json.Encoder without HTML escaping. The route and the spool
// both measure through it.
func wireSize(v any) (int, error) {
	var b bytes.Buffer
	if err := EncodeJSON(&b, v); err != nil {
		return 0, err
	}
	return len(bytes.TrimSuffix(b.Bytes(), []byte("\n"))), nil
}

// recordTokens checks one spool report's tokens body, decodes its items
// through the session's plugin and records them in the ledger's one
// operation, under the role the session's binding serves. With hold, a report
// refused only because its session or load is not registered yet changes
// nothing and is held.
func (s *Service) recordTokens(ctx context.Context, waiter, spool string, in TokensReport, hold bool) (results []task.ItemResult, refused string, held bool, err error) {
	reporter, ok := s.plugins.UsageReporterOf(in.Session)
	if !ok {
		return nil, "", false, fail(InvalidArgument, "The session "+quote(clean(in.Session, 80))+" belongs to no plugin that reports token usage.")
	}
	// A harness whose sessions register waiters reports under its load;
	// one without reports under none, and the ledger checks the session's
	// registration instead.
	a, attached := reporter.(harness.Attached)
	waiters := attached && a.Kind() == harness.Pull
	switch {
	case waiters && waiter == "":
		return nil, "", false, fail(InvalidArgument, "waiter is required for the token usage of this session.")
	case !waiters && waiter != "":
		return nil, "", false, fail(InvalidArgument, "The token usage of this session takes no waiter.")
	case len(in.Items) > harness.MaxReportItems:
		return nil, "", false, fail(InvalidArgument, "A token usage report holds at most 16 items.")
	case in.Cut < 0:
		return nil, "", false, fail(InvalidArgument, "cut must not be negative.")
	}
	if n, err := wireSize(in); err != nil || n > harness.MaxReportBytes {
		return nil, "", false, fail(InvalidArgument, "The token usage report must be 16 KiB or less.")
	}
	env := harness.ReportEnvelope{Session: in.Session, Integration: in.Integration, HarnessVersion: in.HarnessVersion, Projection: in.Projection}
	report := task.UsageReport{Session: in.Session, Harness: reporter.Name(), Waiter: waiter, Origin: task.OriginSpool, Spool: spool,
		Integration: in.Integration, HarnessVersion: in.HarnessVersion, Projection: in.Projection, Cut: in.Cut, Hold: hold}
	// What the plugin declares now goes with the items, by value: a later
	// plugin does not describe them again.
	declared := reporter.ReportDeclares().Recorded()
	report.Declared = &declared
	results = make([]task.ItemResult, len(in.Items))
	var index []int // the position of each decoded item in the report
	projection := reporter.ReportProjection()
	for i, raw := range in.Items {
		if n, err := wireSize(raw); err != nil || n > harness.MaxReportItemBytes {
			report.Cut++
			results[i] = task.ItemResult{Result: task.ResultRefused, Reason: refusedCut}
			continue
		}
		kept, _, cut := projection.Keep(raw, harness.MaxReportKept)
		if cut {
			report.Cut++
			results[i] = task.ItemResult{Result: task.ResultRefused, Reason: refusedCut}
			continue
		}
		item, ok := reporter.DecodeUsageReport(env, kept)
		if !ok || !item.Valid() {
			report.Unkeyed++
			results[i] = task.ItemResult{Result: task.ResultRefused, Reason: refusedNoKey}
			continue
		}
		report.Items = append(report.Items, item)
		report.Responses = append(report.Responses, s.joinedResponses(reporter.Name(), item)...)
		index = append(index, i)
	}
	if _, hosted := s.plugins.Hosted(reporter.Name()); hosted {
		report.Provider = reporter.Name()
	}
	if filepath.IsAbs(in.Home) && filepath.Clean(in.Home) == in.Home {
		// The home a joined response is matched by; another form names no
		// directory.
		report.Home = in.Home
	}
	out, err := s.store.RecordUsageItems(ctx, report)
	if err != nil {
		return nil, "", false, translate(err, messages{})
	}
	if out.Held {
		return nil, "", true, nil
	}
	for j, r := range out.Items {
		results[index[j]] = r
	}
	// Only what this call stored is usage: a repeat's payload was dropped,
	// and an unreadable item has no token rows.
	models := map[string]bool{}
	for j, r := range out.Items {
		if r.Result == task.ResultRecorded && r.State != task.ItemUnreadable {
			for _, m := range report.Items[j].Usage.Models {
				models[m.Model] = true
			}
		}
	}
	s.wantPrices(models)
	if out.Refused != "" && out.Refused != task.RefusedStaleLoad {
		// The series took nothing: the counts of the cut and unkeyed
		// items were not added either.
		for i := range results {
			if results[i].Reason == refusedCut || results[i].Reason == refusedNoKey {
				results[i].Reason = out.Refused
			}
		}
	}
	return results, out.Refused, false, nil
}

// ApplySpoolReport applies one spool file: one JSON document of the
// SpoolReport form, recorded with the file's name. A body of another form, or
// a session of no reporting plugin, is counted once by its name and not
// retried. With young (the file is younger than the spool's wait), a report
// refused only because its session or load is not registered yet is not
// recorded: wait is true and the file stays. Only a ledger error is returned:
// the file then stays too.
func (s *Service) ApplySpoolReport(ctx context.Context, name string, body []byte, young bool) (wait bool, err error) {
	var in SpoolReport
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		return false, s.store.CountUsageSpool(ctx, spoolInvalid, "", name)
	}
	reporter, ok := s.plugins.UsageReporterOf(in.Tokens.Session)
	if !ok {
		return false, s.store.CountUsageSpool(ctx, spoolNotReporter, "", name)
	}
	_, _, held, err := s.recordTokens(ctx, in.Waiter, name, in.Tokens, young)
	var e *Error
	if errors.As(err, &e) && e.Code == InvalidArgument {
		return false, s.store.CountUsageSpool(ctx, spoolInvalid, reporter.Name(), name)
	}
	return held, err
}

// ApplySpoolLoss applies a loss flag: the session's series or, for "", the
// ledger's loss state. A session of no reporting plugin is counted once by
// the flag's name.
func (s *Service) ApplySpoolLoss(ctx context.Context, name, session string) error {
	harnessName := ""
	if session != "" {
		reporter, ok := s.plugins.UsageReporterOf(session)
		if !ok {
			return s.store.CountUsageSpool(ctx, spoolNotReporter, "", name)
		}
		harnessName = reporter.Name()
	}
	_, err := s.store.RecordUsageLoss(ctx, session, harnessName, name)
	return err
}

// CountSpool counts a spool entry that the drain refused or removed.
func (s *Service) CountSpool(ctx context.Context, reason, name string) error {
	return s.store.CountUsageSpool(ctx, reason, "", name)
}

// joinedResponses are the model responses item proves on provider: a turn's
// item, with its time, proves one for each model row that the adapter named
// and that has output tokens, under the model's limit key. A compaction, a
// row of an unknown model or of none, and a turn without output (a refusal)
// prove none.
func (s *Service) joinedResponses(provider string, item harness.UsageItem) []task.JoinedResponse {
	if item.Turn == "" || item.At.IsZero() {
		return nil
	}
	var out []task.JoinedResponse
	for _, m := range item.Usage.Models {
		if m.ModelFrom != harness.ModelFromAdapter || m.Model == "" ||
			m.Output.State != harness.TokensReported || m.Output.Value <= 0 {
			continue
		}
		out = append(out, task.JoinedResponse{Key: item.Key, Model: s.plugins.LimitModel(provider, m.Model)})
	}
	return out
}
