package rc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// Usage is the owner's usage read that the shaped usage view is made
// from: usageview.Reader, with the owner role fixed.
type Usage interface {
	// UsageZone resolves a zone; a zone that this machine does not know
	// is its error.
	UsageZone(zone string) (string, *time.Location, error)
	// Usage is the owner's usage read across machines.
	Usage(ctx context.Context, q service.UsageQuery) (service.UsageAnswer, error)
	// HarnessName is a harness's name on the owner's screens.
	HarnessName(key string) string
}

func (o ownerService) HarnessName(key string) string { return o.s.HarnessName(key) }

func (o ownerService) UsageZone(zone string) (string, *time.Location, error) {
	return o.s.UsageZone(zone)
}

func (o ownerService) Usage(ctx context.Context, q service.UsageQuery) (service.UsageAnswer, error) {
	return asOwner(o.s.Usage(ctx, service.Owner, q))
}

// UsageViewWait bounds one usage view: the read waits at most 8 s for
// the paired machines, and the device's read has 15 s in all, so the
// Mac's refusal comes before the device gives up.
const UsageViewWait = 12 * time.Second

// usageWait is UsageViewWait; tests shorten it.
var usageWait = UsageViewWait

// maxSeq is the largest ask number: a whole number that JSON readers
// keep (2^53).
const maxSeq = 1 << 53

// usageViewArgs are the selection of a usage view, the device's time
// zone and the number of its ask.
type usageViewArgs struct {
	Period  string `json:"period"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	By      string `json:"by"`
	Machine string `json:"machine,omitempty"`
	Zone    string `json:"zone"`
	Seq     int64  `json:"seq"`
}

// usageOp runs `usage.view`; ok is false for another op.
// The answer is the document of usageview.Read as the owner socket gives
// it: nothing is shaped or cut here.
func (s *Server) usageOp(ctx context.Context, op string, args []byte) (int, []byte, bool) {
	if op != "usage.view" {
		return 0, nil, false
	}
	var in usageViewArgs
	if !decodeArgs(args, &in) {
		status, body := badArgs("period, by, zone, seq and, for a range, from and to")
		return status, body, true
	}
	// The device's days are its own zone's:
	// an ask without one would get this Mac's zone, so it is refused.
	if in.Zone == "" {
		status, body := errorReply(http.StatusBadRequest, "A usage view names the time zone of the device.")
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
	sel := usageview.Selection{Period: in.Period, From: in.From, To: in.To, By: in.By, Machine: in.Machine, Zone: in.Zone}
	v, err := usageview.Read(ctx, s.owner, sel, in.Seq, now)
	if err != nil {
		status, message := errorStatus(err)
		// 404 on this channel says "this Mac does not have the
		// operation", which the device shows as a Mac that needs a newer
		// Cuejack. A machine that the selection names and this Mac does
		// not know is a bad selection.
		var e *service.Error
		if errors.As(err, &e) && e.Code == service.NotFound {
			status = http.StatusBadRequest
		}
		status, body := errorReply(status, message)
		return status, body, true
	}
	return http.StatusOK, encodeBody(v), true
}
