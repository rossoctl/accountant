package engine

import "slices"

// The splice fingerprint (accountant#200, Option B, step 2). A summary, a pure insertion or a pure removal
// may carry the hashes of the items it inserted and removed (Operation.InsertedHashes, RemovedHashes) and the
// sizes of the items it removed (RemovedSizes). The calculation then decides what the forwarded body proves,
// before the position and size rules run. Every rule here ends or keeps a change only on proof. When the lists
// are not set, or the proof is not complete, the rules in compute.go decide as before.

// spliceVerdict is what the forwarded body proves about one active splice.
type spliceVerdict int

const (
	spUnknown spliceVerdict = iota // no proof: the position and size rules decide
	spApplied                      // proof that it applies: no position rule ends it
	spRunBack                      // the removed items are back in the forwarded body: it ended
	spAbsent                       // its output is gone: it ended, unless an applied splice read the output
)

// messageItems is PosHash.Item of every message of b, in order.
func messageItems(b Body) []uint64 {
	if len(b.Pos) == 0 {
		return nil
	}
	i := sectionIndex(SectionMessages)
	out := make([]uint64, 0, b.sectionEnd(i)-b.Start[i])
	for j := b.Start[i]; j < b.sectionEnd(i); j++ {
		out = append(out, b.Pos[j].Item)
	}
	return out
}

// hasItems says whether every position of b has an Item.
func hasItems(b Body) bool {
	if len(b.Pos) == 0 {
		return false
	}
	for _, p := range b.Pos {
		if p.Item == 0 {
			return false
		}
	}
	return true
}

// chainFrom is h and the hashes that later changes gave the item, in order: a change whose BeforeHash is a
// hash of the list adds its AfterHash. The changes are the active and the reported ones that are not bad.
func (c *calcState) chainFrom(h uint64) []uint64 {
	if h == 0 {
		return nil // no hash: no chain (0 would match every change without a fingerprint)
	}
	out := []uint64{h}
	for i := 0; i < len(out) && len(out) <= len(c.items); i++ {
		for _, o := range c.items {
			if o.bad == "" && o.op.Kind == KindRewrite && !o.op.DryRun && o.op.BeforeHash == out[i] &&
				o.op.AfterHash != 0 && o.op.AfterHash != o.op.BeforeHash && !slices.Contains(out, o.op.AfterHash) {
				out = append(out, o.op.AfterHash)
			}
		}
	}
	return out
}

// chainBack is h and the hashes the item had before it: a change whose AfterHash is a hash of the list adds
// its BeforeHash.
func (c *calcState) chainBack(h uint64) []uint64 {
	out := []uint64{h}
	for i := 0; i < len(out) && len(out) <= len(c.items); i++ {
		for _, o := range c.items {
			if o.bad == "" && o.op.Kind == KindRewrite && !o.op.DryRun && o.op.AfterHash == out[i] &&
				o.op.BeforeHash != 0 && o.op.AfterHash != o.op.BeforeHash && !slices.Contains(out, o.op.BeforeHash) {
				out = append(out, o.op.BeforeHash)
			}
		}
	}
	return out
}

// runFoundGaps says whether the slots are in fwd in order. An item for which gap is true may sit between two
// slots: another splice inserted it inside the run. A slot matches any of its hashes.
func runFoundGaps(fwd []uint64, slots [][]uint64, gap func(uint64) bool) bool {
	for w := 0; w < len(fwd); w++ {
		pos, slot := w, 0
		for slot < len(slots) && pos < len(fwd) {
			switch {
			case slices.Contains(slots[slot], fwd[pos]):
				slot++
			case slot == 0 || gap == nil || !gap(fwd[pos]):
				pos = len(fwd) // no match from this start
				continue
			}
			pos++
		}
		if slot == len(slots) {
			return true
		}
	}
	return false
}

// insertedByOthers says whether h is an item that a splice other than k inserted (or a later link of it).
func (c *calcState) insertedByOthers(k int, h uint64) bool {
	for _, j := range c.splicers {
		o := c.items[j]
		if j == k || o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		for _, ih := range o.op.insertedHashes() {
			if slices.Contains(c.chainFrom(ih), h) {
				return true
			}
		}
	}
	return false
}

// spliceProofs decides the active splices that carry hashes (Operation.InsertedHashes, RemovedHashes), and
// then the active in-place changes that an applied splice may have read. It runs once, before the end rules.
// Nothing here guesses: a splice or a change without proof keeps the rules of compute.go.
func (c *calcState) spliceProofs() {
	c.clientItems = hasItems(c.client)
	if !c.clientItems || !c.fwdItems {
		return // a body without PosHash.Item: the old rules decide
	}
	if !c.allSplicesHaveLists() {
		return // the lists are all or nothing: a splice without them turns the list rules off for the request
	}
	c.markDirty()
	c.spliceLists = true
	c.spliceVerdicts()
	c.readByApplied()
}

// allSplicesHaveLists says whether every splice of the request carries well-formed lists (the hashes of the items it
// inserted, if it inserted any, and of the items it removed, if it removed any), and at least one splice is there. The
// lists are all or nothing: the library cannot see what a splice without lists inserted, so with one such splice in
// the thread (active or reported) every change keeps the old rules. A host must send lists on every splice.
func (c *calcState) allSplicesHaveLists() bool {
	n := 0
	for _, j := range c.splicers {
		o := c.items[j]
		if o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		s := o.op.MessageSplice
		if (s.Inserted > 0 && o.op.insertedHashes() == nil) || (s.Removed > 0 && o.op.removedHashes() == nil) {
			return false
		}
		n++
	}
	return n > 0
}

// markDirty is the one rule for duplicate hashes. A splice is clean when no hash of its InsertedHashes is a hash of
// a client message, of an item that another splice inserts too, or of a live output (the AfterHash, or a later
// link of its chain) of a non-bad, non-mark-only in-place change on another item (accountant#248: that output
// sits in the forwarded body too, so it can name 2 items just as a client message or another splice's insertion
// can), and no hash of its RemovedHashes is in the client's messages more often than in its own removed
// run (a hash would name two items). A splice that is not clean, and every splice that reads its output, whose
// output it reads, or that removes a hash that it removes too, is not clean either. The lists of such a splice are off for this calculation (item.listsOff): the
// old rules decide it, and it is no reader, no consumer and no consumed splice for the list rules. A change whose
// hash chain meets a hash of such a splice has noLists: the hash place of a relabel (markByHash) does not decide it
// either. All of it is computed once, before any list rule runs.
func (c *calcState) markDirty() {
	count := map[uint64]int{}
	for _, h := range messageItems(c.client) {
		count[h]++
	}
	insBy := map[uint64]int{} // the number of splices that insert a hash: 2 or more name 2 items
	for _, j := range c.splicers {
		for _, h := range c.items[j].op.insertedHashes() {
			insBy[h]++
		}
	}
	// afterH is the AfterHash of every non-bad in-place change that is not a mark-only change, and that has a
	// live output in the forwarded body (accountant#248): an inserted hash that equals it names 2 items, the
	// same as a client message or another splice's insertion. A change reported this request is as live a
	// claim on its AfterHash as a carried one (round1 finding A, accountant#248): the host just ran it, so its
	// output is fresh. The output is "live" when a hash of its chain (chainFrom: the AfterHash itself, or
	// whatever a later change rewrote it to) is really in the forwarded body (round1 finding B,
	// accountant#248): a later change may have rewritten the output again before the forwarded body was
	// built, so only the chain's later link is really there, not the bare AfterHash. A change the host
	// stopped this request usually has no live link in the forwarded body (it shows the input again, or
	// nothing of it), so its old AfterHash usually does not join afterH either way: the code cannot tell
	// whose item a forwarded hash names, so it does not try. Dirtying only turns a splice's own lists off (the
	// old rules then decide it), so a false positive here is conservative, never a wrong result.
	fwdH := messageItems(c.fwd)
	afterH := map[uint64]bool{}
	for _, it := range c.items {
		op := it.op
		if it.bad == "" && op.Kind == KindRewrite && !op.DryRun &&
			op.MessageSplice == nil && op.AfterHash != 0 && op.AfterHash != op.BeforeHash &&
			sharesAny(c.chainFrom(op.AfterHash), fwdH) {
			afterH[op.AfterHash] = true
		}
	}
	dirty := map[int]bool{}
	for _, j := range c.splicers {
		op := c.items[j].op
		for _, h := range op.insertedHashes() {
			if count[h] > 0 || insBy[h] > 1 || afterH[h] {
				dirty[j] = true
			}
		}
		run := map[uint64]int{}
		for _, h := range op.removedHashes() {
			run[h]++
		}
		for h, n := range run {
			if count[h] > n {
				dirty[j] = true
			}
		}
	}
	reads := func(i, j int) bool { // splice j removes an item that splice i inserted
		for _, ih := range c.items[i].op.insertedHashes() {
			if sharesAny(c.chainFrom(ih), c.items[j].op.removedHashes()) { // it may have read a later link of the item
				return true
			}
		}
		return false
	}
	for changed := true; changed; {
		changed = false
		for _, i := range c.splicers {
			for _, j := range c.splicers {
				if i != j && dirty[i] != dirty[j] && (reads(i, j) || reads(j, i) || sharesAny(c.items[i].op.removedHashes(), c.items[j].op.removedHashes())) {
					dirty[i], dirty[j], changed = true, true, true
				}
			}
		}
	}
	taint := map[uint64]bool{}
	for j := range dirty {
		it := c.items[j]
		for _, l := range [][]uint64{it.op.InsertedHashes, it.op.RemovedHashes} {
			for _, h := range l {
				taint[h] = true
			}
		}
		it.listsOff = true
	}
	if len(taint) == 0 {
		return
	}
	for _, it := range c.items {
		if it.op.BeforeHash == 0 || it.op.MessageSplice != nil {
			continue
		}
		for _, h := range append(c.chainBack(it.op.BeforeHash), c.chainFrom(it.op.AfterHash)...) {
			if taint[h] {
				it.noLists = true
			}
		}
	}
}

// spliceVerdicts sets fpApplied or ended on the active splices that carry hashes.
//
// Rules, for a splice with inserted items (a summary, a pure insertion). The run is its InsertedHashes, in
// order. A slot also holds the hashes that later changes gave the inserted item (chainFrom). A later applied
// splice may have read some slots: its RemovedHashes hold a hash of the slot (a summary of a summary, a summary
// that starts inside an insertion). Those slots are inside what that splice replaced, so they are not looked for.
//  1. Every slot is read by a later applied splice, or the rest of the run is in the forwarded messages in order
//     (another splice's items may sit between two slots): the splice applies. This proof beats the position rule.
//  2. The rest of the run is not anywhere in the forwarded messages (no slot hash): its output is gone. It ended.
//  3. An item of the RemovedHashes run is in the forwarded messages: the splice did not remove it, so it ended.
//  4. Anything else (a part of the run) is no proof.
//
// A pure removal has no output. One item of its RemovedHashes in the forwarded messages ends it. None of its
// hashes in the forwarded messages is the proof that it applies. Anything else is no proof.
//
// A hash that is also in the client's own messages is no proof (a duplicate item, or the host inserted a copy
// of a client item): the splice keeps the rules of compute.go.
//
// A later splice (higher item index) reads the output of an earlier one, never the reverse, so the splices are
// decided from the last to the first, and an ended splice reads nothing.
func (c *calcState) spliceVerdicts() {
	fwd := messageItems(c.fwd)
	proven := map[int]bool{} // the splices after the one decided that are reported in this request or have the verdict "applies"
	verdict := map[int]spliceVerdict{}
	for n := len(c.splicers) - 1; n >= 0; n-- {
		k := c.splicers[n]
		it := c.items[k]
		if it.ended || it.bad != "" || it.op.DryRun {
			continue
		}
		v := spUnknown
		if it.active {
			v = c.spliceVerdict(k, fwd, proven)
			verdict[k] = v
		}
		proven[k] = !it.active || v == spApplied
	}
	ended := false
	for k, v := range verdict {
		it := c.items[k]
		switch v {
		case spApplied:
			it.fpApplied = true
		case spRunBack, spAbsent:
			it.ended, ended = true, true
		}
	}
	// A splice that removes only items that an ended splice inserted has nothing to remove: it ended too.
	for again := ended; again; {
		again = false
		for k := range verdict {
			if it := c.items[k]; !it.ended && c.removesOnlyEnded(it) {
				it.ended, it.fpApplied, ended, again = true, false, true, true
			}
		}
	}
	if ended {
		placeReported(c.items) // the host did not apply a splice that ended: the reported operations ran without it
	}
}

// removesOnlyEnded says whether every item that the splice removed is an item (or a later link of one) that
// an ended splice inserted.
func (c *calcState) removesOnlyEnded(it *item) bool {
	rem := it.rem()
	if rem == nil {
		return false
	}
	for _, h := range rem {
		found := false
		for _, j := range c.splicers {
			o := c.items[j]
			if !o.ended || !o.active {
				continue
			}
			for _, ih := range o.ins() {
				found = found || slices.Contains(c.chainFrom(ih), h)
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// slotSets is, for each inserted hash, the hash and the hashes that later changes gave the item.
func (c *calcState) slotSets(ins []uint64) [][]uint64 {
	out := make([][]uint64, len(ins))
	for i, h := range ins {
		out[i] = c.chainFrom(h)
	}
	return out
}

// spliceVerdict reads one splice's hashes against the forwarded messages fwd.
// proven is the later splices that prove what they read (reported in this
// request, or the verdict "applies").
func (c *calcState) spliceVerdict(k int, fwd []uint64, proven map[int]bool) spliceVerdict {
	ins, rem := c.items[k].ins(), c.items[k].rem()
	if ins == nil && rem == nil {
		return spUnknown
	}
	// A splice removes its whole run, so one removed hash in the forwarded messages shows that it did not remove it.
	// With none in the forwarded messages the run is gone: the splice applies (a pure removal). The lists of a splice
	// that is not clean are dropped (markDirty), so no hash here names two items.
	remStrong, runBack := rem != nil, false
	for _, h := range rem {
		if slices.Contains(fwd, h) {
			runBack = true
		}
	}
	if remStrong && c.removedItemReadLater(k, rem) {
		return spRunBack // a later change took one of its removed items as input, so the splice did not remove it
	}
	if ins != nil {
		slots := c.slotSets(ins)
		var rest [][]uint64 // the slots that no later splice read
		for _, s := range slots {
			if !c.readByLater(k, s, proven) {
				rest = append(rest, s)
			}
		}
		anySlot := false
		for _, h := range fwd {
			for _, s := range rest {
				anySlot = anySlot || slices.Contains(s, h)
			}
		}
		switch {
		case len(rest) == 0, runFoundGaps(fwd, rest, func(h uint64) bool { return c.insertedByOthers(k, h) }):
			return spApplied
		case runBack:
			return spRunBack
		case !anySlot:
			return spAbsent
		}
		return spUnknown
	}
	if runBack {
		return spRunBack
	}
	if remStrong {
		return spApplied // every removed hash is a proof, and none is in the forwarded messages
	}
	return spUnknown
}

// removedItemReadLater says whether a change after k in the pipeline took, as its input, an item that splice k
// removed. The later change need not apply now: its first report saw the item, so k had not removed it then. Only an
// ended splice is left out: a later splice that applies has the hash in its RemovedHashes, or a later in-place change has it as its
// BeforeHash. The later change ran on an item that k would have removed first, so k did not apply.
func (c *calcState) removedItemReadLater(k int, rem []uint64) bool {
	for j := k + 1; j < len(c.items); j++ {
		o := c.items[j]
		if o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		if slices.Contains(rem, o.op.BeforeHash) && o.op.Kind == KindRewrite && o.op.MessageSplice == nil {
			return true
		}
		for _, h := range o.rem() {
			if slices.Contains(rem, h) {
				return true
			}
		}
	}
	return false
}

// readByLater says whether a splice after k that is a proven reader read the slot s (a hash of it is in its RemovedHashes).
func (c *calcState) readByLater(k int, s []uint64, proven map[int]bool) bool {
	for _, j := range c.splicers {
		if j <= k || !proven[j] {
			continue
		}
		for _, h := range c.items[j].rem() {
			if slices.Contains(s, h) {
				return true
			}
		}
	}
	return false
}

// readState says whether an applied splice read the output of an in-place change.
type readState int

const (
	readUnknown readState = iota
	readYes               // the splice read the item with the change applied
	readNo                // the splice read the item without it: the change is stopped
)

// readByApplied ends the active in-place changes that an applied splice read without them (accountant#205).
//
// An applied summary or removal replaced the item that the change edited, so the forwarded body has no item
// of the change, and the hash and mark rules prove nothing there. The splice's own lists tell what it read,
// item by item. Item i of the removed run has the hash RemovedHashes[i] and the size RemovedSizes[i]:
//   - With hashes: the change was read when the hash is its AfterHash, or a later link of its chain. It was not
//     read when the hash is its BeforeHash, an earlier link, or the client's own item.
//   - With sizes (a change of the cache mark only has equal hashes, so only the size tells): the splice read
//     the client's size b plus the changes it read. The change was not read when RemovedSizes[i] - b equals
//     the sum of the changes that the splice certainly read. It was read when that sum plus the change's own
//     size delta gives it. Another value is no proof.
//
// A change that the splice did not read is stopped: it ran before the splice in the pipeline, so it would
// have been read. Only a splice later in the pipeline than the change counts. The change keeps the rules
// of compute.go when the item sits at the slot of a pure insertion (its position is ambiguous), when no splice
// with lists covers it, or when the lists do not decide.
func (c *calcState) readByApplied() {
	state := map[int]readState{}
	for pass := 0; pass < 2; pass++ { // a size proof can use the hash proof of another change on the same item
		for k, it := range c.items {
			if state[k] != readUnknown || !it.active || it.ended || !c.wholeItemChange(it) {
				continue
			}
			state[k] = c.readOf(k, it, state)
			switch state[k] {
			case readNo:
				it.ended = true
			case readYes:
				it.fpApplied = true // inside what the splice replaced: the forwarded body has no item of it to test
			}
		}
	}
}

// wholeItemChange says whether it is an in-place change of one whole item of the messages section.
func (c *calcState) wholeItemChange(it *item) bool {
	op := it.op
	return it.bad == "" && op.Kind == KindRewrite && !op.DryRun && op.MessageSplice == nil && len(op.Spans) == 0 &&
		len(it.spans) == 1 && it.spans[0].before.Bytes > 0 && it.spans[0].from.Section == SectionMessages
}

// readerOf finds the splice that read the item at the client position cp for the change at item index k: the
// first applied splice after k in the pipeline whose range covers the position, and the index of the item in
// its removed run. A splice before k only moves the position. ok is false when the position cannot be placed.
func (c *calcState) readerOf(k int, sp span) (j, i int, ok bool) {
	p := sp.from
	for _, jj := range c.splicers {
		o := c.items[jj]
		if o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		s := o.op.MessageSplice
		if jj > k && p.Index >= s.At && p.Index < s.At+s.Removed {
			return jj, p.Index - s.At, true
		}
		var applied bool
		if p, applied = apply(p, s, false); !applied {
			return 0, 0, false // an earlier splice removed it: the change ran on that splice's output
		}
	}
	return 0, 0, false
}

// readOf decides whether the splice that replaced the item of change k read the change.
func (c *calcState) readOf(k int, it *item, state map[int]readState) readState {
	op := it.op
	if op.BeforeHash != 0 && op.AfterHash != 0 && op.BeforeHash != op.AfterHash {
		if st := c.readByHash(k, it); st != readUnknown {
			return st
		}
	}
	if op.BeforeHash != 0 && op.BeforeHash == op.AfterHash {
		if st := c.readByMarkHash(k, it); st != readUnknown {
			return st
		}
	}
	if op.BeforeHash != 0 && c.itemGone(c.chainFrom(op.BeforeHash)) {
		return readUnknown // the item is not forwarded and no splice read it: its position is another item's
	}
	sp := it.spans[0]
	if c.onInsertedSlot(k, sp) {
		return readUnknown
	}
	j, i, ok := c.readerOf(k, sp)
	if !ok {
		return readUnknown
	}
	reader := c.items[j]
	ci, okc := c.client.flat(sp.from)
	rs := reader.sizes()
	if rs == nil || !okc {
		return readUnknown
	}
	// Sum the changes that the splice certainly read: the ones reported in this request before it (they ran
	// before it in the pipeline), and the carried ones that the lists prove it read. Another carried change
	// on the item with a size delta makes the sum unknown. A change at the slot of a pure insertion may edit
	// the inserted item, not this one: it is left out.
	want := int(rs[i]) - int(c.client.Pos[ci].Bytes)
	certain := 0
	for o, other := range c.items {
		if o != k && o < j && !other.ended && c.spanChangeOn(other, sp.from) {
			return readUnknown // a change of a part of the same item moves the size: the sum is not known
		}
		if o == k || o >= j || other.ended || !c.wholeItemChange(other) || c.clientSide(o, other.spans[0].from) != sp.from ||
			(c.onInsertedSlot(o, other.spans[0]) && !c.onClientItem(other)) || c.otherItemByHash(it, other) {
			continue
		}
		d := other.spans[0].after.Bytes - other.spans[0].before.Bytes
		switch {
		case !other.active || state[o] == readYes:
			certain += d
		case state[o] == readNo || d == 0:
		default:
			return readUnknown
		}
	}
	mine := sp.after.Bytes - sp.before.Bytes
	switch {
	case mine == 0:
		return readUnknown
	case want == certain:
		return readNo
	case want == certain+mine:
		return readYes
	}
	return readUnknown
}

// readByHash decides by hashes alone, with no position: a later applied splice read an item of the change's
// lineage (the hash before the change, the hash it gave, or a later link). The change was read when that hash
// is its AfterHash or a later link, and not read otherwise: the splice read the item without it. The lineage of
// a client item is not proof when the client holds more than one copy of a hash (it could be the other item),
// and the change applies when its output is still in the forwarded messages.
func (c *calcState) readByHash(k int, it *item) readState {
	if !c.clientItems || !c.fwdItems {
		return readUnknown
	}
	op := it.op
	after := c.chainFrom(op.AfterHash)
	back := c.chainBack(op.BeforeHash)
	lineage := append(slices.Clone(back), after...)
	for _, h := range back {
		lineage = append(lineage, c.chainFrom(h)...) // a change that replaced a stopped one starts from the same item
	}
	cli, fwd := messageItems(c.client), messageItems(c.fwd)
	for _, h := range lineage {
		if n := countOf(cli, h); n > 1 || (n == 1 && !slices.Contains(back, h)) {
			return readUnknown // a copy of a client item
		}
	}
	for _, h := range after {
		if slices.Contains(fwd, h) {
			return readUnknown // its output is in the forwarded messages: the end rules decide
		}
	}
	for _, j := range c.splicers {
		o := c.items[j]
		if j <= k || o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		for _, h := range o.rem() {
			switch {
			case slices.Contains(after, h):
				return readYes
			case slices.Contains(lineage, h):
				return readNo
			}
		}
	}
	return readUnknown
}

// otherItemByHash says whether the two changes are certainly on different items, by hash: both have hashes, and
// the hashes before the changes share no link (no chain and no common first hash).
func (c *calcState) otherItemByHash(a, b *item) bool {
	if a.op.BeforeHash == 0 || b.op.BeforeHash == 0 {
		return false
	}
	back := c.chainBack(a.op.BeforeHash)
	for _, h := range c.chainBack(b.op.BeforeHash) {
		if slices.Contains(back, h) {
			return false
		}
	}
	return true
}

// onClientItem says whether the change edits an item of the client's own messages, by hash: the hash before the
// change, or an earlier link of its chain, is the hash of a client message. The position cannot tell this from an
// item that a pure insertion added at the same slot.
func (c *calcState) onClientItem(it *item) bool {
	if !c.clientItems || it.op.BeforeHash == 0 {
		return false
	}
	cli := messageItems(c.client)
	for _, h := range c.chainBack(it.op.BeforeHash) {
		if countOf(cli, h) == 1 {
			return true
		}
	}
	return false
}

// readByMarkHash decides a change of the cache mark only (BeforeHash equals AfterHash) with no position. The
// hash names the item at the change's input, and the mark is in the size, not in the hash. A later applied splice
// that read an item with this hash, once, read it before the change when its size is the size before, and after the
// change when it is the size after. The hash must be only once in the client's messages and in the splice's run,
// and no other change may have given the item another state in between (the hash would differ then).
//
// A change later in the pipeline may give the item a new hash before any splice reads it (accountant#219): a
// shrink on the same item, right after the relabel. The hash route alone finds no match then, because the
// splice's RemovedHashes hold the hash after the shrink, not the relabel's. Size continuity closes the gap:
// a change Y whose BeforeHash is the relabel's hash and whose SizeBefore is the relabel's SizeAfter ran on the
// same item, right after it. A splice that read Y's output (by Y's own hash chain) read the relabel's size too.
// This only proves "read" (never "not read"): the chain shows what a later splice read, not what it skipped.
func (c *calcState) readByMarkHash(k int, it *item) readState {
	sp := it.spans[0]
	if !c.clientItems || sp.before.Bytes == sp.after.Bytes || countOf(messageItems(c.client), it.op.BeforeHash) > 1 {
		return readUnknown
	}
	if st := c.markHashDirect(k, it.op.BeforeHash, sp.before.Bytes, sp.after.Bytes); st != readUnknown {
		return st
	}
	cli := messageItems(c.client)
	for j := k + 1; j < len(c.items); j++ {
		y := c.items[j]
		if y.bad != "" || y.op.Kind != KindRewrite || y.op.DryRun || y.op.MessageSplice != nil ||
			y.op.BeforeHash == 0 || y.op.BeforeHash != it.op.BeforeHash || y.op.AfterHash == y.op.BeforeHash ||
			int(y.op.SizeBefore.Bytes) != sp.after.Bytes {
			continue
		}
		for _, h := range c.chainFrom(y.op.AfterHash) {
			if !slices.Contains(cli, h) && c.markHashReadExactly(j, h, y.op.SizeAfter.Bytes) {
				return readYes
			}
		}
	}
	return readUnknown
}

// markHashDirect is the hash-equals-before-and-after case of readByMarkHash: the item kept the one hash
// through the change, so a later splice's RemovedHashes names it directly.
func (c *calcState) markHashDirect(k int, hash uint64, before, after int) readState {
	for _, j := range c.splicers {
		o := c.items[j]
		if j <= k || o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		rh, rs := o.rem(), o.sizes()
		if rh == nil || rs == nil {
			continue
		}
		at := -1
		for i, h := range rh {
			if h == hash {
				if at >= 0 {
					return readUnknown
				}
				at = i
			}
		}
		switch {
		case at < 0:
		case int(rs[at]) == after:
			return readYes
		case int(rs[at]) == before:
			return readNo
		default:
			return readUnknown
		}
	}
	return readUnknown
}

// markHashReadExactly says whether a splice after item index j removed an item with the given hash and
// exactly the given size: the proof that the splice read the item in that state.
func (c *calcState) markHashReadExactly(j int, hash uint64, size int) bool {
	for _, jj := range c.splicers {
		o := c.items[jj]
		if jj <= j || o.ended || o.bad != "" || o.op.DryRun {
			continue
		}
		rh, rs := o.rem(), o.sizes()
		if rh == nil || rs == nil {
			continue
		}
		for i, h := range rh {
			if h == hash && int(rs[i]) == size {
				return true
			}
		}
	}
	return false
}

func countOf(xs []uint64, h uint64) int {
	n := 0
	for _, x := range xs {
		if x == h {
			n++
		}
	}
	return n
}

// sawOriginalByLists says whether the splice read the client's own items f..t (flat, messages), by its lists:
// each removed item has the hash of the client's item, and the size of it. A change of the cache mark only
// leaves the hash and changes the size, so both lists must be there and agree. ok is false when one list is
// missing or not well-formed, or the range is not as long as the removed run: the size guess of sawOriginal
// decides then.
func (c *calcState) sawOriginalByLists(it *item, f, t int) (saw, ok bool) {
	n := t - f + 1
	rh, rs := it.rem(), it.sizes()
	if len(rh) != n || len(rs) != n || !c.clientItems {
		return false, false
	}
	for i := 0; i < n; i++ {
		if c.client.Pos[f+i].Item != rh[i] || int(c.client.Pos[f+i].Bytes) != int(rs[i]) {
			return false, true
		}
	}
	return true, true
}

// mayBeConsumedByLists is mayBeConsumed for a change with hashes, using the lists of the applied splices that
// remove items. The change was read by such a splice only when its RemovedHashes hold a hash of the item's
// lineage: the hash before the change, or the hash it gave, or a later link. When every applied removing splice
// has its list and none holds such a hash, nothing read the change, and the forwarded body would still have its
// output: the change ended. A splice without a list keeps the rule of mayBeConsumed.
func (c *calcState) mayBeConsumedByLists(k int, it *item, sp span) bool {
	if !c.clientItems || !c.fwdItems {
		return c.mayBeConsumed(k, sp)
	}
	lineage := append(c.chainBack(it.op.BeforeHash), c.chainFrom(it.op.AfterHash)...)
	for _, j := range c.splicers {
		o := c.items[j]
		if o.ended || o.bad != "" || o.op.DryRun || o.op.MessageSplice.Removed == 0 {
			continue
		}
		rh := o.rem()
		if rh == nil {
			return c.mayBeConsumed(k, sp)
		}
		for _, h := range rh {
			if slices.Contains(lineage, h) {
				return true
			}
		}
	}
	return false
}

// markByHash places a change of the cache mark only (BeforeHash equals AfterHash, SetsTTL set) by the hash of its
// item, with no position. The item is the one forwarded item with the hash before the change, or a hash that a later
// change gave it. Then the change applies while the forwarded mark at that item has the TTL it sets, and it ended
// otherwise. It needs a splice list in the request (a host that sends none keeps the position rule), item hashes
// in the forwarded body, and exactly one such item: no copy of the hash, and the item not read by a splice.
// known is false when it cannot tell. (spliceLists is set only when both bodies have item hashes.)
//
// This rule exists for a splice, which only ever touches messages: it reasons about an item moving or
// disappearing under an insertion or removal, with messageItems and itemGone searching the messages
// section only. A relabel anchored in tools or system never meets a splice (accountant#233), so this
// rule has nothing to add there; known stays false and the position rule below (compute.go) decides it
// instead, the same way it already decides a messages relabel when the host sends no splice lists.
func (c *calcState) markByHash(k int, it *item) (applied, known bool) {
	if it.spans[0].from.Section != SectionMessages ||
		it.noLists || !c.spliceLists || !c.fwdItems || it.op.BeforeHash == 0 || it.op.BeforeHash != it.op.AfterHash {
		return false, false
	}
	hs := c.chainFrom(it.op.BeforeHash)
	// A hash that is also in the client's own messages is no proof, except for the item of the change itself: the
	// client message at the mapped position of the change. A relabel on an inserted copy of a client item has the
	// client's hash, and the position holds the anchor, another item.
	cli := messageItems(c.client)
	own := uint64(0)
	if ci, ok := c.client.flat(c.clientSide(k, it.spans[0].from)); ok && !c.onInsertedSlot(k, it.spans[0]) {
		own = c.client.Pos[ci].Item
	}
	for _, h := range hs { // every hash of the chain
		inClient := slices.Contains(cli, h)
		if inClient && (h != own || countOf(cli, h) != 1) {
			return false, false // a copy in the client body
		}
	}
	si := sectionIndex(SectionMessages)
	at := -1
	for j := c.fwd.Start[si]; j < c.fwd.sectionEnd(si); j++ {
		if slices.Contains(hs, c.fwd.Pos[j].Item) {
			if at >= 0 {
				return false, false
			}
			at = j
		}
	}
	if at < 0 {
		return false, c.itemGone(hs) // the item is not forwarded: the change cannot apply
	}
	return c.markHasTTL(c.fwd.position(at), it.op.SetsTTL), true
}

// itemGone says whether an item with one of the hashes hs is certainly not in the forwarded messages: none is
// there, none is a hash of a client message (a client item that no list explains could be inside a splice that
// has no list), and every applied splice that removes items has its RemovedHashes and none of them holds a hash
// of hs. It is the case of an item that a stopped insertion added.
func (c *calcState) itemGone(hs []uint64) bool {
	if !c.clientItems || !c.fwdItems {
		return false
	}
	cli, fwd := messageItems(c.client), messageItems(c.fwd)
	for _, h := range hs {
		if slices.Contains(cli, h) || slices.Contains(fwd, h) {
			return false
		}
	}
	for _, j := range c.splicers {
		o := c.items[j]
		if o.ended || o.bad != "" || o.op.DryRun || o.op.MessageSplice.Removed == 0 {
			continue
		}
		rh := o.rem()
		if rh == nil {
			return false
		}
		for _, h := range hs {
			if slices.Contains(rh, h) {
				return false
			}
		}
	}
	return true
}

// spanChangeOn says whether the change edits a part of the item at client position p (it has Spans over it) with a
// size delta.
func (c *calcState) spanChangeOn(it *item, p Position) bool {
	op := it.op
	if it.bad != "" || op.Kind != KindRewrite || op.DryRun || op.MessageSplice != nil {
		return false
	}
	for _, sp := range it.spans {
		if len(op.Spans) > 0 && sp.from.Section == p.Section && sp.from.Index <= p.Index && p.Index <= sp.to.Index &&
			sp.after.Bytes != sp.before.Bytes {
			return true
		}
	}
	return false
}

// ins, rem and sizes are the lists of a splice for the list rules. A splice that is not clean has none (markDirty).
func (it *item) ins() []uint64 {
	if it.listsOff {
		return nil
	}
	return it.op.insertedHashes()
}

func (it *item) rem() []uint64 {
	if it.listsOff {
		return nil
	}
	return it.op.removedHashes()
}

func (it *item) sizes() []int32 {
	if it.listsOff {
		return nil
	}
	return it.op.removedSizes()
}

// sharesAny says whether the two lists have a hash in common.
func sharesAny(a, b []uint64) bool {
	for _, h := range a {
		if slices.Contains(b, h) {
			return true
		}
	}
	return false
}
