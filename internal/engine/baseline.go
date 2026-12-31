package engine

// The baseline stops at the client's compaction point (accountant#151, spec R58, design §6.9).
//
// The baseline is the client body: what the client alone would have sent. A real client cannot send a
// body above its model's window. When the body reaches the compaction point, the client compacts: it
// replaces the messages so far with a short summary. The baseline then holds the summary and the
// messages that come after. A span that a rewrite removed from the old messages is not in that baseline,
// so it saves nothing against it.
//
// The library models this with one fact for each thread: the baseline cut, the last client position that
// the baseline summarized. A span of a rewrite that starts at or before the cut, in the messages section,
// books no saving. The summary of the baseline is taken as the same size as the forwarded body over the
// removed span, so the baseline tokens are the client tokens less what those spans removed. The baseline
// then grows by the same messages as the client body, and it compacts again when it reaches the point again.
//
// Every choice lowers a saving, never raises one (R45), with one bound exception noted at BreakUsed and
// in design §6.9's "known limit":
//   - A span that starts at or before the cut books nothing, also when it reaches past the cut.
//   - The cut covers the whole client body of the request on which the baseline reaches the point.
//   - A break (row 1, §5.2) whose rewrite span starts in the cut is also a break the baseline's own
//     compaction would have caused, so it is charged InBaseline once for each cut. A later break in the
//     same cut still counts. A cut that fires again right after another still counts as the same cut
//     (BreakUsed carries forward) unless the baseline held below the point in between: only then is the
//     new cut a real new compaction, and only then does it start with its break unused again.
//   - The cost of the baseline's own compaction call, and the cold write of its summary beyond the one
//     break charged above, are not counted. The library never sees that call, so no price exists for it.
//     A baseline that pays them is more expensive, so a saving against it is larger.

// baselineCut is the stored fact. It is the last client position that the baseline summarized, as a flat
// index, and the hash at that position. A hash covers its whole prefix (PosHash.Hash), so an equal hash
// proves that the client body still starts with the messages that the baseline summarized.
//
// BreakUsed says whether this cut already gave one break InBaseline (R58): the baseline's own compaction
// would also have written its summary cold, so the first break whose rewrite span starts in the cut is
// charged to the baseline, once. Fired says whether the request that last stored this cut also found the
// baseline at or above the point (baselineCompaction fired on it), as opposed to one that only found the
// stored cut still held. A snapshot made before these fields existed (accountant#250, v3) restores both
// true: before this PR, an in-cut row 1 break was counted, so the cut's one real break may already have
// happened, and treating a continuous firing chain as unbroken denies a cut that fires next its free
// break. Either way, absence denies the free break, which can only lower a saving (R45).
type baselineCut struct {
	At        int
	Hash      uint64
	BreakUsed bool
	Fired     bool
}

// compactionPoint is the token count at which the client compacts: what the host gives (CompactionPoint
// and Window, the lower when it gives both), else the default window of the model (modelwindow.go). 0 means
// no point: the baseline never compacts, as before.
func (m RequestMeta) compactionPoint() int {
	p, w := max(m.CompactionPoint, 0), max(m.Window, 0)
	switch {
	case p > 0 && w > 0:
		return min(p, w)
	case p > 0:
		return p
	case w > 0:
		return w
	}
	return m.defaultWindow()
}

// holds says whether the client body still starts with the messages that the cut summarized.
func (b *baselineCut) holds(client Body) bool {
	return b != nil && b.At >= client.Start[2] && b.At < len(client.Pos) && client.Pos[b.At].Hash == b.Hash
}

// inCut says whether the span of item k starts in the messages that the baseline summarized.
func (c *calcState) inCut(k int, sp span) bool {
	if c.cutAt < 0 {
		return false
	}
	f := mustFlat(c.client, c.clientSide(k, sp.from))
	return f >= c.client.Start[2] && f <= c.cutAt
}

// spanOfItemAt is item k's span whose forwarded range covers the flat forwarded position at, the same
// match that itemsAt uses to find k in the first place. The bool is false, with a zero span, when none
// matches.
func (c *calcState) spanOfItemAt(k, at int) (span, bool) {
	for _, sp := range c.items[k].spans {
		from, ok1 := c.fwdSide(k, sp.from)
		to, ok2 := c.fwdSide(k, sp.to)
		if !ok1 || !ok2 {
			continue
		}
		if f, t := mustFlat(c.fwd, from), mustFlat(c.fwd, to); f <= at && at <= t {
			return sp, true
		}
	}
	return span{}, false
}

// itemInCut says whether item k is a rewrite, not bad, not a dry run, whose span at the forwarded
// position at starts in the cut (inCut). It is used to find whether the rewrite that a break at row 1
// (§5.2) is charged to, at the break's own position, is also the one the baseline's own compaction would
// have made (R58). It tests the span at at, not any span of k: a change with other spans outside the cut
// must not be marked InBaseline for a break that its in-cut span did not cause. k never names an ended
// item: breakItemAt (and the itemsAt it uses) already excludes one.
func (c *calcState) itemInCut(k, at int) bool {
	if k < 0 {
		return false
	}
	it := c.items[k]
	if it.bad != "" || it.op.Kind != KindRewrite || it.op.DryRun {
		return false
	}
	sp, ok := c.spanOfItemAt(k, at)
	return ok && c.inCut(k, sp)
}

// cutAlreadyUsed says whether the cut this request holds already charged a break InBaseline (R58). The
// stored cut must still hold (b.holds): a client edit that drops the stored prefix, even one that leaves
// the new last position at the same flat index, starts a fresh cut, unused (accountant#264 review).
//
// When this request's cut only holds the stored one, unchanged, the answer is the stored BreakUsed as
// is. When this request's cut just fired - extending the stored one, or re-stating it at the same index
// because the point is still reached - the new cut carries the stored BreakUsed forward only when the
// stored cut was itself part of the same continuous firing chain (its own Fired): the baseline never held
// below the point since. A cut that fires right after a request that held without firing - the baseline
// really dropped below the point and crossed it again - is a new compaction, and starts unused, whatever
// the old cut's BreakUsed was.
func (c *calcState) cutAlreadyUsed() bool {
	bc := c.s.baselineCut
	if bc == nil || !bc.holds(c.client) {
		return false
	}
	if c.cutFired {
		return bc.Fired && bc.BreakUsed
	}
	return bc.BreakUsed
}

// cutFiredOrCarried is what nextState persists as the next cut's Fired. When the fire test ran this
// request (cutTested), it is the test's own answer (cutFired): the baseline was measured, so a held
// result here really does mean it held below the point, breaking the firing chain for the next cut. When
// the test did not run at all - skipsPricing, or a body with no messages (baselineCompaction's early
// returns) - the baseline was not measured, so the stored cut's own Fired carries forward unchanged: an
// unpriced request between two firing requests must not look like a hold that breaks the chain
// (accountant#264 review, round 2).
func (c *calcState) cutFiredOrCarried() bool {
	if c.cutTested {
		return c.cutFired
	}
	bc := c.s.baselineCut
	return bc != nil && bc.holds(c.client) && bc.Fired
}

// cutDrop is the net tokens, by the ratio, that the spans at or before the cut took out of the client body. A
// span that added tokens counts as a negative drop, so the baseline grows with it: that fires the next cut sooner,
// and a cut that fires sooner can only lower a saving. The total is never below 0.
func (c *calcState) cutDrop() int {
	n := 0
	for k, it := range c.items {
		if it.ended || it.bad != "" || it.op.Kind != KindRewrite || it.op.DryRun {
			continue
		}
		for _, sp := range it.spans {
			if c.inCut(k, sp) {
				n += c.spanDrop(k, sp)
			}
		}
	}
	return max(n, 0)
}

// spanDrop is the ratio's figure for the tokens a span removed: before less after.
func (c *calcState) spanDrop(k int, sp span) int {
	bm, am := c.rangeMedia(k, sp.before, sp, true), c.rangeMedia(k, sp.after, sp, false)
	return c.ratio.sizeOf(sp.before.Bytes, bm) - c.ratio.sizeOf(sp.after.Bytes, am)
}

// baselineCompaction finds the cut of this request. It keeps the stored cut while the client body still
// holds it, and it makes a new cut when the baseline reaches the compaction point. A request with no point
// has no cut. A request that cannot be priced keeps the whole stored cut, Fired included, and makes no
// new one: it never ran the fire test, so it is not a measurement that the baseline held below the point
// (cutTested stays false; see cutFiredOrCarried).
func (c *calcState) baselineCompaction() {
	c.cutAt = -1
	c.cutPoint = c.r.meta.compactionPoint()
	// c.s is never changed here: nextState restores its cut for an out-of-order request.
	if c.cutPoint > 0 && c.s.baselineCut.holds(c.client) {
		c.cutAt = c.s.baselineCut.At
	}
	last := len(c.client.Pos) - 1
	if c.cutPoint <= 0 || c.skipsPricing() || last < c.client.Start[2] {
		return
	}
	c.cutTested = true
	if c.ratio.upTo(c.client, last)-c.cutDrop() >= c.cutPoint {
		c.cutAt, c.cutFired = last, true
	}
}

// recordCut sets the Result's record of the baseline compaction, when a point applies. A request that is not
// priced gets it too, with the stored cut, Fired false and NotBooked 0.
func (c *calcState) recordCut(res *Result) {
	if c.cutPoint <= 0 {
		return
	}
	rec := &BaselineCompaction{Point: c.cutPoint, Fired: c.cutFired, NotBooked: c.cutSkipped}
	if c.cutAt >= 0 {
		at := c.client.position(c.cutAt)
		rec.At = &at
	}
	res.BaselineCompaction = rec
}
