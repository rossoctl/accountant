package engine

// spHash is the ItemHash that NewBody keeps for the item with text h.
func spHash(h string) uint64 { return ItemHash([]byte(h)) }

func spHashes(items []spItem) []uint64 {
	var out []uint64
	for _, it := range items {
		out = append(out, spHash(it.h))
	}
	return out
}

func spSizes(items []spItem) []int32 {
	var out []int32
	for _, it := range items {
		out = append(out, int32(it.n))
	}
	return out
}

// spIns is a pure insertion of items at message at, with its fingerprint.
func spIns(id string, at int, items []spItem, fp bool) Operation {
	op := Operation{ID: "o-" + id, Kind: KindRewrite, Operator: "op." + id, ChangeID: id, At: msg(at),
		SizeAfter: Size{Bytes: spBytes(items)}, MessageSplice: &MessageSplice{At: at, Inserted: len(items)}}
	if fp {
		op.InsertedHashes = spHashes(items)
	}
	return op
}

// spSum is a summary of the items removed at message at, replaced by out, with its fingerprint.
func spSum(id string, at int, removed []spItem, out spItem, fp bool) Operation {
	op := Operation{ID: "o-" + id, Kind: KindRewrite, Operator: "op." + id, ChangeID: id, At: msg(at),
		SizeBefore: Size{Bytes: spBytes(removed)}, SizeAfter: Size{Bytes: out.n},
		MessageSplice: &MessageSplice{At: at, Removed: len(removed), Inserted: 1}}
	if fp {
		op.RemovedHashes, op.RemovedSizes, op.InsertedHashes = spHashes(removed), spSizes(removed), []uint64{spHash(out.h)}
	}
	return op
}

// spRem is a pure removal of the items at message at, with its fingerprint.
func spRem(id string, at int, removed []spItem, fp bool) Operation {
	op := Operation{ID: "o-" + id, Kind: KindRewrite, Operator: "op." + id, ChangeID: id, At: msg(at),
		SizeBefore: Size{Bytes: spBytes(removed)}, MessageSplice: &MessageSplice{At: at, Removed: len(removed)}}
	if fp {
		op.RemovedHashes, op.RemovedSizes = spHashes(removed), spSizes(removed)
	}
	return op
}

// spInPlace is a change of the whole item at message at, from the item before to the item after.
func spInPlace(id string, at int, before, after spItem, ttl string) Operation {
	return Operation{ID: "o-" + id, Kind: KindRewrite, Operator: "op." + id, ChangeID: id, At: msg(at),
		SizeBefore: Size{Bytes: before.n}, SizeAfter: Size{Bytes: after.n},
		BeforeHash: spHash(before.h), AfterHash: spHash(after.h), SetsTTL: ttl}
}
