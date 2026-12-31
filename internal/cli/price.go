package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/cuejack/cuejack/internal/price"
)

func init() {
	register(
		command{"price", "refresh", "Check public reference prices now and say what changed. A repeat within 10 minutes shows the last check", priceRefresh},
	)
}

// priceRefresh asks the daemon to check reference prices now.
func priceRefresh(ctx context.Context, e *env, args []string) error {
	f := e.flags("price refresh", ownerOnly)
	if err := f.parse(args); err != nil {
		return err
	}
	c := f.client()
	defer c.Close()
	out, err := c.RefreshPrices(ctx)
	if err != nil {
		return err
	}
	return f.print(out, func(w io.Writer) { fmt.Fprint(w, priceResultText(out)) })
}

// priceResultText says one refresh attempt in plain words.
func priceResultText(r price.Result) string {
	var b strings.Builder
	if r.Repeat {
		fmt.Fprintf(&b, "No new fetch: the last check was less than 10 minutes ago, at %s. Its result:\n", r.At)
	}
	if r.State == "failed" {
		fmt.Fprintf(&b, "price refresh failed: %s\n", r.Reason)
		fmt.Fprintln(&b, "The last prices stay in effect. The daemon tries again within a day.")
		return b.String()
	}
	switch r.State {
	case "partial":
		// The result does not say which rates stayed and which became
		// unknown, so the text claims neither.
		fmt.Fprintln(&b, "prices: partial (some quotes in the answer could not be used)")
	default:
		fmt.Fprintln(&b, "prices: checked")
	}
	if r.CheckedAt != "" {
		fmt.Fprintf(&b, "last full check: %s\n", r.CheckedAt)
	}
	// of is the number of models that ids are the first of.
	list := func(word string, ids []string, of int) {
		if len(ids) == 0 {
			return
		}
		// Each id is one quoted value: control characters are escaped,
		// so a quoted id cannot add lines or act on the terminal.
		safe := make([]string, len(ids))
		for i, id := range ids {
			safe[i] = strconv.Quote(id)
		}
		noun := "models"
		if of == 1 {
			noun = "model"
		}
		more := ""
		if of > len(ids) {
			more = fmt.Sprintf(" and %d more", of-len(ids))
		}
		fmt.Fprintf(&b, "%s %d %s: %s%s\n", word, of, noun, strings.Join(safe, ", "), more)
	}
	list("quotes not used for", r.Unread, r.UnreadCount)
	list("new prices for", r.Admitted, len(r.Admitted))
	list("rates changed for", r.Changed, len(r.Changed))
	if len(r.Admitted)+len(r.Changed) == 0 {
		fmt.Fprintln(&b, "no rate changed")
	}
	return b.String()
}
