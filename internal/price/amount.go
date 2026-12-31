package price

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// Units are exact picoUSD. Only the wire represents them as a decimal string.
type Units int64

func (n Units) MarshalJSON() ([]byte, error) { return json.Marshal(strconv.FormatInt(int64(n), 10)) }
func (n *Units) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v < 0 || strconv.FormatInt(v, 10) != s {
		return errors.New("invalid picoUSD")
	}
	*n = Units(v)
	return nil
}

// Amount retains exact units until the final display.
type Amount struct {
	PicoUSD         *Units         `json:"picoUSD"`
	USD             *string        `json:"usd"`
	Partial         bool           `json:"partial"`
	UnpricedRecords int            `json:"unpricedRecords"`
	Unpriced        map[string]int `json:"unpriced,omitempty"`
	Overflow        bool           `json:"overflow"`
}

func dollars(n Units) string {
	const cent = 10000000000
	q, r := int64(n)/cent, int64(n)%cent
	if r >= cent/2 {
		q++
	}
	return fmt.Sprintf("%d.%02d", q/100, q%100)
}
func (a *Amount) overflow() { a.PicoUSD = nil; a.USD = nil; a.Overflow = true; a.Partial = true }
func (a *Amount) plus(n Units) {
	if a.Overflow {
		return
	}
	if n < 0 || a.PicoUSD != nil && int64(n) > math.MaxInt64-int64(*a.PicoUSD) {
		a.overflow()
		return
	}
	if a.PicoUSD != nil {
		n += *a.PicoUSD
	}
	a.PicoUSD = &n
	usd := dollars(n)
	a.USD = &usd
}

// Add prices a known nonnegative token count once.
func (a *Amount) Add(tokens, rate int64) {
	if tokens < 0 || rate < 0 || rate != 0 && tokens > math.MaxInt64/rate {
		a.overflow()
		return
	}
	a.plus(Units(tokens * rate))
}

// Missing marks one record once for each distinct reason. Call on a record's
// temporary amount before merging it into a selection or group.
func (a *Amount) Missing(reason string) {
	if a.Unpriced == nil {
		a.Unpriced = map[string]int{}
	}
	if len(a.Unpriced) == 0 {
		a.UnpricedRecords = 1
	}
	a.Unpriced[reason] = 1
	a.Partial = true
}
func (a *Amount) Merge(b Amount) {
	if b.Overflow {
		a.overflow()
	} else if b.PicoUSD != nil {
		a.plus(*b.PicoUSD)
	}
	a.Partial = a.Partial || b.Partial
	a.UnpricedRecords += b.UnpricedRecords
	for k, n := range b.Unpriced {
		if a.Unpriced == nil {
			a.Unpriced = map[string]int{}
		}
		a.Unpriced[k] += n
	}
}

var reasons = map[string]bool{"no_price": true, "model_unknown": true, "no_kind_price": true, "tokens_unknown": true, "pricing_unavailable": true}

// Valid checks untrusted wire evidence before exact merging.
func (a Amount) Valid(records int) bool {
	if records < 0 || a.UnpricedRecords < 0 || a.UnpricedRecords > records || len(a.Unpriced) > len(reasons) {
		return false
	}
	maxReason, total := 0, 0
	for k, n := range a.Unpriced {
		if !reasons[k] || n <= 0 || n > a.UnpricedRecords {
			return false
		}
		maxReason = max(maxReason, n)
		if n > math.MaxInt-total {
			return false
		}
		total += n
	}
	if a.UnpricedRecords < maxReason || a.UnpricedRecords > total || a.UnpricedRecords > 0 && !a.Partial {
		return false
	}
	if a.Overflow {
		return a.PicoUSD == nil && a.USD == nil && a.Partial
	}
	if a.PicoUSD == nil {
		return a.USD == nil && (records == 0 || a.Partial && a.UnpricedRecords == records)
	}
	return *a.PicoUSD >= 0 && a.USD != nil && *a.USD == dollars(*a.PicoUSD)
}
