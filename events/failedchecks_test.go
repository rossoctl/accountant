package events

import (
	"encoding/json"
	"testing"

	"github.com/rossoctl/accountant"
	"go.opentelemetry.io/otel/attribute"
)

// failedCheckMaps parses the acct.failed_checks JSON attribute into generic maps, so a test can assert
// both a value and the presence of a key.
func failedCheckMaps(t *testing.T, kvs []attribute.KeyValue) []map[string]any {
	t.Helper()
	s := kvString(t, kvs, "acct.failed_checks")
	var items []map[string]any
	if err := json.Unmarshal([]byte(s), &items); err != nil {
		t.Fatalf("acct.failed_checks is not valid JSON: %v (%q)", err, s)
	}
	return items
}

// TestFailedCheckNamesMatchConstants compares the module's closed list of check names with every
// accountant.Check* constant (docs/events/events.md §6.8.1, line 558: "A module test compares this list
// with the constants, so a new check cannot become other unseen"). If the accountant adds a Check*
// constant, add it both here and to checkNames, or this test fails.
func TestFailedCheckNamesMatchConstants(t *testing.T) {
	allConstants := []string{
		accountant.CheckSum,
		accountant.CheckUniqueChange,
		accountant.CheckSpans,
		accountant.CheckConservation,
		accountant.CheckSharedWarm,
		accountant.CheckBadUsage,
		accountant.CheckRatioRange,
		accountant.CheckMediaUnseen,
		accountant.CheckBreakpoints,
		accountant.CheckMediaTokens,
		accountant.CheckOpaqueTokens,
		accountant.CheckSizeTokens,
		accountant.CheckSizeRange,
	}
	if len(allConstants) != len(checkNames) {
		t.Fatalf("checkNames has %d names, the constant list has %d; they must match exactly", len(checkNames), len(allConstants))
	}
	for _, c := range allConstants {
		if !checkNames[c] {
			t.Errorf("check constant %q is not in checkNames: it would become %q unseen", c, "other")
		}
		if got := checkNameOrOther(c); got != c {
			t.Errorf("checkNameOrOther(%q) = %q, want %q", c, got, c)
		}
	}
}

func TestCheckNameOrOtherCoercesUnknown(t *testing.T) {
	if got := checkNameOrOther("brand_new_check"); got != "other" {
		t.Errorf("checkNameOrOther(unknown) = %q, want other", got)
	}
}

// TestFailedChecksWorkedExample reproduces the §6.8.1 debugging example (accountant#70, lines 608-611):
// a stale sum failure in the messages section, want 12000, got 13285.
func TestFailedChecksWorkedExample(t *testing.T) {
	c := accountant.CheckFailure{
		Check:   accountant.CheckSum,
		Section: accountant.SectionMessages,
		Want:    ptrInt(12000),
		Got:     ptrInt(13285),
	}
	kvs := encodeFailedChecks(nil, []accountant.CheckFailure{c}, Names{})
	items := failedCheckMaps(t, kvs)
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	m := items[0]

	if m["name"] != "sum" {
		t.Errorf("name = %v, want sum", m["name"])
	}
	if m["fatal"] != true {
		t.Errorf("fatal = %v, want true (sum is fatal)", m["fatal"])
	}
	if m["section"] != "messages" {
		t.Errorf("section = %v, want messages", m["section"])
	}
	if m["unit"] != "bytes" {
		t.Errorf("unit = %v, want bytes (CheckFailure.Unit of sum)", m["unit"])
	}
	if m["want"].(float64) != 12000 {
		t.Errorf("want = %v, want 12000", m["want"])
	}
	if m["got"].(float64) != 13285 {
		t.Errorf("got = %v, want 13285", m["got"])
	}
	// sum has no operator and no index; those keys are omitted.
	for _, key := range []string{"operator", "index", "want_after", "got_after"} {
		if _, ok := m[key]; ok {
			t.Errorf("%q must be omitted for this sum failure", key)
		}
	}
}

func TestFailedChecksWantZeroIsReal(t *testing.T) {
	// sum can have want 0 (E4): a pointer to 0 is sent, not omitted.
	c := accountant.CheckFailure{Check: accountant.CheckSum, Section: accountant.SectionTools, Want: ptrInt(0), Got: ptrInt(5), Claims: ptrInt(0)}
	m := failedCheckMaps(t, encodeFailedChecks(nil, []accountant.CheckFailure{c}, Names{}))[0]
	if v, ok := m["want"]; !ok || v.(float64) != 0 {
		t.Errorf("want = %v, %v, want 0, true (a real 0 is sent)", v, ok)
	}
	if v, ok := m["claims"]; !ok || v.(float64) != 0 {
		t.Errorf("claims = %v, %v, want 0, true", v, ok)
	}
	// got 5 present; got_after absent.
	if _, ok := m["got_after"]; ok {
		t.Errorf("got_after must be omitted when nil")
	}
}

func TestFailedChecksOperatorAllowlist(t *testing.T) {
	names := Names{Operators: []string{"context-guru.mask"}}
	checks := []accountant.CheckFailure{
		{Check: accountant.CheckSpans, Operator: "context-guru.mask", Want: ptrInt(1), WantAfter: ptrInt(2), Got: ptrInt(3), GotAfter: ptrInt(4)},
		{Check: accountant.CheckSpans, Operator: "evil.operator"},
	}
	items := failedCheckMaps(t, encodeFailedChecks(nil, checks, names))

	if items[0]["operator"] != "context-guru.mask" {
		t.Errorf("operator[0] = %v, want context-guru.mask", items[0]["operator"])
	}
	if items[1]["operator"] != "other" {
		t.Errorf("operator[1] = %v, want other (not in allowlist)", items[1]["operator"])
	}
	// spans has a before and an after side.
	if items[0]["want_after"].(float64) != 2 || items[0]["got_after"].(float64) != 4 {
		t.Errorf("spans after side = %v / %v, want 2 / 4", items[0]["want_after"], items[0]["got_after"])
	}
}

func TestFailedChecksSizeTokensRatioFields(t *testing.T) {
	// size_tokens has no want/got and no unit, only tokens/bytes/ratio on the side that failed.
	c := accountant.CheckFailure{
		Check:    accountant.CheckSizeTokens,
		Operator: "context-guru.sweep",
		Tokens:   ptrInt(900),
		Bytes:    ptrInt(100),
		RatioMin: ptrFloat(0.2),
		RatioMax: ptrFloat(5.0),
	}
	names := Names{Operators: []string{"context-guru.sweep"}}
	m := failedCheckMaps(t, encodeFailedChecks(nil, []accountant.CheckFailure{c}, names))[0]

	if _, ok := m["unit"]; ok {
		t.Errorf("unit must be omitted for size_tokens (no want/got)")
	}
	if _, ok := m["want"]; ok {
		t.Errorf("want must be omitted for size_tokens")
	}
	if m["tokens"].(float64) != 900 || m["bytes"].(float64) != 100 {
		t.Errorf("tokens/bytes = %v / %v, want 900 / 100", m["tokens"], m["bytes"])
	}
	if m["ratio_min"].(float64) != 0.2 || m["ratio_max"].(float64) != 5.0 {
		t.Errorf("ratio_min/max = %v / %v, want 0.2 / 5.0", m["ratio_min"], m["ratio_max"])
	}
}

func TestFailedChecksEmptyListIsBracket(t *testing.T) {
	// An empty list is "[]": every check passed.
	kvs := encodeFailedChecks(nil, nil, Names{})
	if got := kvString(t, kvs, "acct.failed_checks"); got != "[]" {
		t.Errorf("acct.failed_checks = %q, want []", got)
	}
}
