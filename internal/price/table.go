// Package price applies dated reference prices. It never stores usage or money.
package price

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed table.json
var files embed.FS

const (
	MaxCache   = 4 << 20
	MaxEntries = 4096
	maxID      = 128 // bytes of a model id
	Source     = "https://models.dev/api.json"
)

// Entry is reviewed data or one admitted observation.
type Entry struct {
	From             string            `json:"from"`
	Input            *string           `json:"input,omitempty"`
	Output           *string           `json:"output,omitempty"`
	CacheRead        *string           `json:"cacheRead,omitempty"`
	CacheWrite       *string           `json:"cacheWrite,omitempty"`
	Unknown          bool              `json:"unknown,omitempty"`
	Provider         string            `json:"provider,omitempty"`
	Source           string            `json:"source"`
	Read             string            `json:"read"`
	Basis            string            `json:"basis"`
	RawCost          map[string]string `json:"rawCost,omitempty"`
	CacheWritePolicy *Recipe           `json:"cacheWritePolicy,omitempty"`
	RefreshUntil     string            `json:"refreshUntil,omitempty"`
	Note             string            `json:"note,omitempty"`
	// release is the provider's release day for an admitted quote, read
	// from the response and never saved.
	release time.Time
}

type Recipe struct {
	Field    string `json:"field"`
	Multiply string `json:"multiply"`
}

// Provider is a reviewed models.dev provider. Its recipe applies to the
// models that refresh admits from it without a reviewed entry.
type Provider struct {
	CacheWritePolicy *Recipe `json:"cacheWritePolicy,omitempty"`
}
type table struct {
	Version   string              `json:"version"`
	Currency  string              `json:"currency"`
	Unit      string              `json:"unit"`
	Rules     string              `json:"rules"`
	Providers map[string]Provider `json:"providers"`
	Models    map[string][]Entry  `json:"models"`
}

// Info describes this machine's snapshot, not the upstream's freshness.
type Info struct {
	Table     string `json:"table"`
	CheckedAt string `json:"checkedAt,omitempty"`
	State     string `json:"state"`
}

// Snapshot is immutable after publication. A read pins one pointer.
type Snapshot struct {
	models map[string][]Entry
	info   Info
}

func (s *Snapshot) Info() Info { return s.info }

// has says whether the model has any entry. A model with one can still be
// without a price at an instant (before its release, after a stop), which no
// check changes.
func (s *Snapshot) has(id string) bool { return len(s.models[id]) > 0 }
func (s *Snapshot) Available() bool    { return s.info.State != "unavailable" }

var floor = func() table {
	b, err := files.ReadFile("table.json")
	if err != nil {
		panic(err)
	}
	var t table
	if err := json.Unmarshal(b, &t); err != nil {
		panic(err)
	}
	if err := validate(t.Models); err != nil {
		panic(err)
	}
	for _, p := range t.Providers {
		if err := validRecipe(p.CacheWritePolicy); err != nil {
			panic(err)
		}
	}
	for id, list := range t.Models {
		for _, e := range list {
			// A stop entry (unknown) quotes no provider.
			if _, ok := t.Providers[list[0].Provider]; !ok || !e.Unknown && e.Provider != list[0].Provider {
				panic("price: model " + id + " has an unreviewed or mixed provider")
			}
		}
	}
	return t
}()

// Embedded is the reviewed floor, without any claim about lost saved history.
var embedded = snapshot(nil, Info{State: "embedded"})

func Embedded() *Snapshot { return embedded }

func snapshot(saved map[string][]Entry, info Info) *Snapshot {
	models := map[string][]Entry{}
	for id, list := range saved {
		models[id] = append([]Entry(nil), list...)
	}
	for id, list := range floor.Models {
		for _, e := range list {
			found := false
			for i, old := range models[id] {
				if instant(old.From).Equal(instant(e.From)) {
					models[id][i] = e
					found = true
					break
				}
			}
			if !found {
				models[id] = append(models[id], e)
			}
		}
	}
	for id := range models {
		sort.Slice(models[id], func(i, j int) bool { return instant(models[id][i].From).Before(instant(models[id][j].From)) })
	}
	b, _ := json.Marshal(models)
	h := sha256.Sum256(b)
	info.Table = floor.Version + ":" + hex.EncodeToString(h[:12])
	return &Snapshot{models: models, info: info}
}
func instant(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }

// Rates are integer micro-USD per million tokens, with missing kinds distinct.
type Rates [4]*int64

func (s *Snapshot) Lookup(id, at string) (Rates, bool) {
	var out Rates
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || !s.Available() {
		return out, false
	}
	list := s.models[id]
	var selected *Entry
	for i := range list {
		if !instant(list[i].From).After(t) {
			selected = &list[i]
		}
	}
	if selected == nil || selected.Unknown {
		return out, false
	}
	for i, v := range selected.values() {
		if v != nil {
			n, _ := rate(*v)
			out[i] = &n
		}
	}
	return out, true
}
func (e Entry) values() [4]*string { return [4]*string{e.Input, e.Output, e.CacheRead, e.CacheWrite} }

// rate admits a nonnegative decimal exactly representable in six places.
func rate(s string) (int64, error) {
	if len(s) == 0 || len(s) > 32 {
		return 0, errors.New("invalid rate")
	}
	// JSON numeric syntax excludes fractions and permits exact exponent notation.
	if !json.Valid([]byte(s)) {
		return 0, errors.New("invalid rate")
	}
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		coefficient, ok := new(big.Rat).SetString(s[:i])
		if !ok {
			return 0, errors.New("invalid rate")
		}
		if coefficient.Sign() == 0 {
			return 0, nil
		}
		exponent, err := strconv.Atoi(s[i+1:])
		// A nonzero coefficient of at most 32 bytes cannot produce a bounded
		// six-place rate outside this exponent range. Avoid huge big.Int powers.
		if err != nil || exponent < -32 || exponent > 32 {
			return 0, errors.New("invalid rate")
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 || r.Cmp(big.NewRat(1000, 1)) > 0 {
		return 0, errors.New("invalid rate")
	}
	r.Mul(r, big.NewRat(1000000, 1))
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, errors.New("invalid rate precision")
	}
	return r.Num().Int64(), nil
}
func normalize(s, mult string) (string, error) {
	n, err := rate(s)
	if err != nil {
		return "", err
	}
	m, err := rate(mult)
	if err != nil {
		return "", err
	}
	r := new(big.Rat).Mul(big.NewRat(n, 1000000), big.NewRat(m, 1000000))
	value := r.FloatString(6)
	// Reject a normalized result requiring more than six places.
	exact, _ := new(big.Rat).SetString(value)
	if r.Cmp(exact) != 0 {
		return "", errors.New("invalid normalized precision")
	}
	if _, err := rate(value); err != nil {
		return "", err
	}
	return value, nil
}
func validate(models map[string][]Entry) error {
	count := 0
	for id, list := range models {
		if len(id) == 0 || len(id) > maxID {
			return errors.New("invalid model")
		}
		seen := map[time.Time]bool{}
		for _, e := range list {
			count++
			at, err := time.Parse(time.RFC3339Nano, e.From)
			if err != nil || len(e.From) > 64 || len(e.RefreshUntil) > 64 || seen[at.UTC()] || len(e.Source) > 512 || len(e.Note) > 512 || len(e.Read) > 64 || len(e.Basis) > 64 || len(e.Provider) > 128 {
				return errors.New("invalid entry")
			}
			seen[at.UTC()] = true
			for _, v := range e.values() {
				if v != nil {
					if _, err := rate(*v); err != nil {
						return err
					}
				}
			}
			if !e.Unknown && (e.Input == nil || e.Output == nil) {
				return errors.New("missing base rate")
			}
			if len(e.RawCost) > 4 {
				return errors.New("invalid raw rates")
			}
			for k, v := range e.RawCost {
				if k != "input" && k != "output" && k != "cache_read" && k != "cache_write" {
					return errors.New("invalid raw kind")
				}
				if _, err := rate(v); err != nil {
					return err
				}
			}
			if e.RefreshUntil != "" {
				if _, err := time.Parse(time.RFC3339Nano, e.RefreshUntil); err != nil {
					return err
				}
			}
			if err := validRecipe(e.CacheWritePolicy); err != nil {
				return err
			}
		}
	}
	if count > MaxEntries {
		return fmt.Errorf("price history exceeds %d entries", MaxEntries)
	}
	return nil
}
func validRecipe(r *Recipe) error {
	if r == nil {
		return nil
	}
	if r.Field != "cache_write" {
		return errors.New("invalid recipe")
	}
	_, err := rate(r.Multiply)
	return err
}
