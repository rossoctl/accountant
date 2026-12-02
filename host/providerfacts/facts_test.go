package providerfacts

import (
	"testing"
	"time"

	"github.com/rossoctl/accountant"
)

// TestFor_Anthropic pins the accountant#150 phase 2 move: only TTL and Lifetime are set, never
// MinCacheable or Provider -- neither host's own copy of this table sets those fields either; a
// host that knows them sets them itself, on top of what For returns.
func TestFor_Anthropic(t *testing.T) {
	cases := []struct {
		name          string
		allMarksAsk1h bool
		wantTTL       time.Duration
	}{
		{"no marks ask 1h", false, 5 * time.Minute},
		{"every mark asks 1h", true, time.Hour},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := For(Anthropic, "claude-sonnet-4-5", c.allMarksAsk1h)
			if got.TTL != c.wantTTL {
				t.Errorf("TTL = %v, want %v", got.TTL, c.wantTTL)
			}
			if got.Lifetime != accountant.LifetimeExact {
				t.Errorf("Lifetime = %v, want %v", got.Lifetime, accountant.LifetimeExact)
			}
			if got.MinCacheable != 0 {
				t.Errorf("MinCacheable = %d, want 0", got.MinCacheable)
			}
			if got.Provider.ReadGranularity != 0 {
				t.Errorf("Provider.ReadGranularity = %d, want 0", got.Provider.ReadGranularity)
			}
			if got.Provider.TTLs != nil {
				t.Errorf("Provider.TTLs = %v, want nil", got.Provider.TTLs)
			}
		})
	}
}

func TestFor_Unknown(t *testing.T) {
	got := For(Unknown, "whatever-model", false)
	if got.Lifetime != accountant.LifetimeUnknown {
		t.Errorf("Lifetime = %v, want %v", got.Lifetime, accountant.LifetimeUnknown)
	}
	if got.TTL != 5*time.Minute {
		t.Errorf("TTL = %v, want 5m", got.TTL)
	}
}

// TestFor_OpenAI pins GPT56OrLater's gate: GPT-5.6 and later get the documented 30-minute
// minimum; everything else -- including a model this table cannot parse at all -- gets the
// undocumented, unproven retention (LifetimeUnknown).
func TestFor_OpenAI(t *testing.T) {
	cases := []struct {
		name          string
		model         string
		allMarksAsk1h bool
		wantLifetime  accountant.LifetimeKind
		wantTTL       time.Duration
	}{
		{"gpt-5.6, documented 30-minute minimum", "gpt-5.6", false, accountant.LifetimeMinimum, 30 * time.Minute},
		{"gpt-5.6 with a routing prefix", "azure/gpt-5.6-luna", false, accountant.LifetimeMinimum, 30 * time.Minute},
		{"gpt-6, also covered by the 5.6+ gate", "gpt-6", false, accountant.LifetimeMinimum, 30 * time.Minute},
		{"gpt-5, older than the gate", "gpt-5", false, accountant.LifetimeUnknown, 5 * time.Minute},
		{"an unknown model name", "mystery-model", false, accountant.LifetimeUnknown, 5 * time.Minute},
		// The OpenAI row ignores allMarksAsk1h: a gateway can put cache_control marks on a Chat or
		// Responses body (wire.AllMarksAsk1h's own gateway caveat), but OpenAI's wire has no
		// breakpoints of its own, so a mark there changes nothing here. These two cases pin that a
		// later edit cannot make the OpenAI row silently start honouring the flag.
		{"gpt-5.6, every mark asks 1h, still the 30-minute minimum", "gpt-5.6", true, accountant.LifetimeMinimum, 30 * time.Minute},
		{"gpt-5.5, every mark asks 1h, still unknown", "gpt-5.5", true, accountant.LifetimeUnknown, 5 * time.Minute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := For(OpenAI, c.model, c.allMarksAsk1h)
			if got.Lifetime != c.wantLifetime {
				t.Errorf("Lifetime = %v, want %v", got.Lifetime, c.wantLifetime)
			}
			if got.TTL != c.wantTTL {
				t.Errorf("TTL = %v, want %v", got.TTL, c.wantTTL)
			}
			if got.MinCacheable != 0 {
				t.Errorf("MinCacheable = %d, want 0", got.MinCacheable)
			}
		})
	}
}

// TestGPT56OrLater covers the digit-parsing edges the model-id gate must get right: a trailing
// non-digit after the major version, a missing minor number, and a minor number cut short by a
// non-digit.
func TestGPT56OrLater(t *testing.T) {
	cases := []struct {
		name  string
		model string
		want  bool
	}{
		{"exactly 5.6", "gpt-5.6", true},
		{"later minor", "gpt-5.9", true},
		{"earlier minor", "gpt-5.5", false},
		{"no minor at all", "gpt-5", false},
		{"major 6, no minor needed", "gpt-6", true},
		{"major 4", "gpt-4", false},
		{"routing prefix keeps the last gpt- token", "azure/gpt-4/gpt-5.6-luna", true},
		{"no gpt- token at all", "claude-sonnet-4-5", false},
		{"trailing letters after the major version", "gpt-5x", false},
		{"minor cut short by a non-digit", "gpt-5.6x", true},
		{"empty model", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := GPT56OrLater(c.model); got != c.want {
				t.Errorf("GPT56OrLater(%q) = %v, want %v", c.model, got, c.want)
			}
		})
	}
}
