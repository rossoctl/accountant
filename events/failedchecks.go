package events

import (
	"encoding/json"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// checkNames is the closed list of names acct.failed_checks[].name may hold (docs/events/events.md
// §6.8.1, the table at line 558): the accountant's Check* constants. A name outside it becomes "other"
// (E1). TestFailedCheckNamesMatchConstants compares this set with every accountant.Check* constant, so a
// new check that this map does not list fails the test instead of becoming "other" unseen.
var checkNames = map[string]bool{
	accountant.CheckSum:          true,
	accountant.CheckUniqueChange: true,
	accountant.CheckSpans:        true,
	accountant.CheckConservation: true,
	accountant.CheckSharedWarm:   true,
	accountant.CheckBadUsage:     true,
	accountant.CheckRatioRange:   true,
	accountant.CheckMediaUnseen:  true,
	accountant.CheckBreakpoints:  true,
	accountant.CheckMediaTokens:  true,
	accountant.CheckOpaqueTokens: true,
	accountant.CheckSizeTokens:   true,
	accountant.CheckSizeRange:    true,
}

// checkNameOrOther returns name when it is one of the accountant's Check* constants, else "other" (E1).
func checkNameOrOther(name string) string {
	if checkNames[name] {
		return name
	}
	return "other"
}

// failedCheckJSON is one item of the acct.failed_checks list (docs/events/events.md §6.8.1). Each number
// is a pointer so that an absent number is omitted and a real 0 is sent (E4: 0 is a real value for sum's
// want, so omitempty on a plain int would be wrong; omitempty on a pointer drops only nil). name and
// fatal are always present. operator, section and unit are omitted when empty.
type failedCheckJSON struct {
	Name     string `json:"name"`
	Fatal    bool   `json:"fatal"`
	Operator string `json:"operator,omitempty"`
	Section  string `json:"section,omitempty"`
	Unit     string `json:"unit,omitempty"`

	Index *int `json:"index,omitempty"`

	Want      *int `json:"want,omitempty"`
	WantAfter *int `json:"want_after,omitempty"`
	Got       *int `json:"got,omitempty"`
	GotAfter  *int `json:"got_after,omitempty"`
	Claims    *int `json:"claims,omitempty"`

	Limit      *int `json:"limit,omitempty"`
	LimitAfter *int `json:"limit_after,omitempty"`

	Tokens      *int `json:"tokens,omitempty"`
	TokensAfter *int `json:"tokens_after,omitempty"`
	Bytes       *int `json:"bytes,omitempty"`
	BytesAfter  *int `json:"bytes_after,omitempty"`

	RatioMin *float64 `json:"ratio_min,omitempty"`
	RatioMax *float64 `json:"ratio_max,omitempty"`
}

// failedCheckItem turns one CheckFailure into its JSON item. It reads only the typed fields of
// CheckFailure (#90); it never parses Detail, a formatted string (§6.8.1). unit comes from Unit(), which
// depends only on the check name, so the module keeps no table of its own. operator is validated against
// the host's operator allowlist (the same allowlist as acct.ops[].operator); an operator outside it
// becomes "other". section is a §6 section enum.
func failedCheckItem(c accountant.CheckFailure, operators []string) failedCheckJSON {
	item := failedCheckJSON{
		Name:        checkNameOrOther(c.Check),
		Fatal:       c.Fatal(),
		Unit:        c.Unit(),
		Index:       c.Index,
		Want:        c.Want,
		WantAfter:   c.WantAfter,
		Got:         c.Got,
		GotAfter:    c.GotAfter,
		Claims:      c.Claims,
		Limit:       c.Limit,
		LimitAfter:  c.LimitAfter,
		Tokens:      c.Tokens,
		TokensAfter: c.TokensAfter,
		Bytes:       c.Bytes,
		BytesAfter:  c.BytesAfter,
		RatioMin:    c.RatioMin,
		RatioMax:    c.RatioMax,
	}
	if c.Operator != "" {
		item.Operator = nameOrOther(c.Operator, operators)
	}
	if c.Section != "" {
		item.Section = enumOrOther(string(c.Section), sectionValues...)
	}
	return item
}

// failedChecksJSON builds the acct.failed_checks list value: a JSON array of one object per CheckFailure
// (docs/events/events.md §6.8.1). An empty list is "[]": it means every check passed.
func failedChecksJSON(checks []accountant.CheckFailure, operators []string) (string, error) {
	items := make([]failedCheckJSON, 0, len(checks))
	for _, c := range checks {
		items = append(items, failedCheckItem(c, operators))
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// encodeFailedChecks appends the acct.failed_checks attribute to dst and returns the result
// (docs/events/events.md §6.8.1). The caller passes res.Checks only when Compute ran (acct.computed is
// true); it does not call this function for a request with no Result. An empty checks slice still emits
// the attribute as "[]", because an empty list means every check passed. names.Operators is the operator
// allowlist, the same one acct.ops[].operator uses.
func encodeFailedChecks(dst []attribute.KeyValue, checks []accountant.CheckFailure, names Names) []attribute.KeyValue {
	if s, err := failedChecksJSON(checks, names.Operators); err == nil {
		dst = append(dst, attribute.String("acct.failed_checks", s))
	}
	return dst
}
