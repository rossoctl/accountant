package wire

import (
	"encoding/json"
	"hash/fnv"
	"strconv"

	"github.com/tidwall/gjson"
)

// THE RULE FOR A CHANGEID BUILT FROM CONTENT. A ChangeID is derived from what changed, never from
// the turn, so the same change gets the same ChangeID on every request and the engine's "a reported
// operation replaces the active one with its ChangeID" keeps it applied once. A cache mark is not
// content. A client moves its marks, and a host adds and relabels its own, between two requests that
// carry the same change. A ChangeID that hashed a mark gave the same change a new ID on each move.
// The engine then kept both operations, the sum check failed, and the request booked nothing.
//
// These two helpers are the only place a ChangeID hashes content. EnvelopeOps uses them so an
// envelope change keeps one stable ID across the turns that carry it.

// ContentChangeID is prefix plus a hash of the wire JSON parts, each read without its cache marks
// (WithoutCacheMarks). Use it when the ChangeID follows a message, a block, a declaration or any
// other element as it sits in the body. Every part must be valid JSON, such as gjson.Result.Raw.
func ContentChangeID(prefix string, parts ...json.RawMessage) string {
	h := fnv.New64a()
	for _, p := range parts {
		h.Write(WithoutCacheMarks(p, gjson.ParseBytes(p)))
		h.Write([]byte{0})
	}
	return prefix + strconv.FormatUint(h.Sum64(), 16)
}

// TextChangeID is prefix plus a hash of a plain string that holds no cache mark: a tool name, the
// names of removed tools joined by a zero byte, or the text of a block (see textOf). It is not for
// wire JSON; give that to ContentChangeID.
func TextChangeID(prefix, text string) string {
	h := fnv.New64a()
	h.Write([]byte(text))
	return prefix + strconv.FormatUint(h.Sum64(), 16)
}
