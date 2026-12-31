// Package plan defines bounded display data shared by the host and task views.
// A plan is an observation, never execution state.
package plan

import (
	"encoding/json"
	"fmt"
	"reflect"
	"unicode/utf8"
)

const (
	MaxEntries   = 50
	ContentBytes = 300
	MaxBytes     = 16 << 10
	// BindingReserve leaves room for ledger identities, times and revisions.
	BindingReserve = 1024
)

type Item struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
	TextCut  int    `json:"textCut"`
}

type Snapshot struct {
	AttemptID   string `json:"attemptId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	HostTurn    int    `json:"hostTurn,omitempty"`
	SourceSeq   int64  `json:"sourceSeq,omitempty"`
	ObservedAt  string `json:"observedAt,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
	Entries     []Item `json:"entries"`
	Total       int    `json:"total"`
	Completed   int    `json:"completed"`
	InProgress  int    `json:"inProgress"`
	Omitted     int    `json:"omitted"`
	Unavailable bool   `json:"unavailable,omitempty"`
	Diagnostic  string `json:"diagnostic,omitempty"`
}

// Summary carries the current label and no source timestamps: repeated observations do not
// invalidate status. Revision moves only when the displayed plan changes.
type Summary struct {
	Current     string   `json:"current,omitempty"`
	Total       int      `json:"total"`
	Completed   int      `json:"completed"`
	InProgress  int      `json:"inProgress"`
	Omitted     int      `json:"omitted"`
	TextCut     int      `json:"textCut"`
	Revision    int64    `json:"revision"`
	Statuses    []string `json:"statuses"`
	Unavailable bool     `json:"unavailable,omitempty"`
}

func (p *Snapshot) Summary() *Summary {
	if p == nil {
		return nil
	}
	s := &Summary{Total: p.Total, Completed: p.Completed, InProgress: p.InProgress, Omitted: p.Omitted, Revision: p.Revision, Unavailable: p.Unavailable, Statuses: []string{}}
	for _, entry := range p.Entries {
		if entry.Status == "in_progress" {
			s.Current = entry.Content
			break
		}
	}
	for i, e := range p.Entries {
		s.TextCut += e.TextCut
		if i < 8 {
			s.Statuses = append(s.Statuses, e.Status)
		}
	}
	return s
}

// Bound keeps counts over the whole validated snapshot and drops labels only
// after JSON escaping. The host reserves room for the ledger's binding.
func Bound(items []Item) Snapshot {
	p := Snapshot{Entries: []Item{}, Total: len(items)}
	for _, e := range items {
		switch e.Status {
		case "completed":
			p.Completed++
		case "in_progress":
			p.InProgress++
		}
		if len(p.Entries) < MaxEntries {
			text := clip(e.Content, ContentBytes)
			e.TextCut, e.Content = len(e.Content)-len(text), text
			p.Entries = append(p.Entries, e)
		}
	}
	p.Omitted = p.Total - len(p.Entries)
	Fit(&p, MaxBytes-BindingReserve)
	return p
}

// Fit counts encoded bytes, including escaping and binding metadata.
func Fit(p *Snapshot, limit int) {
	for {
		b, _ := json.Marshal(p)
		if len(b) <= limit || len(p.Entries) == 0 {
			return
		}
		p.Entries = p.Entries[:len(p.Entries)-1]
		p.Omitted = p.Total - len(p.Entries)
	}
}

func Invalid() Snapshot {
	return Snapshot{Entries: []Item{}, Unavailable: true, Diagnostic: "Plan update is invalid."}
}

// Validate checks bounded persisted or transported display data, not ACP input.
func Validate(p Snapshot) error {
	if p.Total < 0 || p.Completed < 0 || p.InProgress < 0 || p.Completed > p.Total || p.InProgress > p.Total-p.Completed || p.Omitted != p.Total-len(p.Entries) || len(p.Entries) > MaxEntries || p.Entries == nil {
		return fmt.Errorf("invalid plan counts")
	}
	for _, e := range p.Entries {
		if !utf8.ValidString(e.Content) || len(e.Content) > ContentBytes || e.TextCut < 0 || !Status(e.Status) || !Priority(e.Priority) {
			return fmt.Errorf("invalid plan entry")
		}
	}
	if len(p.Diagnostic) > 160 || len(p.AttemptID) > 128 || len(p.SessionID) > 128 || len(p.ObservedAt) > 64 || p.SourceSeq < 0 || p.HostTurn < 0 || p.Revision < 0 {
		return fmt.Errorf("invalid plan metadata")
	}
	b, err := json.Marshal(p)
	if err != nil || len(b) > MaxBytes {
		return fmt.Errorf("plan exceeds encoded bound")
	}
	return nil
}

func Status(s string) bool   { return s == "pending" || s == "in_progress" || s == "completed" }
func Priority(s string) bool { return s == "low" || s == "medium" || s == "high" }

// Same ignores source identity, observation time and the semantic revision.
func Same(a, b Snapshot) bool {
	a.AttemptID, a.SessionID, a.ObservedAt, a.HostTurn, a.SourceSeq, a.Revision = "", "", "", 0, 0, 0
	b.AttemptID, b.SessionID, b.ObservedAt, b.HostTurn, b.SourceSeq, b.Revision = "", "", "", 0, 0, 0
	return reflect.DeepEqual(a, b)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
