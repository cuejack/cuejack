package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/cuejack/cuejack/internal/federation"
	"github.com/cuejack/cuejack/internal/harness"
	"github.com/cuejack/cuejack/internal/price"
	"github.com/cuejack/cuejack/internal/task"
)

// SetPrices supplies the daemon's reader before the sockets serve.
func (s *Service) SetPrices(p *price.Manager) { s.prices = p }

// wantPrices tells the price loop the models of usage that was recorded or
// read, so a model without a price gets an early check. It never waits.
func (s *Service) wantPrices(models map[string]bool) {
	if s.prices != nil && len(models) > 0 {
		s.prices.Want(slices.Collect(maps.Keys(models))...)
	}
}

// addPrice folds selected rows at this record's instant. The temporary amount
// deduplicates record evidence across its rows.
func (u *UsageSum) addPrice(r task.UsageRecord, rows []task.ModelUsage, table *price.Snapshot) {
	a := price.Amount{}
	switch {
	case !table.Available():
		a.Missing("pricing_unavailable")
	case r.State != task.UsageReported:
		a.Missing("tokens_unknown")
	default:
		if rows == nil {
			rows = r.Models
		}
		if len(rows) == 0 || r.Partial != "" {
			a.Missing("tokens_unknown")
		}
		for _, m := range rows {
			rates, ok := table.Lookup(m.Model, r.At)
			if m.Model == "" {
				a.Missing("model_unknown")
			} else if !ok {
				a.Missing("no_price")
			}
			for i, c := range [4]task.TokenCount{m.Input, m.Output, m.CacheRead, m.CacheWrite} {
				if c.State != harness.TokensReported || c.Tokens == nil || *c.Tokens < 0 {
					a.Missing("tokens_unknown")
					continue
				}
				if r.Caveat == harness.CaveatZeroOrMissing && *c.Tokens == 0 {
					a.Missing("tokens_unknown")
				}
				if !ok {
					continue
				}
				if *c.Tokens == 0 {
					a.Add(0, 0)
				} else if rates[i] == nil {
					a.Missing("no_kind_price")
				} else {
					a.Add(*c.Tokens, *rates[i])
				}
			}
		}
	}
	if u.Amount == nil {
		u.Amount = &price.Amount{}
	}
	u.Amount.Merge(a)
}

func usageShape(a UsageAnswer) int {
	if a.Total.Amount != nil {
		return federation.UsagePriceShape
	}
	return federation.UsageShape
}

// validateUsagePrice checks the admitted projection and its bounded numeric
// scalars. Token shape never accepts added price members.
func validateUsagePrice(a UsageAnswer, priced bool) error {
	bad := errors.New("invalid usage price projection")
	for _, m := range a.Machines {
		if priced {
			if m.Prices == nil || !price.InfoValid(*m.Prices) {
				return bad
			}
		} else if m.Prices != nil {
			return bad
		}
	}
	sums := []UsageSum{a.Total}
	for _, g := range a.Groups {
		sums = append(sums, g.UsageSum)
	}
	if a.Rest != nil {
		sums = append(sums, *a.Rest)
	}
	if d := a.Days; d != nil {
		for _, g := range d.Groups {
			sums = append(sums, g.UsageSum)
		}
		if d.Rest != nil {
			sums = append(sums, *d.Rest)
		}
		if c := d.GroupsCut; c != nil && (c.Shown < 0 || c.Of < c.Shown || c.Shown != len(d.Groups)) {
			return bad
		}
	}
	for _, u := range sums {
		if u.Records < 0 || u.FallbackModelRecords < 0 || u.FallbackModelRecords > u.Records {
			return bad
		}
		for _, m := range []map[string]int{u.UnknownRecords, u.PartialRecords, u.Caveats} {
			for _, n := range m {
				if n < 0 || n > u.Records {
					return bad
				}
			}
		}
		for _, k := range u.kinds() {
			if k.Incomplete < 0 || k.NotGiven < 0 || k.Tokens != nil && *k.Tokens < 0 || k.Overflow && (k.Tokens != nil || !k.Partial) {
				return bad
			}
		}
		if priced {
			if u.Amount == nil || !u.Amount.Valid(u.Records) {
				return bad
			}
		} else if u.Amount != nil {
			return bad
		}
	}
	d := a.Declared
	for _, n := range []int{d.Records, d.NotRecorded, d.AsObserved} {
		if n < 0 || n > a.Total.Records {
			return bad
		}
	}
	for _, m := range []map[string]int{d.Includes, d.ModelUnknown} {
		for _, n := range m {
			if n < 0 || n > a.Total.Records {
				return bad
			}
		}
	}
	for _, n := range a.NotCounted {
		if n.Untimed < 0 || n.Records != nil && *n.Records < 0 || n.Count != nil && *n.Count < 0 {
			return bad
		}
	}
	for _, m := range a.Machines {
		for _, l := range m.Loss {
			if l.Count < 0 || l.Series < 0 {
				return bad
			}
		}
	}
	if c := a.GroupsCut; c != nil && (c.Shown < 0 || c.Of < c.Shown || c.Shown != len(a.Groups)) {
		return bad
	}
	return nil
}

// A lacking mark belongs only to a shown group, never to the known sum that
// moves into rest. Use the same projection for all wire size checks and writes.
func (g UsageGroup) MarshalJSON() ([]byte, error) {
	type group UsageGroup
	copy := group(g)
	if g.Lacking {
		for _, k := range copy.UsageSum.kinds() {
			k.Partial = true
		}
		if g.Amount != nil {
			a := *g.Amount
			a.Partial = true
			copy.Amount = &a
		}
	}
	return json.Marshal(copy)
}

// MaxPriceWait bounds an asked price refresh: one 30 s fetch in progress,
// then this answer.
const MaxPriceWait = 45 * time.Second

// RefreshPrices asks the daemon's price loop to check reference prices now
// and answers what changed. Owner only. A stored --price-refresh false
// refuses with that reason; a repeat within price.Floor answers the last
// attempt.
func (s *Service) RefreshPrices(ctx context.Context, role Role) (price.Result, error) {
	if err := require(role, Owner, "refreshing prices"); err != nil {
		return price.Result{}, err
	}
	settings, err := s.store.Settings(ctx)
	if err != nil {
		return price.Result{}, translate(err, messages{})
	}
	if !settings.RefreshesPrices() {
		return price.Result{}, fail(Conflict, "price refresh is off: admin settings --price-refresh false. Turn it on with admin settings --price-refresh true and restart the daemon.")
	}
	if s.prices == nil {
		return price.Result{}, fail(Unavailable, "this daemon has no price loop")
	}
	wait, cancel := context.WithTimeout(ctx, MaxPriceWait)
	defer cancel()
	out, err := s.prices.Refresh(wait)
	switch {
	case errors.Is(err, price.ErrDisabled):
		return out, fail(Conflict, err.Error())
	case errors.Is(err, price.ErrUnavailable):
		return out, fail(Unavailable, err.Error())
	case err != nil && ctx.Err() == nil:
		return out, fail(Unavailable, "the price refresh did not answer within 45 s; it can still finish. Run the command again in a minute.")
	case err != nil:
		return out, ErrCancelled
	}
	return out, nil
}
