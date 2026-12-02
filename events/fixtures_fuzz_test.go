package events

import (
	"strings"
	"testing"
)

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
	e := &Emitter{hasher: h, names: Names{BuiltinTools: []string{"Read"}}}
	decls := []ToolDecl{
		{Name: "Read", Kind: "builtin", SchemaJSON: `{"type":"object"}`},
		{Name: "mcp__secret__search", Kind: "mcp", SchemaJSON: `{"type":"object"}`},
	}
	allowed := []string{"alpha", "beta", "gamma"}

	isSafe := func(got, input string) bool {
		return got == input || got == otherValue
	}

	f.Fuzz(func(t *testing.T, s string) {
		if got := enumOrOther(s, allowed...); !isSafe(got, s) {
			t.Errorf("enumOrOther(%q) = %q, want the input or %q", s, got, otherValue)
		}
		if got := nameOrOther(s, allowed); !isSafe(got, s) {
			t.Errorf("nameOrOther(%q) = %q, want the input or %q", s, got, otherValue)
		}
		if got := resolveEnum(s, allowed...); got != "" && !isSafe(got, s) {
			t.Errorf("resolveEnum(%q) = %q, want empty, the input, or %q", s, got, otherValue)
		}
		if got := checkNameOrOther(s); !isSafe(got, s) {
			t.Errorf("checkNameOrOther(%q) = %q, want the input or %q", s, got, otherValue)
		}
		if got := e.toolKey(s, decls); got == "" {
			t.Errorf("toolKey(%q) = %q, want a non-empty name or hash", s, got)
		}
	})
}
