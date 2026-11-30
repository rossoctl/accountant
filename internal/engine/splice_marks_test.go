package engine

import (
	"strings"
	"testing"
	"time"
)

// Issue 147: a splice with no Spans has a Size over every message it removed or inserted, but its span
// holds only the first. The marks (opaque, media) must come from the whole range, or the signatures of
// the later messages are priced as text.

const spliceThinking, spliceSig = 100, 1400

// spliceCase is a client body of a text message, spliceThinking thinking messages and a tail, and the
// forwarded body after a splice that replaced the first spliceThinking+1 messages with a summary.
type spliceCase struct {
	client, fwd [][]byte
	removedSize int // the bytes of the removed messages
	summary     []byte
	billed      int
}

func newSpliceCase(thinking bool) spliceCase {
	c := spliceCase{removedSize: 40000}
	c.client = append(c.client, text("m0", 40000))
	for i := 0; i < spliceThinking; i++ {
		m := text("t"+itoa(i), 1500)
		if thinking {
			m = thinkingBlock("t"+itoa(i), spliceSig)
		}
		c.client = append(c.client, m)
		c.removedSize += len(m)
	}
	c.client = append(c.client, text("tail", 20000))
	c.summary = []byte(`{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("s", 500) + `"}]}`)
	c.fwd = [][]byte{c.summary, text("tail", 20000)}
	c.billed = NewBody(nil, nil, c.fwd).cumBytes(1) * 2 / 5
	return c
}

// run sends one request that warms the thread, then one with the splice op.
func (c spliceCase) run(op Operation) Result {
	ts := NewTrackers()
	cb := NewBody(nil, nil, c.client)
	last := len(c.client) - 1
	r0 := ts.BeginRequest(RequestMeta{RequestID: "r0", Session: "s", At: t0}, cb, bps5(msg(last)))
	r0.EndRequest(Thread{ID: "main"}, cb, bps5(msg(last)), exact5m)
	r0.Compute(Usage{CacheWrite: cb.cumBytes(last) * 2 / 5})
	r := ts.BeginRequest(RequestMeta{RequestID: "r", Session: "s", At: t0.Add(time.Minute)}, cb, bps5(msg(last)))
	r.Add(op)
	r.EndRequest(Thread{ID: "main"}, NewBody(nil, nil, c.fwd), bps5(msg(1)), exact5m)
	return r.Compute(Usage{CacheWrite: c.billed})
}

func (c spliceCase) op(before Size) Operation {
	return Operation{ID: "o1", Kind: KindRewrite, Operator: "sum", ChangeID: "c", At: msg(0),
		SizeBefore: before, SizeAfter: Size{Bytes: len(c.summary)},
		MessageSplice: &MessageSplice{At: 0, Removed: spliceThinking + 1, Inserted: 1}}
}

// A splice that removes 100 thinking messages, with Size.Bytes only, books the same saving as one that marks
// its opaque bytes, passes the checks, and is not withheld. Before the fix it saved 76,253 tokens against a
// bill difference of 20,814, failed the conservation check and returned implausible_size.
func TestSpliceMarksComeFromTheWholeRemovedRange(t *testing.T) {
	c := newSpliceCase(true)
	marked := c.run(c.op(Size{Bytes: c.removedSize, OpaqueBytes: spliceThinking * spliceSig}))
	noChecks(t, marked)
	want := tierSum(findOp(t, marked, "o1").Saved)
	if want != 20814 {
		t.Fatalf("marked saved = %d, want 20814", want)
	}
	res := c.run(c.op(Size{Bytes: c.removedSize}))
	noChecks(t, res)
	if got := tierSum(findOp(t, res, "o1").Saved); got != want {
		t.Fatalf("saved = %d, want %d (the signatures at the opaque price)", got, want)
	}
	if w := Withhold(res); w != "" {
		t.Fatalf("Withhold = %q, want the saving booked", w)
	}
}

// Control: an op with explicit Spans and no splice (an in-place rewrite of the 100 thinking messages) takes
// its marks from the span. The fix does not touch it, and a marked size books the same saving.
func TestExplicitSpansAreUnchanged(t *testing.T) {
	c := newSpliceCase(true)
	var fwd [][]byte
	after := 0
	fwd = append(fwd, c.client[0])
	for i := 1; i <= spliceThinking; i++ {
		m := text("r"+itoa(i), 50)
		fwd = append(fwd, m)
		after += len(m)
	}
	fwd = append(fwd, c.client[spliceThinking+1])
	c.fwd = fwd
	c.billed = NewBody(nil, nil, fwd).cumBytes(len(fwd)-1) * 2 / 5
	mk := func(before Size) Operation {
		return Operation{ID: "o1", Kind: KindRewrite, Operator: "strip", ChangeID: "c", At: msg(1),
			Spans:      []Span{{Section: SectionMessages, From: 1, To: spliceThinking, SizeBefore: before, SizeAfter: Size{Bytes: after}}},
			SizeBefore: before, SizeAfter: Size{Bytes: after}}
	}
	before := c.removedSize - len(c.client[0])
	run := func(op Operation) Result {
		ts := NewTrackers()
		cb := NewBody(nil, nil, c.client)
		last := len(c.client) - 1
		r0 := ts.BeginRequest(RequestMeta{RequestID: "r0", Session: "s", At: t0}, cb, bps5(msg(last)))
		r0.EndRequest(Thread{ID: "main"}, cb, bps5(msg(last)), exact5m)
		r0.Compute(Usage{CacheWrite: cb.cumBytes(last) * 2 / 5})
		r := ts.BeginRequest(RequestMeta{RequestID: "r", Session: "s", At: t0.Add(time.Minute)}, cb, bps5(msg(last)))
		r.Add(op)
		r.EndRequest(Thread{ID: "main"}, NewBody(nil, nil, c.fwd), bps5(msg(last)), exact5m)
		return r.Compute(Usage{CacheWrite: c.billed})
	}
	unmarked, marked := run(mk(Size{Bytes: before})), run(mk(Size{Bytes: before, OpaqueBytes: spliceThinking * spliceSig}))
	noChecks(t, unmarked)
	noChecks(t, marked)
	if u, m := tierSum(findOp(t, unmarked, "o1").Saved), tierSum(findOp(t, marked, "o1").Saved); u != m || u == 0 {
		t.Fatalf("unmarked saved = %d, marked saved = %d, want the same figure above 0", u, m)
	}
}

// Control: a splice with no thinking and no media prices every byte as text, as before.
func TestSpliceWithNoMarksIsUnchanged(t *testing.T) {
	c := newSpliceCase(false)
	res := c.run(c.op(Size{Bytes: c.removedSize}))
	noChecks(t, res)
	r := newRatio(c.billed, NewBody(nil, nil, c.fwd))
	want := r.of(c.removedSize) - r.of(len(c.summary))
	if got := tierSum(findOp(t, res, "o1").Saved); got != want {
		t.Fatalf("saved = %d, want %d", got, want)
	}
}

// The inserted side: a splice that inserts three messages with a signature in the second is priced over all
// of them, so a size with no mark and a size with the mark book the same saving.
func TestSpliceInsertedRangeMarksComeFromAllInsertedMessages(t *testing.T) {
	c := newSpliceCase(false)
	ins := [][]byte{c.summary, thinkingBlock("x", 6000), text("y", 500)}
	c.fwd = append(append([][]byte{}, ins...), c.fwd[1:]...)
	c.billed = NewBody(nil, nil, c.fwd).cumBytes(3) * 2 / 5
	size := len(ins[0]) + len(ins[1]) + len(ins[2])
	op := c.op(Size{Bytes: c.removedSize})
	op.SizeAfter = Size{Bytes: size}
	op.MessageSplice.Inserted = 3
	res := c.run(op)
	noChecks(t, res)
	unmarked := tierSum(findOp(t, res, "o1").Saved)
	op.SizeAfter = Size{Bytes: size, OpaqueBytes: 6000}
	if got := tierSum(findOp(t, c.run(op), "o1").Saved); got != unmarked {
		t.Fatalf("marked after = %d, unmarked = %d, want the same", got, unmarked)
	}
}
