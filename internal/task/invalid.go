package task

import "errors"

// Rule is the kind of rule a request field broke (Cause).
type Rule int

const (
	// RuleMissing: the field is required and was not given (or is blank).
	RuleMissing Rule = iota + 1
	// RuleTooLong: the field has Size bytes, more than Limit.
	RuleTooLong
	// RuleTooMany: the field has Size items, more than Limit.
	RuleTooMany
	// RuleBadValue: the field's value is not one the rule admits.
	RuleBadValue
	// RuleNotAbsolute: the path is not absolute and clean.
	RuleNotAbsolute
	// RuleNotDirectory: the path is no existing directory (the service's
	// check).
	RuleNotDirectory
	// RuleNotWith: the field does not go with With.
	RuleNotWith
	// RuleNeeds: the field needs With too.
	RuleNeeds
	// RuleContextDiffers: the field differs from the context's value Has.
	RuleContextDiffers
	// RuleRepeated: the value (Given) is given twice where each must differ.
	RuleRepeated
	// RuleContextHasNone: the context has no such thing (no workspace or
	// no worktree), so the field does not apply.
	RuleContextHasNone
)

// Cause is one rule that one field of a request broke, as typed data: the
// service builds the agent's text from it, never from an error string.
type Cause struct {
	// Field is the request field as the agent tools name it (contextId,
	// base, worktree, ...).
	Field string
	Rule  Rule
	// Given is the value as given, only for a field whose value is safe to
	// show (an id, a name, a path, a setting); never a brief, a text or
	// file content.
	Given string
	// Has is the context's value (RuleContextDiffers).
	Has string
	// With is the other field (RuleNotWith, RuleNeeds).
	With string
	// Size and Limit are the measured size and its bound (RuleTooLong,
	// RuleTooMany).
	Size, Limit int
}

// Invalid is ErrInvalid with its causes: every field that broke a rule,
// in the order the request's check found them.
type Invalid struct{ Causes []Cause }

func (e *Invalid) Error() string { return "invalid request" }

// Is makes an Invalid match ErrInvalid.
func (e *Invalid) Is(target error) bool { return target == ErrInvalid }

// CausesOf returns the causes an error carries, or nil for one without
// them.
func CausesOf(err error) []Cause {
	var e *Invalid
	if errors.As(err, &e) {
		return e.Causes
	}
	return nil
}

// causes collects a request's causes while its check runs.
type causes []Cause

func (c *causes) add(x Cause) { *c = append(*c, x) }

// short adds the cause of a field that must be 1 to 256 bytes, not blank.
func (c *causes) short(field, v string) {
	switch {
	case len(v) > 256:
		c.add(Cause{Field: field, Rule: RuleTooLong, Size: len(v), Limit: 256})
	case !short(v):
		c.add(Cause{Field: field, Rule: RuleMissing})
	}
}

// notWith adds field-not-with-other when the field is given.
func (c *causes) notWith(given bool, field, value, other string) {
	if given {
		c.add(Cause{Field: field, Rule: RuleNotWith, Given: value, With: other})
	}
}

// err is the Invalid of the causes, nil without one.
func (c causes) err() error {
	if len(c) == 0 {
		return nil
	}
	return &Invalid{Causes: c}
}
