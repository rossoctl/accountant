// Package cases is the exhaustive list of test cases the implementation must meet
// (testing.md §10). A case holds only what the spec decides: the input and the expected result.
// It never holds the current code's figure; the agreement test computes that each time it runs.
//
// The JSON files in this directory are written by ../gen/gen_cases.py, which computes the body hashes.
package cases

//go:generate python3 ../gen/gen_cases.py

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rossoctl/accountant"
)

//go:embed *.json
var casesFS embed.FS

// Case is one test case (testing.md §10.2): a sequence of steps on a fresh Trackers, because the result of a
// request depends on the ones before it (D14).
type Case struct {
	ID string `json:"id"`
	// Description says what the case tests and where its figures come from, in plain words.
	Description string            `json:"description"`
	Source      string            `json:"source,omitempty"` // the document the figures come from
	Dims        map[string]string `json:"dims"`
	// Open names the spec's open questions (§11) that the expected figures depend on. Such a case
	// is not frozen: the question's answer may change it.
	Open  []string `json:"open,omitempty"`
	Rates string   `json:"rates"` // names a rate table in Rates
	Steps []Step   `json:"steps"`
}

// Step is the calls of one request and the Result its Compute must return, or one standalone
// RequestOps (a keep-alive ping) priced with ComputeStandalone.
type Step struct {
	Standalone *accountant.RequestOps `json:"standalone,omitempty"`
	Begin      *Begin                 `json:"begin,omitempty"`
	Add        []accountant.Operation `json:"add,omitempty"` // as the operators reported them; replays are not repeated (§4.6)
	End        *End                   `json:"end,omitempty"`
	Usage      accountant.Usage       `json:"usage"`
	Expected   Expected               `json:"expected"`
}

// IsStandalone reports whether the step is a RequestOps with no request record.
func (s Step) IsStandalone() bool { return s.Standalone != nil }

// Begin is the argument of Trackers.BeginRequest.
type Begin struct {
	Meta              accountant.RequestMeta  `json:"meta"`
	Client            accountant.Body         `json:"client"`
	ClientBreakpoints []accountant.Breakpoint `json:"clientBreakpoints"`
}

// End is the argument of Request.EndRequest.
type End struct {
	Thread      accountant.Thread       `json:"thread"`
	Forwarded   accountant.Body         `json:"forwarded"`
	Breakpoints []accountant.Breakpoint `json:"breakpoints"`
	Facts       Facts                   `json:"facts"`
}

// Facts is accountant.EntryFacts with a readable TTL ("5m").
type Facts struct {
	TTL        string                  `json:"ttl"`
	Lifetime   accountant.LifetimeKind `json:"lifetime"`
	LastPing   time.Time               `json:"lastPing,omitzero"`
	PingRead   *accountant.Position    `json:"pingRead,omitempty"`
	PingWindow string                  `json:"pingWindow,omitempty"`
	SharedWarm *accountant.Position    `json:"sharedWarm,omitempty"`
	// PingTTL is the TTL the last ping asked ("5m", "1h"); empty = not known.
	PingTTL  string              `json:"pingTtl,omitempty"`
	Provider accountant.Provider `json:"provider,omitzero"`
	// MinCacheable is the model's minimum cacheable length in tokens; 0 = not set.
	MinCacheable int `json:"minCacheable,omitempty"`
}

// EntryFacts converts the facts to the library's type. It panics on a malformed TTL, which is a
// bug in the case file.
func (f Facts) EntryFacts() accountant.EntryFacts {
	ttl, err := time.ParseDuration(f.TTL)
	if err != nil {
		panic(fmt.Sprintf("cases: facts ttl %q: %v", f.TTL, err))
	}
	var pingTTL time.Duration
	if f.PingTTL != "" {
		if pingTTL, err = time.ParseDuration(f.PingTTL); err != nil {
			panic(fmt.Sprintf("cases: facts pingTtl %q: %v", f.PingTTL, err))
		}
	}
	return accountant.EntryFacts{TTL: ttl, Lifetime: f.Lifetime, LastPing: f.LastPing, PingRead: f.PingRead, PingWindow: f.PingWindow, SharedWarm: f.SharedWarm,
		PingTTL: pingTTL, Provider: f.Provider, MinCacheable: f.MinCacheable}
}

// Expected is what Compute must return for one step, in tokens for each tier.
type Expected struct {
	Phase accountant.CachePhase `json:"phase,omitempty"`
	// Boundary is asserted only when present. A cold request has B* = 0 and no position to name.
	Boundary *accountant.Position `json:"boundary,omitempty"`
	// BaselineUsage is what the provider would have billed for the client body with no context
	// operation at all (§6.3 conservation). The step's Usage is what it billed with them. Their
	// price difference is the sum of Saved minus Caused over Ops. Absent on a standalone step.
	BaselineUsage *accountant.Usage `json:"baselineUsage,omitempty"`
	// Ops are the priced operations that save or cost something, or carry a Call, in the order
	// Compute returns them: reported, then active ones applied again. Operations that price to
	// nothing are not listed.
	Ops []ExpectedOp `json:"ops"`
	// Effects are the cache effects Compute found (breaks, rescues, breakpoint changes), in the
	// order it returns them. Only the library writes these, so no step has an input form of them.
	Effects  []ExpectedEffect   `json:"effects,omitempty"`
	Unpriced []ExpectedUnpriced `json:"unpriced,omitempty"`
	// Checks are the names of the checks (§6.5) that must fail on this step. Absent means none fails.
	Checks []string `json:"checks,omitempty"`
	// Compaction is the record the library must return for a reported client compaction. It is asserted
	// both ways: a step that reports no verdict must get no record.
	Compaction *ExpectedCompaction `json:"compaction,omitempty"`
}

// ExpectedCompaction is the Result.Compaction record: the host's verdict and the changes that ended.
type ExpectedCompaction struct {
	Trigger accountant.CompactionTrigger `json:"trigger"`
	Ended   []string                     `json:"ended"`
}

// ExpectedOp is one priced operation.
type ExpectedOp struct {
	Note     string                `json:"note,omitempty"` // for the reader: replay, break, rescue; never asserted
	ChangeID string                `json:"changeId"`
	Saved    accountant.TierTokens `json:"saved"`
	Caused   accountant.TierTokens `json:"caused"`
	Call     *accountant.ModelCall `json:"call,omitempty"` // a spend: the host prices it
	// Estimated is asserted both ways. Every rewrite is converted from bytes (§4.2 rule 7), so it must be
	// marked; a spend is priced by the host from the call's own usage, so it must not.
	Estimated bool `json:"estimated,omitempty"`
}

// ExpectedEffect is one cache effect. Its range is asserted only when present.
type ExpectedEffect struct {
	Note     string                     `json:"note,omitempty"` // for the reader; never asserted
	Kind     accountant.CacheEffectKind `json:"kind"`
	ChangeID string                     `json:"changeId"`
	From     *accountant.Position       `json:"from,omitempty"`
	// FromNil asserts that From is nil, the start of the prompt. A missing "from" asserts nothing.
	FromNil bool                        `json:"fromNil,omitempty"`
	To      *accountant.Position        `json:"to,omitempty"`
	TTL     string                      `json:"ttl,omitempty"`
	Saved   accountant.TierTokens       `json:"saved"`
	Caused  accountant.TierTokens       `json:"caused"`
	Cause   accountant.CacheEffectCause `json:"cause,omitempty"`
	// InBaseline marks a break that the client body would have had too (an entry lost early, a client
	// edit): it is on the record but cancels out of conservation. A break that an operator left behind
	// (its change ended) is not in the baseline, so it counts.
	InBaseline bool `json:"inBaseline,omitempty"`
}

// Counted reports whether the effect is part of the bill difference (§6.3).
func (e ExpectedEffect) Counted() bool { return !e.InBaseline }

// ExpectedUnpriced is an operation the library must report as not priced, and why.
type ExpectedUnpriced struct {
	OpID   string `json:"opId"`
	Reason string `json:"reason"`
}

// Rate is a price per million tokens, in micro-dollars.
type Rate struct{ Input, CacheWrite5m, CacheWrite1h, CacheRead, Output int64 }

// Rates are the fixed rate tables a case may name (testing.md §10.2). With one table, the expected figure and
// the current code's figure can be compared in dollars.
var Rates = map[string]Rate{
	"fixture-v1":     {Input: 3_000_000, CacheWrite5m: 3_750_000, CacheWrite1h: 6_000_000, CacheRead: 300_000, Output: 15_000_000},
	"summarizer-v1":  {Input: 1_000_000, CacheWrite5m: 1_250_000, CacheWrite1h: 2_000_000, CacheRead: 100_000, Output: 5_000_000},
	"small-model-v1": {Input: 800_000, CacheWrite5m: 1_000_000, CacheWrite1h: 1_600_000, CacheRead: 80_000, Output: 4_000_000},
}

// ModelRate says which table prices a model named on a request or on a ModelCall. The agent model
// and the large model are priced by the case's own table.
func (c Case) ModelRate(model string) Rate {
	switch model {
	case "summarizer-model":
		return Rates["summarizer-v1"]
	case "small-model":
		return Rates["small-model-v1"]
	}
	return Rates[c.Rates]
}

// StepRate is the rate table that prices a request step: the model that served the request. A break
// that a model change caused is priced at the rates of the model after the change (spec §11
// question 10, proposed rule), so both sides of the break use one table and the figure is the cache
// effect alone. The price difference between the two models is the model change's own saving,
// which the library does not compute (R50).
func (c Case) StepRate(s Step) Rate {
	if s.Begin == nil {
		return c.RateTable()
	}
	return c.ModelRate(s.Begin.Meta.Model)
}

// Picos prices tokens in pico-dollars (1e-12 USD): tokens × (µ$ per million tokens) is exact, so no
// figure is rounded until it is shown (testing.md §10.2, "Rounding").
func (r Rate) Picos(t accountant.TierTokens) int64 {
	return int64(t.Input)*r.Input + int64(t.CacheWrite5m)*r.CacheWrite5m +
		int64(t.CacheWrite1h)*r.CacheWrite1h + int64(t.CacheRead)*r.CacheRead
}

// UsagePicos prices a billed prompt usage. CacheWrite1h is a part of CacheWrite.
func (r Rate) UsagePicos(u accountant.Usage) int64 {
	return r.Picos(accountant.TierTokens{Input: u.Input, CacheRead: u.CacheRead,
		CacheWrite5m: u.CacheWrite - u.CacheWrite1h, CacheWrite1h: u.CacheWrite1h})
}

// CallPicos prices everything a call's response bills, output included.
func (r Rate) CallPicos(u accountant.CallUsage) int64 {
	return r.UsagePicos(u.Usage) + int64(u.Output)*r.Output
}

// RoundMicros rounds pico-dollars to micro-dollars, half up.
func RoundMicros(p int64) int64 {
	n := p + 500_000
	q := n / 1_000_000
	if n%1_000_000 < 0 {
		q--
	}
	return q
}

// StepPicos is the expected net of one step: Saved minus Caused over its ops, priced with the
// case's rates, minus the cost of every spend, priced with its own model's rates.
func (c Case) StepPicos(s Step) (net int64) {
	for _, op := range s.Expected.Ops {
		net += c.StepRate(s).Picos(op.Saved) - c.StepRate(s).Picos(op.Caused)
		if op.Call != nil {
			net -= c.ModelRate(op.Call.Model).CallPicos(op.Call.Usage)
		}
	}
	for _, e := range s.Expected.Effects {
		if e.Counted() {
			net += c.StepRate(s).Picos(e.Saved) - c.StepRate(s).Picos(e.Caused)
		}
	}
	return net
}

// RateTable is the case's own rate table.
func (c Case) RateTable() Rate { return Rates[c.Rates] }

// SectionTokens returns the tokens of each section of a body. The fixtures use 4 bytes a token, and
// 1 token for each 250 bytes of base64 media and of opaque bytes (a thinking signature) that the host did
// not count. Counted opaque bytes cost the host's count.
func SectionTokens(b accountant.Body) (tools, system, messages int) {
	for i, p := range b.Pos {
		// The text is 4 bytes a token. Base64 media and opaque bytes are 1 token for each 250 bytes
		// (design §4.2 rule 7).
		// Media and opaque are clamped as the library clamps them, so a host fixture with too many
		// non-text bytes never gives a negative text part.
		m := min(max(int(p.Media), 0), int(p.Bytes))
		o := min(max(int(p.Opaque), 0), int(p.Bytes)-m)
		// Counted opaque bytes cost the host's tokens (design D16), the rest the fixed price.
		cnt := min(max(int(p.OpaqueCounted), 0), o)
		ctk := 0
		if cnt > 0 {
			ctk = max(int(p.OpaqueTokens), 0)
		}
		t := (int(p.Bytes)-m-o)/4 + m/250 + (o-cnt)/250 + ctk
		switch {
		case i < b.Start[1]:
			tools += t
		case i < b.Start[2]:
			system += t
		default:
			messages += t
		}
	}
	return
}

// Tokens returns the tokens of a whole body.
func Tokens(b accountant.Body) int { t, s, m := SectionTokens(b); return t + s + m }

// All returns every case, sorted by ID. It panics on a malformed file, because the list is data
// the package ships and a bad file is a bug in the package. The exception is a fixture whose figure
// overflows a 32-bit int (GOARCH=386, accountant#134): All skips that file there instead, with a
// log/slog warning, because the figure is a platform limit, not a malformed file.
func All() []Case {
	files, err := fs.Glob(casesFS, "*.json")
	if err != nil {
		panic(err)
	}
	var out []Case
	for _, f := range files {
		b, err := casesFS.ReadFile(f)
		if err != nil {
			panic(err)
		}
		var c Case
		if err := json.Unmarshal(b, &c); err != nil {
			if intOverflowOn32Bit(err) {
				// A few fixtures carry an "impossible" oversized bytes figure to test the size_range
				// check (accountant#44). That figure overflows a 32-bit int, the type of Size.Bytes, so
				// the decode fails on a 32-bit platform (GOARCH=386) only. Skip the file there instead of
				// panicking: the fixture tests a figure that is out of range on this platform.
				slog.Warn("cases: skip fixture: a figure overflows the 32-bit int of this platform",
					"file", f, "err", err)
				continue
			}
			panic(fmt.Sprintf("cases: %s: %v", f, err))
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// intOverflowOn32Bit reports whether err is a decode failure of a plain int field caused by a whole
// number that does not fit a 32-bit int, on a platform whose int is 32-bit (GOARCH=386). On a 64-bit
// int platform the number fits, so this is always false there. The test is generic: it does not name
// any file. A malformed file on any other field, a wrong-type value, or a non-integer number (for
// example 5.5 or 8e12) still returns false and panics: only a true range overflow is a platform limit.
func intOverflowOn32Bit(err error) bool {
	return strconv.IntSize == 32 && isIntRangeError(err)
}

// isIntRangeError reports whether err is a decode failure of a plain int field caused by a whole
// number that does not fit a signed 32-bit int. It always checks the 32-bit range, independent of
// the host's own int size, so a test can pin it on any platform.
func isIntRangeError(err error) bool {
	var ute *json.UnmarshalTypeError
	if !errors.As(err, &ute) {
		return false
	}
	// Kind() is reflect.Int for a plain int field. Value is "number <literal>" for a bad number, and
	// something else (for example "string") for a wrong-type value. ParseInt on the literal, at 32
	// bits, tells a true range overflow (ErrRange) from a non-integer literal (ErrSyntax).
	if ute.Type == nil || ute.Type.Kind() != reflect.Int {
		return false
	}
	lit, ok := strings.CutPrefix(ute.Value, "number ")
	if !ok {
		return false
	}
	_, perr := strconv.ParseInt(lit, 10, 32)
	var nerr *strconv.NumError
	return errors.As(perr, &nerr) && nerr.Err == strconv.ErrRange
}
