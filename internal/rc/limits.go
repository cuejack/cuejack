package rc

import (
	"context"
	"net/http"
	"time"

	"github.com/cuejack/cuejack/internal/limitsview"
	"github.com/cuejack/cuejack/internal/service"
)

// Limits is the owner's readings across machines that the limit cards'
// document is made from: limitsview.Reader, with the owner role fixed.
type Limits interface {
	LimitReadings(ctx context.Context) ([]service.ReadingsPart, error)
	UsageStaleAfter(provider string) time.Duration
	UsageLongestWindow(provider string) int
	ProviderName(provider string) string
}

func (o ownerService) LimitReadings(ctx context.Context) ([]service.ReadingsPart, error) {
	return asOwner(o.s.LimitReadings(ctx, service.Owner))
}

func (o ownerService) UsageStaleAfter(provider string) time.Duration {
	return o.s.UsageStaleAfter(provider)
}

func (o ownerService) ProviderName(provider string) string { return o.s.ProviderName(provider) }

func (o ownerService) UsageLongestWindow(provider string) int {
	return o.s.UsageLongestWindow(provider)
}

// limitsViewArgs are the number of a device's ask.
type limitsViewArgs struct {
	Seq int64 `json:"seq"`
}

// limitsOp runs `limits.view`; ok is false for another op.
func (s *Server) limitsOp(ctx context.Context, op string, args []byte) (int, []byte, bool) {
	if op != "limits.view" {
		return 0, nil, false
	}
	var in limitsViewArgs
	if !decodeArgs(args, &in) {
		status, body := badArgs("seq")
		return status, body, true
	}
	if in.Seq < 0 || in.Seq > maxSeq {
		status, body := errorReply(http.StatusBadRequest, "seq must be a number from 0 to 2^53.")
		return status, body, true
	}
	ctx, cancel := context.WithTimeout(ctx, usageWait)
	defer cancel()
	now := time.Now()
	if s.clock != nil {
		now = s.clock()
	}
	v, err := limitsview.Read(ctx, s.owner, in.Seq, now)
	if err != nil {
		status, body := errorReply(errorStatus(err))
		return status, body, true
	}
	return http.StatusOK, encodeBody(v), true
}
