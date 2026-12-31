package local

import (
	"slices"
	"testing"

	"github.com/cuejack/cuejack/internal/federation"
)

// Every code a refusal of this listener can carry is in
// federation.RefusalCodes, so a diagnosis keeps it; any other is "other".
func TestRefusalCodesCoverTheService(t *testing.T) {
	t.Parallel()
	codes := []string{"unauthenticated", "too_many_requests"}
	for c := range statusOf {
		codes = append(codes, string(c))
	}
	for _, c := range codes {
		if !slices.Contains(federation.RefusalCodes, c) {
			t.Errorf("refusal code %q is not in federation.RefusalCodes", c)
		}
	}
}
