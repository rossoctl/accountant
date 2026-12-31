package accountant_test

import (
	"testing"

	"github.com/rossoctl/accountant"
)

// TestModelKeyOf checks that every common spelling of one model reduces to the same key, and that a
// non-Anthropic id, which has none of the prefixes or suffixes ModelKeyOf strips, passes through
// unchanged (except for case and trim).
func TestModelKeyOf(t *testing.T) {
	const sonnet = "claude-sonnet-4-5"
	for _, in := range []string{
		"claude-sonnet-4-5",
		"claude-sonnet-4-5-20250929",
		"aws/claude-sonnet-4-5",
		"anthropic/claude-sonnet-4-5",
		"us.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"global.anthropic.claude-sonnet-4-5-20250929-v1:0",
		"Claude-Sonnet-4-5[1m]",
	} {
		if got := accountant.ModelKeyOf(in); got != sonnet {
			t.Errorf("ModelKeyOf(%q) = %q, want %q", in, got, sonnet)
		}
	}

	for in, want := range map[string]string{
		" claude-opus-4-1 ": "claude-opus-4-1",
		"":                  "",
		"gpt-5":             "gpt-5",
		"openai/gpt-5":      "gpt-5",
		"gpt-4o-2024-08-06": "gpt-4o-2024-08-06", // not "-\d{8}$": the "2024-08-06" has its own dashes
	} {
		if got := accountant.ModelKeyOf(in); got != want {
			t.Errorf("ModelKeyOf(%q) = %q, want %q", in, got, want)
		}
	}
}
