package events

import (
	"fmt"
	"regexp"
)

// extraKeyPattern is the format of an extra's key and of an Enum value (docs/events/events.md §6.12.4).
var extraKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// maxExtras is the limit on declared extras and on extra values in one event (docs/events/events.md
// §6.12.8).
const maxExtras = 64

// extraKind names the kind of an ExtraType.
type extraKind int

const (
	extraInt extraKind = iota
	extraFloat
	extraBool
	extraDuration
	extraEnum
	extraHashed
)

// ExtraType declares the type of one host extra (docs/events/events.md §6.12.3). There is no free string
// type: Enum is the closest, and it is checked against a fixed list.
type ExtraType struct {
	kind   extraKind
	values []string // Enum only
}

// Int, Float, Bool, Duration and Hashed are the non-enum extra types (docs/events/events.md §6.12.3).
var (
	Int      = ExtraType{kind: extraInt}
	Float    = ExtraType{kind: extraFloat}
	Bool     = ExtraType{kind: extraBool}
	Duration = ExtraType{kind: extraDuration}
	Hashed   = ExtraType{kind: extraHashed}
)

// Enum declares an extra whose value is one of values, sent as a string; a value outside the list
// becomes "other" (docs/events/events.md §6.12.3).
func Enum(values ...string) ExtraType {
	cp := make([]string, len(values))
	copy(cp, values)
	return ExtraType{kind: extraEnum, values: cp}
}

// checkExtraKey reports an error if key does not match the format of docs/events/events.md §6.12.4.
func checkExtraKey(key string) error {
	if !extraKeyPattern.MatchString(key) {
		return fmt.Errorf("events: extra key %q does not match %s", key, extraKeyPattern)
	}
	return nil
}

// checkEnumValues reports an error if any value does not match the enum-value format of
// docs/events/events.md §6.12.4 (the same pattern as an extra key).
func checkEnumValues(values []string) error {
	for _, v := range values {
		if !extraKeyPattern.MatchString(v) {
			return fmt.Errorf("events: enum value %q does not match %s", v, extraKeyPattern)
		}
	}
	return nil
}
