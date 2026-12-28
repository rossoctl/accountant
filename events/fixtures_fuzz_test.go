package events

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// hexHash32Pattern matches the shape of an idHash result: 32 lowercase hex characters (16 bytes).
var hexHash32Pattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// FuzzAttributeStringHelpers is the §11 checklist "fuzz test on attribute strings": it feeds
// arbitrary input through every enum/name/tool-key resolution helper this module uses to keep a raw
// host string out of an attribute (E1, E2, anti-goal 1). None of them may panic, and each must return
// either the input unchanged or a safe, bounded fallback (the literal "other", or a hex hash).
// docs/events/events.md §7 E1/E2 is the rule this test exercises end to end.
func FuzzAttributeStringHelpers(f *testing.F) {
	seeds := []string{
		"",
		"other",
		"a",
		"a b",
		"\x00",
		"\n\t",
		"💥 emoji",
		strings.Repeat("x", 10000),
		"weird\nvalue\x00with\x01control\x02bytes",
		"' OR 1=1; --",
		`{"not":"json-safe"}`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	h, err := NewHasher(validKey(), "study1")
	if err != nil {
		f.Fatalf("NewHasher: %v", err)
	}
	e := &Emitter{hasher: h, names: Names{BuiltinTools: []string{"Read"}, Enums: map[string][]string{"call.reason": {"alpha"}}}}
	decls := []ToolDecl{
		{Name: "Read", Kind: "builtin", SchemaJSON: `{"type":"object"}`},
		{Name: "mcp__secret__search", Kind: "mcp", SchemaJSON: `{"type":"object"}`},
	}
	allowed := []string{"alpha", "beta", "gamma"}

	// isSafeEnum requires the input back only when the input is itself in the allowlist; for
	// anything else it requires exactly otherValue. A pass-through implementation (one that returns
	// an unlisted input unchanged) fails this for any input outside the allowlist, which the
	// original, weaker "got == input || got == otherValue" property could not catch.
	isSafeEnum := func(got, input string, allowed []string) bool {
		if slices.Contains(allowed, input) {
			return got == input
		}
		return got == otherValue
	}

	f.Fuzz(func(t *testing.T, s string) {
		if got := enumOrOther(s, allowed...); !isSafeEnum(got, s, allowed) {
			t.Errorf("enumOrOther(%q) = %q, want %q (not in the allowlist)", s, got, otherValue)
		}
		if got := nameOrOther(s, allowed); !isSafeEnum(got, s, allowed) {
			t.Errorf("nameOrOther(%q) = %q, want %q (not in the allowlist)", s, got, otherValue)
		}
		if got := resolveEnum(s, allowed...); s != "" && !isSafeEnum(got, s, allowed) {
			t.Errorf("resolveEnum(%q) = %q, want %q (not in the allowlist)", s, got, otherValue)
		}
		// callReason allows the declared "call.reason" values plus the built-in keepalive (§6.15).
		if got := e.callReason(s); !isSafeEnum(got, s, []string{"alpha", ReasonKeepAlive}) {
			t.Errorf("callReason(%q) = %q, want %q (not declared and not keepalive)", s, got, otherValue)
		}
		checkAllowed := make([]string, 0, len(checkNames))
		for name := range checkNames {
			checkAllowed = append(checkAllowed, name)
		}
		if got := checkNameOrOther(s); !isSafeEnum(got, s, checkAllowed) {
			t.Errorf("checkNameOrOther(%q) = %q, want %q (not a Check* constant)", s, got, otherValue)
		}
		// toolKey has no "other" fallback: it is either the one allowlisted name ("Read") or a
		// 32-hex-character hash, never any other raw input (E1, anti-goal 1). This also catches a
		// decl-match branch that returns the declaration's raw name instead of hashing it.
		if got := e.toolKey(s, decls); s == "Read" {
			if got != "Read" {
				t.Errorf("toolKey(%q) = %q, want %q (allowlisted)", s, got, "Read")
			}
		} else if got == s || !hexHash32Pattern.MatchString(got) {
			t.Errorf("toolKey(%q) = %q, want a 32-hex-character hash, never the raw input", s, got)
		}
	})
}
