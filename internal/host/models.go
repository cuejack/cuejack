package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cuejack/cuejack/internal/acp"
	"github.com/cuejack/cuejack/internal/harness"
)

// ResolvesModels reports the provider plugin's declaration that its adapter
// resolves a model value the session does not list; a generic agent makes
// none.
func ResolvesModels(plugins *harness.Registry, provider string) bool {
	h, ok := plugins.Hosted(provider)
	return ok && h.ResolvesModels()
}

// TargetOrigin is the request that set a target: the context's launch
// (Request OriginLaunch: the profile and the context's first call), the
// adjustment revision Revision that named the category (OriginRevision), or
// the adapter, for an effort it moved that became the target (OriginAdapter).
// Request "" is a target whose request no record names: one inherited from a
// host before origins were kept; it stays so until a request sets the
// category. Cleared: the speed was cleared to the normal tier because the
// model in effect does not offer the speed asked.
type TargetOrigin struct {
	Request  string `json:"request,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Cleared  bool   `json:"cleared,omitempty"`
}

// Origin requests.
const (
	OriginLaunch   = "launch"
	OriginRevision = "revision"
	// OriginAdapter: the adapter moved the effort as a side effect of a
	// successful call, and the host adopted it (holding).
	OriginAdapter = "adapter"
)

// TargetSet is the settings a session must hold (the profile's plus the
// adjustments applied so far) with the origin of each. They move as one
// value: every record that sets targets carries both (JSON members `targets`
// and `origins`), and only next builds a new one. A record from before
// origins has no `origins` member.
type TargetSet struct {
	Values  map[string]string       `json:"targets,omitempty"`
	Origins map[string]TargetOrigin `json:"origins,omitempty"`
}

// next is the target set a settings call commits: committed, each with its
// origin. revision and named are an adjustment's revision and the values it
// names; in is the targets the call started from. A category the call names
// takes the revision as its origin. At the session's first setup (prev holds
// no targets) every target is the launch's. Any other target, kept, restored,
// left to a pending revision or resolved again by the adapter, keeps its
// origin, an unknown one too. A speed the call changed from in was cleared;
// an effort it changed from in, unnamed, is the adapter's.
func (prev TargetSet) next(revision int64, named, in, committed map[string]string) TargetSet {
	out := TargetSet{Values: committed, Origins: map[string]TargetOrigin{}}
	for k, v := range committed {
		var o TargetOrigin
		switch {
		case named[k] != "":
			o = TargetOrigin{Request: OriginRevision, Revision: revision}
		case prev.Values == nil:
			o = TargetOrigin{Request: OriginLaunch}
		default:
			o = prev.Origins[k]
		}
		if k == "speed" && in[k] != "" && in[k] != v {
			o.Cleared = true
		}
		if k == "thought_level" && named[k] == "" && in[k] != "" && in[k] != v {
			o = TargetOrigin{Request: OriginAdapter}
		}
		out.Origins[k] = o
	}
	return out
}

// The bounds of a settings refusal: the whole sentence as JSON encodes it,
// each value and each label. A value longer than its bound is left out, since
// a cut id cannot be asked for; a label is cut.
const (
	refusalBudget = 2048
	valueBound    = 128
	labelBound    = 64
)

// notOffered refuses a value the session does not offer for a select category
// in one sentence that names the values the session lists, with each one's
// description or name, so the delegating agent can choose again in one step.
// The sentence keeps the asked value and the first listed values that fit
// refusalBudget, and says how many it shows when it shows fewer than the
// session lists.
func notOffered(o acp.ConfigOption, category, value string) error {
	all := choices(o.Options)
	head := fmt.Sprintf("the session does not offer %s %q; it offers: ", category, short(value))
	var items []string
	for _, c := range all {
		if len(c.Value) > valueBound {
			continue
		}
		item := c.Value
		label := c.Description
		if label == "" {
			label = c.Name
		}
		if label = OneLine(label, labelBound); label != "" && label != c.Value {
			item += " (" + label + ")"
		}
		// The count note is reserved whether or not it is needed.
		note := fmt.Sprintf(" (%d of %d shown)", len(items)+1, len(all))
		if encodedLen(head+strings.Join(append(items, item), "; ")+note) > refusalBudget {
			break
		}
		items = append(items, item)
	}
	sentence := head + strings.Join(items, "; ")
	if len(items) < len(all) {
		sentence += fmt.Sprintf(" (%d of %d shown)", len(items), len(all))
	}
	return errors.New(sentence)
}

// short bounds a value quoted in a settings error.
func short(v string) string { return OneLine(v, valueBound) }

// encodedLen is the length of s as JSON encodes it, the encoding of the
// journal, the RPC answer and the ledger that carry the sentence.
func encodedLen(s string) int {
	b, _ := json.Marshal(s)
	return len(b)
}

// boundedErr keeps an adapter's error as the cause and bounds its text: the
// adapter's message is its own and may be any size.
type boundedErr struct{ err error }

func (e boundedErr) Error() string { return OneLine(e.err.Error(), labelBound*4) }
func (e boundedErr) Unwrap() error { return e.err }
