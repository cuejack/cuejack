package capability

import (
	"bufio"
	"bytes"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/cuejack/cuejack/internal/harness"
)

// RecordDirs are the directories whose records the map generator reads: the
// acceptance records and the research notes that ran real acceptances.
var RecordDirs = []string{"docs/acceptance", "docs/research"}

// recordPrefix starts a record line: "Capability map: `<integration
// id>` <cell> <cell> ...".
const recordPrefix = "Capability map: `"

// RecordClaim is one record line: the record, its date, the integration
// and the cells its run showed.
type RecordClaim struct {
	Path  string
	Date  string
	ID    string
	Cells []harness.CapabilityID
}

// RecordRef is a dated record that lists cells of an integration.
type RecordRef struct{ Path, Date string }

var (
	recordDate = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	cellForm   = regexp.MustCompile(`^[AH][0-9]+$`)
)

// ScanRecords reads every record line of the .md files in RecordDirs under
// root, in path order. Only the map generator and the conformance test call it:
// nothing at run time reads a record.
func ScanRecords(root string) ([]RecordClaim, error) {
	var out []RecordClaim
	for _, dir := range RecordDirs {
		names, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.md"))
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		for _, name := range names {
			rel := path.Join(dir, filepath.Base(name))
			b, err := os.ReadFile(name)
			if err != nil {
				return nil, fmt.Errorf("record %s: %w", rel, err)
			}
			claims, err := parseRecord(rel, b)
			if err != nil {
				return nil, err
			}
			out = append(out, claims...)
		}
	}
	return out, nil
}

// parseRecord reads the record lines of one file.
func parseRecord(rel string, b []byte) ([]RecordClaim, error) {
	var out []RecordClaim
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if !strings.HasPrefix(line, recordPrefix) {
			continue
		}
		where := fmt.Sprintf("record %s:%d", rel, n)
		id, rest, ok := strings.Cut(strings.TrimPrefix(line, recordPrefix), "`")
		if !ok || id == "" {
			return nil, fmt.Errorf("%s: the line names no integration", where)
		}
		date := recordDate.FindString(path.Base(rel))
		if date == "" {
			return nil, fmt.Errorf("%s: the file's name has no date (YYYY-MM-DD)", where)
		}
		if seen[id] {
			return nil, fmt.Errorf("%s: %s is named twice in the record", where, id)
		}
		seen[id] = true
		c := RecordClaim{Path: rel, Date: date, ID: id}
		for _, f := range strings.Fields(rest) {
			cell := harness.CapabilityID(f)
			switch {
			case !cellForm.MatchString(f):
				return nil, fmt.Errorf("%s: %q is not a capability id", where, f)
			case slices.Contains(c.Cells, cell):
				return nil, fmt.Errorf("%s: %s is listed twice", where, f)
			}
			c.Cells = append(c.Cells, cell)
		}
		if len(c.Cells) == 0 {
			return nil, fmt.Errorf("%s: the line for %s lists no cell", where, id)
		}
		out = append(out, c)
	}
	return out, nil
}

// Confirm applies the record lines to the integrations' declarations. It
// returns new integrations; the given ones are not changed.
func Confirm(integrations []Integration, claims []RecordClaim) ([]Integration, error) {
	byID := map[string]int{}
	out := make([]Integration, len(integrations))
	for n, i := range integrations {
		byID[i.ID] = n
		i.Declared = maps.Clone(i.Declared)
		i.Records = nil
		out[n] = i
	}
	newest := map[string]map[harness.CapabilityID]RecordClaim{}
	for _, c := range claims {
		n, ok := byID[c.ID]
		if !ok {
			return nil, fmt.Errorf("record %s names %s, which is no integration", c.Path, c.ID)
		}
		i := &out[n]
		for _, cell := range c.Cells {
			cp, ok := Get(cell)
			switch {
			case !ok || cp.Side != i.Side:
				return nil, fmt.Errorf("record %s lists %s for %s, which is no %s capability", c.Path, cell, c.ID, i.Side)
			case !i.Declared[cell].Declares():
				return nil, fmt.Errorf("record %s lists %s for %s, which it does not declare", c.Path, cell, c.ID)
			}
			if newest[c.ID] == nil {
				newest[c.ID] = map[harness.CapabilityID]RecordClaim{}
			}
			if old, ok := newest[c.ID][cell]; !ok || c.Date > old.Date || c.Date == old.Date && c.Path > old.Path {
				newest[c.ID][cell] = c
			}
		}
		i.Records = append(i.Records, RecordRef{Path: c.Path, Date: c.Date})
	}
	for n := range out {
		i := &out[n]
		sort.SliceStable(i.Records, func(a, b int) bool { return i.Records[a].Date > i.Records[b].Date })
		if i.CheckedWith != "" && len(i.Records) == 0 {
			return nil, fmt.Errorf("%s names checkedWith %s and no record lists its cells", i.ID, i.CheckedWith)
		}
		for id, d := range i.Declared {
			if !d.Declares() {
				continue
			}
			if c, ok := newest[i.ID][id]; ok {
				d.Record, d.Date = c.Path, c.Date
			} else {
				d.Level = harness.Unknown
			}
			i.Declared[id] = d
		}
	}
	return out, nil
}
