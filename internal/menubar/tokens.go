package menubar

import (
	"context"
	"errors"
	"time"

	"github.com/cuejack/cuejack/internal/service"
	"github.com/cuejack/cuejack/internal/usageview"
)

// The Tokens card and page of the Usage tab (menubar-usage.md). The daemon
// shapes the view (usage-view.md): this file asks for it, keeps the last
// good one over a failed read, and gives a harness its readable name. It
// makes no figure and no query of its own.

// Periods of the Tokens page.
const (
	PeriodToday = usageview.PeriodToday
	Period7     = usageview.Period7
	Period30    = usageview.Period30
	PeriodRange = usageview.PeriodRange
)

// TokenSelection is what the page asks for: the view's selection. The
// menu bar names no zone, so days are the daemon's local days.
type TokenSelection = usageview.Selection

// TokensView is the model of the Tokens card and page: the daemon's view
// and the state of the read. The view is the last good read's: a failed
// read keeps it and sets Failed. Read is false before the first good
// read. Seq and Asked are the number and the selection of the ask that the
// last attempt answered: a failed attempt keeps the last good view and its
// selection, so the page knows its ask's answer only by these two. At is
// the time of the last attempt; the view's AsOf is the time of the last
// good read.
type TokensView struct {
	usageview.View
	Asked  TokenSelection `json:"asked"`
	Read   bool           `json:"read"`
	Failed bool           `json:"failed,omitempty"`
	At     string         `json:"at"`
}

// unreadTokens is the view before a first good read: its selection and no
// figure.
func unreadTokens(sel TokenSelection) TokensView {
	return TokensView{View: usageview.View{Selection: sel, Days: []usageview.Day{}, Spark: []usageview.Day{}, Ticks: []usageview.Tick{},
		Groups: []usageview.Group{}, Machines: []usageview.Machine{}}}
}

// Tokens are read at once when the page asks, then at most once a minute
// while the popover is open; a read has tokensTimeout, which covers the
// daemon's own wait for the paired machines (8 s). Tests shorten them.
var tokensEvery, tokensTimeout = time.Minute, 12 * time.Second

// tokensDue says whether this poll reads the tokens.
func (c *Controller) tokensDue(open bool) bool {
	return c.tokensAsked && open && c.Model.Online && (c.tokensNow || time.Since(c.tokensAt) >= tokensEvery)
}

// readTokens reads the view of the asked selection from the daemon and
// puts it in the model.
func (c *Controller) readTokens(parent context.Context) Model {
	now := time.Now()
	if c.clock != nil {
		now = c.clock()
	}
	c.tokensAt, c.tokensNow = time.Now(), false
	sel, seq := c.tokenSel, c.tokenSeq
	got, err := within(parent, tokensTimeout, func(ctx context.Context) (usageview.View, error) { return c.Client.UsageView(ctx, sel, seq) })
	view := TokensView{View: got, Read: true}
	if err != nil {
		view = unreadTokens(sel)
		if c.Model.Tokens != nil {
			view = *c.Model.Tokens
		}
		view.Failed, view.Seq = true, seq
		var refused *service.Error
		if errors.As(err, &refused) && refused.Code == service.InvalidArgument {
			c.tokensAsked = false
		}
	}
	view.Asked, view.At = sel, now.UTC().Format(time.RFC3339Nano)
	c.Model.Tokens = &view
	return c.Model
}

// askTokens records the selection the page asked for; the poll after the
// action reads it.
func (c *Controller) askTokens(a Action) error {
	c.tokenSel = TokenSelection{Period: a.Period, From: a.From, To: a.To, By: a.By, Machine: a.Machine}
	c.tokenSeq, c.tokensAsked, c.tokensNow = *a.Seq, true, true
	c.limitsNow = c.limitsNow || c.limits == nil || c.limitsFailed
	return nil
}
