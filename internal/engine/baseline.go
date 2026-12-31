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
// Every choice lowers a saving, never raises one (R54):
//   - A span that starts at or before the cut books nothing, also when it reaches past the cut.
//   - The cut covers the whole client body of the request on which the baseline reaches the point.
//   - A break (row 1, §5.2) whose rewrite span starts in the cut is also a break the baseline's own
//     compaction would have caused, so it is charged InBaseline once for each cut. A later break in the
//     same cut still counts; a new cut starts with its break unused again.
//   - The cost of the baseline's own compaction call, and the cold write of its summary beyond the one
//     break charged above, are not counted. The library never sees that call, so no price exists for it.
//     A baseline that pays them is more expensive, so a saving against it is larger.

// baselineCut is the stored fact. It is the last client position that the baseline summarized, as a flat
// index, and the hash at that position. A hash covers its whole prefix (PosHash.Hash), so an equal hash
// proves that the client body still starts with the messages that the baseline summarized.
//
// BreakUsed says whether this cut already gave one break InBaseline (R58): the baseline's own compaction
// would also have written its summary cold, so the first break whose rewrite span starts in the cut is
// charged to the baseline, once. A snapshot made before BreakUsed existed restores it false, so the first
// break after an upgrade is still free; that can only lower a saving (R54).
type baselineCut struct {
	At        int
	Hash      uint64
	BreakUsed bool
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

// itemInCut says whether item k is a rewrite, not bad, not a dry run, with a span that starts in the cut
// (inCut). It is used to find the rewrite that a break at row 1 (§5.2) is charged to, when that rewrite is
// also the one the baseline's own compaction would have made (R58).
func (c *calcState) itemInCut(k int) bool {
	if k < 0 {
		return false
	}
	it := c.items[k]
	if it.bad != "" || it.op.Kind != KindRewrite || it.op.DryRun {
		return false
	}
	for _, sp := range it.spans {
		if c.inCut(k, sp) {
			return true
		}
	}
	return false
}

// cutBreakUsed says whether the cut this request holds (c.cutAt) already charged a break InBaseline (R58):
// the stored cut is the same one, and it was already used. A newly fired cut (this request reached the
// point) is never used yet, because no earlier request could have charged a break against it.
func (c *calcState) cutBreakUsed() bool {
	return c.s.baselineCut != nil && c.s.baselineCut.At == c.cutAt && c.s.baselineCut.BreakUsed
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
// has no cut. A request that cannot be priced keeps the stored cut and makes no new one.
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
