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

// thread sends three requests of one thread and returns the second and the third. The first warms the cache.
// The second reports ops. The third has the same client body plus one appended message, reports nothing, and
// so applies every op as an active change. The bill is 0.4 tokens a byte, and the whole forwarded body of
// the second request is read in the third.
func thread(client, fwd [][]byte, ops ...Operation) (reported, next Result) {
	ts := NewTrackers()
	cb := NewBody(nil, nil, client)
	last := len(client) - 1
	r0 := ts.BeginRequest(RequestMeta{RequestID: "r0", Session: "s", At: t0}, cb, bps5(msg(last)))
	r0.EndRequest(Thread{ID: "main"}, cb, bps5(msg(last)), exact5m)
	r0.Compute(Usage{CacheWrite: cb.cumBytes(last) * 2 / 5})

	fb := NewBody(nil, nil, fwd)
	flast := len(fwd) - 1
	r1 := ts.BeginRequest(RequestMeta{RequestID: "r1", Session: "s", At: t0.Add(time.Minute)}, cb, bps5(msg(last)))
	for _, op := range ops {
		r1.Add(op)
	}
	r1.EndRequest(Thread{ID: "main"}, fb, bps5(msg(flast)), exact5m)
	reported = r1.Compute(Usage{CacheWrite: fb.cumBytes(flast) * 2 / 5})

	extra := text("extra", 200)
	cb2, fb2 := NewBody(nil, nil, append(append([][]byte{}, client...), extra)), NewBody(nil, nil, append(append([][]byte{}, fwd...), extra))
	r2 := ts.BeginRequest(RequestMeta{RequestID: "r2", Session: "s", At: t0.Add(2 * time.Minute)}, cb2, bps5(msg(last), msg(last+1)))
	r2.EndRequest(Thread{ID: "main"}, fb2, bps5(msg(flast), msg(flast+1)), exact5m)
	next = r2.Compute(Usage{CacheRead: fb.cumBytes(flast) * 2 / 5, Input: 200 * 2 / 5})
	return reported, next
}

// run is the second request of thread.
func (c spliceCase) run(op Operation) Result { r, _ := thread(c.client, c.fwd, op); return r }

func (c spliceCase) op(before Size) Operation {
	return Operation{ID: "o1", Kind: KindRewrite, Operator: "sum", ChangeID: "c", At: msg(0),
		SizeBefore: before, SizeAfter: Size{Bytes: len(c.summary)},
		MessageSplice: &MessageSplice{At: 0, Removed: spliceThinking + 1, Inserted: 1}}
}

// sameSaving checks that the reported request and the next one, which applies the change as an active one,
// pass the checks, are not withheld, and book one figure within 1%. It returns the reported figure.
func sameSaving(t *testing.T, reported, next Result, opID string) int {
	t.Helper()
	noChecks(t, reported)
	noChecks(t, next)
	for _, r := range []Result{reported, next} {
		if w := Withhold(r); w != "" {
			t.Fatalf("Withhold = %q, want the saving booked", w)
		}
	}
	a, b := tierSum(findOp(t, reported, opID).Saved), tierSum(findOp(t, next, "active:c").Saved)
	// The next request has its own bill, so its ratio rounds a little differently (a body with a signature has
	// a ratio that 0.4 tokens a byte does not fit exactly): the figures agree within 1%.
	if d := a - b; a == 0 || d*100 > a || -d*100 > a {
		t.Fatalf("reported saved = %d, active saved = %d, want the same figure above 0 (within 1%%)", a, b)
	}
	return a
}

// A splice that removes 100 thinking messages, with Size.Bytes only, books the same saving as one that marks
// its opaque bytes, passes the checks, and is not withheld. Before the fix it saved 76,253 tokens against a
// bill difference of 20,814, failed the conservation check and returned implausible_size. The next request,
// where the splice is active, books the same.
func TestSpliceMarksComeFromTheWholeRemovedRange(t *testing.T) {
	c := newSpliceCase(true)
	marked, markedNext := thread(c.client, c.fwd, c.op(Size{Bytes: c.removedSize, OpaqueBytes: spliceThinking * spliceSig}))
	if want := sameSaving(t, marked, markedNext, "o1"); want != 20814 {
		t.Fatalf("marked saved = %d, want 20814", want)
	}
	reported, next := thread(c.client, c.fwd, c.op(Size{Bytes: c.removedSize}))
	if got, want := sameSaving(t, reported, next, "o1"), 20814; got != want {
		t.Fatalf("saved = %d, want %d (the signatures at the opaque price)", got, want)
	}
}

// The control of an op with Spans and no splice: an in-place rewrite of the 100 thinking messages takes its
// marks from the span. The fix does not touch it, and a marked size books the same saving.
func TestExplicitSpansAreUnchanged(t *testing.T) {
	c := newSpliceCase(true)
	fwd := [][]byte{c.client[0]}
	after := 0
	for i := 1; i <= spliceThinking; i++ {
		m := text("r"+itoa(i), 50)
		fwd = append(fwd, m)
		after += len(m)
	}
	fwd = append(fwd, c.client[spliceThinking+1])
	before := c.removedSize - len(c.client[0])
	mk := func(b Size) Operation {
		return Operation{ID: "o1", Kind: KindRewrite, Operator: "strip", ChangeID: "c", At: msg(1),
			Spans:      []Span{{Section: SectionMessages, From: 1, To: spliceThinking, SizeBefore: b, SizeAfter: Size{Bytes: after}}},
			SizeBefore: b, SizeAfter: Size{Bytes: after}}
	}
	unmarked, _ := thread(c.client, fwd, mk(Size{Bytes: before}))
	marked, _ := thread(c.client, fwd, mk(Size{Bytes: before, OpaqueBytes: spliceThinking * spliceSig}))
	noChecks(t, unmarked)
	noChecks(t, marked)
	if u, m := tierSum(findOp(t, unmarked, "o1").Saved), tierSum(findOp(t, marked, "o1").Saved); u != m || u == 0 {
		t.Fatalf("unmarked saved = %d, marked saved = %d, want the same figure above 0", u, m)
	}
}

// An op with BOTH a MessageSplice and Spans is read over its spans, as before: spliceRange leaves the range
// alone. The splice removes 3 messages and the span holds the first.
func TestSpliceWithSpansKeepsItsSpanRange(t *testing.T) {
	c := &calcState{items: []*item{{op: Operation{
		MessageSplice: &MessageSplice{At: 0, Removed: 3, Inserted: 2},
		Spans:         []Span{{Section: SectionMessages, From: 0, To: 0}}}}}}
	sp := span{from: msg(0), to: msg(0)}
	body := NewBody(nil, nil, [][]byte{text("a", 10), text("b", 10), text("c", 10), text("d", 10)})
	if _, _, ok := c.removedRange(0, sp); ok {
		t.Fatalf("removedRange of an op with Spans = ok, want not ok")
	}
	if f, e := c.insertedRange(0, sp, body, 0, 0); f != 0 || e != 0 {
		t.Fatalf("insertedRange = %d..%d, want 0..0", f, e)
	}
}

// Control: a splice with no thinking and no media prices every byte as text, as before.
func TestSpliceWithNoMarksIsUnchanged(t *testing.T) {
	c := newSpliceCase(false)
	reported, next := thread(c.client, c.fwd, c.op(Size{Bytes: c.removedSize}))
	got := sameSaving(t, reported, next, "o1")
	r := newRatio(NewBody(nil, nil, c.fwd).cumBytes(1)*2/5, NewBody(nil, nil, c.fwd))
	if want := r.of(c.removedSize) - r.of(len(c.summary)); got != want {
		t.Fatalf("saved = %d, want %d", got, want)
	}
}

// The inserted side: a splice that inserts three messages with a signature in the second is priced over all
// of them, so a size with no mark and a size with the mark book the same saving, on the reported request and
// on the next one.
func TestSpliceInsertedRangeMarksComeFromAllInsertedMessages(t *testing.T) {
	c := newSpliceCase(false)
	ins := [][]byte{c.summary, thinkingBlock("x", 6000), text("y", 500)}
	fwd := append(append([][]byte{}, ins...), c.fwd[1:]...)
	size := len(ins[0]) + len(ins[1]) + len(ins[2])
	op := c.op(Size{Bytes: c.removedSize})
	op.SizeAfter = Size{Bytes: size}
	op.MessageSplice.Inserted = 3
	reported, next := thread(c.client, fwd, op)
	unmarked := sameSaving(t, reported, next, "o1")
	op.SizeAfter = Size{Bytes: size, OpaqueBytes: 6000}
	reported, next = thread(c.client, fwd, op)
	if got := sameSaving(t, reported, next, "o1"); got != unmarked {
		t.Fatalf("marked after = %d, unmarked = %d, want the same", got, unmarked)
	}
}

// A splice that only removes messages (Inserted 0). Undo maps its span past the removed range, so the span is
// not the range. m1 and m2 hold signatures and are removed. m3 holds one too and stays: its bytes are not
// in the size and must not be counted.
func TestPureRemovalMarksComeFromTheRemovedRange(t *testing.T) {
	m1, m2, m3 := thinkingBlock("a", 3000), thinkingBlock("b", 3000), thinkingBlock("c", 3000)
	client := [][]byte{text("m0", 40000), m1, m2, m3, text("tail", 20000)}
	fwd := [][]byte{client[0], m3, client[4]}
	op := func(before Size) Operation {
		return Operation{ID: "o1", Kind: KindRewrite, Operator: "drop", ChangeID: "c", At: msg(1), SizeBefore: before,
			MessageSplice: &MessageSplice{At: 1, Removed: 2, Inserted: 0}}
	}
	n := len(m1) + len(m2)
	marked, markedNext := thread(client, fwd, op(Size{Bytes: n, OpaqueBytes: 6000}))
	want := sameSaving(t, marked, markedNext, "o1")
	reported, next := thread(client, fwd, op(Size{Bytes: n}))
	if got := sameSaving(t, reported, next, "o1"); got != want {
		t.Fatalf("saved = %d, want %d (marked)", got, want)
	}
}

// Two splices, both active on the next request. A removes c3..c5 (inserts a). B runs after A and removes
// c2, a and c6. Item B reads its marks over the client messages c2..c6 on the reported request, so it must read
// the same range on the next one, where both are active. A signature sits in c6.
func TestNestedSplicesReadTheSameRangeWhenActive(t *testing.T) {
	c := make([][]byte, 9)
	for i := range c {
		c[i] = text("c"+itoa(i), 4000)
	}
	c[6] = thinkingBlock("c6", 3000)
	for _, i := range []int{3, 4, 5} {
		c[i] = text("c"+itoa(i), 50) // A removes little, and inserts more: B's size is above the text of c2..c6
	}
	a, b := text("a", 600), text("b", 500)
	fwd := [][]byte{c[0], c[1], b, c[7], c[8]}
	opA := Operation{ID: "A", Kind: KindRewrite, Operator: "sum", ChangeID: "c", At: msg(3),
		SizeBefore: Size{Bytes: len(c[3]) + len(c[4]) + len(c[5])}, SizeAfter: Size{Bytes: len(a)},
		MessageSplice: &MessageSplice{At: 3, Removed: 3, Inserted: 1}}
	opB := Operation{ID: "B", Kind: KindRewrite, Operator: "sum2", ChangeID: "d", At: msg(2),
		SizeBefore: Size{Bytes: len(c[2]) + len(a) + len(c[6])}, SizeAfter: Size{Bytes: len(b)},
		MessageSplice: &MessageSplice{At: 2, Removed: 3, Inserted: 1}}
	reported, next := thread(c, fwd, opA, opB)
	for _, id := range []string{"A", "B"} {
		act := "active:c"
		if id == "B" {
			act = "active:d"
		}
		if r, n := tierSum(findOp(t, reported, id).Saved), tierSum(findOp(t, next, act).Saved); r != n {
			t.Fatalf("%s: reported saved = %d, active saved = %d, want the same", id, r, n)
		}
	}
	noChecks(t, reported)
	noChecks(t, next)
}

// A splice that only removes messages at the TAIL of the list. undo maps its span to one past the last
// message, which is not in the body, so the span cannot give the range: it comes from the splice. Signatures
// sit in both removed messages. A removal of the whole list is the same shape.
func TestPureRemovalAtTheTailAndOfTheWholeList(t *testing.T) {
	m1, m2 := thinkingBlock("a", 3000), thinkingBlock("b", 3000)
	for _, c := range []struct {
		name        string
		client, fwd [][]byte
		at          int
	}{
		{"tail", [][]byte{text("m0", 40000), text("m1", 20000), m1, m2}, [][]byte{text("m0", 40000), text("m1", 20000)}, 2},
		{"whole list", [][]byte{m1, m2}, nil, 0},
	} {
		op := func(before Size) Operation {
			return Operation{ID: "o1", Kind: KindRewrite, Operator: "drop", ChangeID: "c", At: msg(c.at), SizeBefore: before,
				MessageSplice: &MessageSplice{At: c.at, Removed: 2, Inserted: 0}}
		}
		n := len(m1) + len(m2)
		sysb := [][]byte{text("sys", 40000)}
		fb := NewBody(nil, sysb, c.fwd)
		billed := fb.cumBytes(len(fb.Pos)-1) * 2 / 5
		run := func(op Operation) Result {
			ts := NewTrackers()
			cb := NewBody(nil, sysb, c.client)
			last := len(c.client) - 1
			r0 := ts.BeginRequest(RequestMeta{RequestID: "r0", Session: "s", At: t0}, cb, bps5(msg(last)))
			r0.EndRequest(Thread{ID: "main"}, cb, bps5(msg(last)), exact5m)
			r0.Compute(Usage{CacheWrite: cb.cumBytes(len(cb.Pos)-1) * 2 / 5})
			r := ts.BeginRequest(RequestMeta{RequestID: "r", Session: "s", At: t0.Add(time.Minute)}, cb, bps5(msg(last)))
			r.Add(op)
			fbps := bps5(sys(0))
			if len(c.fwd) > 0 {
				fbps = bps5(msg(len(c.fwd) - 1))
			}
			r.EndRequest(Thread{ID: "main"}, fb, fbps, exact5m)
			return r.Compute(Usage{CacheWrite: billed})
		}
		marked, unmarked := run(op(Size{Bytes: n, OpaqueBytes: 6000})), run(op(Size{Bytes: n}))
		noChecks(t, marked)
		noChecks(t, unmarked)
		if w := Withhold(unmarked); w != "" {
			t.Fatalf("%s: Withhold = %q, want the saving booked", c.name, w)
		}
		if a, b := tierSum(findOp(t, marked, "o1").Saved), tierSum(findOp(t, unmarked, "o1").Saved); a != b || a == 0 {
			t.Fatalf("%s: marked saved = %d, unmarked saved = %d, want the same figure above 0", c.name, a, b)
		}
	}
}
