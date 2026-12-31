package harness

// A TurnUsageReader projects and decodes the token usage of a hosted session's
// prompt results.
type TurnUsageReader interface {
	UsageProjection() UsageProjection
	UsageReports() UsageDeclaration
	DecodeTurnUsage(env TurnEnvelope, kept []UsageValue) TurnUsage
}

// TurnUsageReader returns the reader for a hosted session of the provider.
func (r *Registry) TurnUsageReader(provider string) TurnUsageReader {
	if p, ok := r.UsageProjector(provider); ok {
		return p
	}
	return StandardUsage
}

// StandardUsageID is the projection id of the ACP standard usage.
const StandardUsageID = "acp-usage.1"

// StandardUsage reads the `usage` object that ACP's unstable "End-Turn Token
// Usage" adds to a prompt result and counts none of it: the schema
// (schema/v1/schema.unstable.json, `Usage`) and the RFD leave its scope open,
// so a session total counted at each turn would count tokens again.
var StandardUsage TurnUsageReader = standardUsage{}

type standardUsage struct{}

// The members the draft requires. Kept, they show that the adapter sent a
// usage; no count of them is read.
var standardPaths = []string{"usage.inputTokens", "usage.outputTokens", "usage.totalTokens"}

func (standardUsage) UsageProjection() UsageProjection {
	p := UsageProjection{ID: StandardUsageID}
	for _, path := range standardPaths {
		p.Paths = append(p.Paths, UsagePath{Path: path, Type: SlotNumber})
	}
	return p
}

// UsageReports gives no kind: a turn of this reader has no rows.
func (standardUsage) UsageReports() UsageDeclaration {
	return UsageDeclaration{Projection: StandardUsageID}
}

func (standardUsage) DecodeTurnUsage(env TurnEnvelope, kept []UsageValue) TurnUsage {
	if env.Projection != StandardUsageID {
		return TurnUsage{Reason: ReasonUnknownProjection}
	}
	for _, v := range kept {
		if v.Number != nil {
			return TurnUsage{Decoder: StandardUsageID, Reason: ReasonScopeUnknown}
		}
	}
	return TurnUsage{Decoder: StandardUsageID, Reason: ReasonNoNumber}
}
