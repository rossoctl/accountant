package engine

import (
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"
)

// spItem is one message of a splice test body: the text that hashes (and sets ItemHash) and the wire size.
type spItem struct {
	h string
	n int
}

// spBody builds a body whose items hash the text of h and have the wire size n.
func spBody(items []spItem) Body {
	h := make([]string, len(items))
	w := make([]int, len(items))
	for i, it := range items {
		h[i], w[i] = it.h, it.n
	}
	return wired(h, w)
}

func spBytes(items []spItem) int {
	n := 0
	for _, it := range items {
		n += it.n
	}
	return n
}

// spStep is one request of a splice test: the client body, the forwarded body, and the changes reported.
type spStep struct {
	client, fwd []spItem
	ops         []Operation
	cbp, fbp    []Breakpoint // the client's and the forwarded breakpoints: none by default
	usage       *Usage       // none: the whole forwarded body is fresh input
	// noItems sets PosHash.Item to 0 in the client body, the forwarded body or both: a host that sends no item hashes.
	noClientItems, noFwdItems bool
}

// spSession plays the steps in one thread, 10 s apart. Without breakpoints and usage, the whole forwarded
// body is billed as fresh input, so the bill difference is the bytes that the changes removed.
func spSession(steps ...spStep) (*Trackers, []Result) {
	ts := NewTrackers()
	var out []Result
	for i, st := range steps {
		r := ts.BeginRequest(RequestMeta{RequestID: "r" + itoa(i), Session: "s1", At: t0.Add(time.Duration(i) * 10 * time.Second)}, spNoItems(spBody(st.client), st.noClientItems), st.cbp)
		for _, op := range st.ops {
			r.Add(op)
		}
		r.EndRequest(Thread{ID: "main"}, spNoItems(spBody(st.fwd), st.noFwdItems), st.fbp, EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact})
		u := Usage{Input: spBytes(st.fwd)}
		if st.usage != nil {
			u = *st.usage
		}
		out = append(out, r.Compute(u))
	}
	return ts, out
}

func spSaved(res Result) int {
	n := 0
	for _, op := range res.Ops {
		n += op.Saved.Input + op.Saved.CacheRead + op.Saved.CacheWrite5m + op.Saved.CacheWrite1h
	}
	return n
}

func spItems(prefix string, n, size int) []spItem {
	out := make([]spItem, n)
	for i := range out {
		out[i] = spItem{prefix + itoa(i), size}
	}
	return out
}

func spSort(ids []string) []string { slices.Sort(ids); return ids }

// spHasChecks says whether the result failed a sum or conservation check.
func spHasChecks(res Result) bool {
	for _, c := range res.Checks {
		if c.Check == CheckSum || c.Check == CheckConservation {
			return true
		}
	}
	return false
}

func quiet(t *testing.T) {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

func timeStep(i int) time.Duration { return time.Duration(i) * 10 * time.Second }

// spNoItems clears PosHash.Item of every position when off is true.
func spNoItems(b Body, off bool) Body {
	if off {
		for i := range b.Pos {
			b.Pos[i].Item = 0
		}
	}
	return b
}
