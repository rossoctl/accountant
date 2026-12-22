package wire

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/rossoctl/accountant"
	"github.com/tidwall/gjson"
)

// A host passes its own operator prefix and ChangeID namespace. The tests use neutral ones, to show
// this package names no host, and to keep the expected operators and ChangeIDs easy to read.
const (
	testPrefix = "acme."
	testNS     = "ns:"
)

// rawLen is the byte length of a body's value at path, as EnvelopeOps sizes a position.
func rawLen(t *testing.T, body, path string) int {
	t.Helper()
	r := gjson.Get(body, path)
	if !r.Exists() {
		t.Fatalf("no value at %q in %s", path, body)
	}
	return len(r.Raw)
}

// one returns the single op EnvelopeOps produced, or fails.
func one(t *testing.T, ops []accountant.Operation) accountant.Operation {
	t.Helper()
	if len(ops) != 1 {
		t.Fatalf("want one op, got %d: %+v", len(ops), ops)
	}
	return ops[0]
}

func TestEnvelopeOpsAddedDeclarationDefaultAttribution(t *testing.T) {
	cl := `{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"name":"a"},{"name":"b"}],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpToolSchema,
		At:         accountant.Position{Section: accountant.SectionTools, Index: 1},
		SizeBefore: accountant.Size{Bytes: 0},
		SizeAfter:  accountant.Size{Bytes: rawLen(t, fw, "tools.1")},
		ChangeID:   testNS + OpToolSchema + ":" + TextChangeID("decl-added:", "b"),
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("added declaration, no owner:\n got %+v\nwant %+v", op, want)
	}
}

func TestEnvelopeOpsOwnerNamesAnInjectedDeclaration(t *testing.T) {
	cl := `{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"name":"a"},{"name":"inject"}],"messages":[{"role":"user","content":"hi"}]}`
	owner := func(name string) (string, bool) {
		if name == "inject" {
			return "injector", true
		}
		return "", false
	}
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, owner))
	if op.Operator != testPrefix+"injector" {
		t.Errorf("owner operator = %q, want %q", op.Operator, testPrefix+"injector")
	}
	if op.ChangeID != testNS+"injector:"+TextChangeID("decl-added:", "inject") {
		t.Errorf("owner ChangeID = %q", op.ChangeID)
	}
}

func TestEnvelopeOpsOwnerMissFallsBackToDefault(t *testing.T) {
	cl := `{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"name":"a"},{"name":"b"}],"messages":[{"role":"user","content":"hi"}]}`
	owner := func(string) (string, bool) { return "", false } // never claims a name
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, owner))
	if op.Operator != testPrefix+OpToolSchema {
		t.Errorf("owner miss operator = %q, want default %q", op.Operator, testPrefix+OpToolSchema)
	}
}

func TestEnvelopeOpsRemovedDeclaration(t *testing.T) {
	cl := `{"tools":[{"name":"a"},{"name":"b"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpToolFilter,
		At:         accountant.Position{Section: accountant.SectionTools, Index: 1},
		SizeBefore: accountant.Size{Bytes: rawLen(t, cl, "tools.1")},
		SizeAfter:  accountant.Size{Bytes: 0},
		ChangeID:   testNS + OpToolFilter + ":" + TextChangeID("decl-removed:", "b\x00"),
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("removed declaration:\n got %+v\nwant %+v", op, want)
	}
}

func TestEnvelopeOpsRemovedDeclarationsUseSpans(t *testing.T) {
	cl := `{"tools":[{"name":"a"},{"name":"b"},{"name":"c"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.At.Index != 1 || len(op.Spans) != 2 {
		t.Fatalf("two removals want one op at index 1 with two spans: %+v", op)
	}
	wantBytes := rawLen(t, cl, "tools.1") + rawLen(t, cl, "tools.2")
	if op.SizeBefore.Bytes != wantBytes || op.SizeAfter.Bytes != 0 {
		t.Errorf("removed span sizes = %d->%d, want %d->0", op.SizeBefore.Bytes, op.SizeAfter.Bytes, wantBytes)
	}
	if op.ChangeID != testNS+OpToolFilter+":"+TextChangeID("decl-removed:", "b\x00c\x00") {
		t.Errorf("removed ChangeID = %q", op.ChangeID)
	}
}

func TestEnvelopeOpsRepeatedNameRemovalIsUnplaceable(t *testing.T) {
	cl := `{"tools":[{"name":"a"},{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	if ops := EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil); ops != nil {
		t.Errorf("a removal among repeated names must give nil, got %+v", ops)
	}
}

func TestEnvelopeOpsRewrittenInPlace(t *testing.T) {
	clDecl := `{"name":"a","description":"old"}`
	fwDecl := `{"name":"a","description":"new text"}`
	cl := `{"tools":[` + clDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[` + fwDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpToolSchema,
		At:         accountant.Position{Section: accountant.SectionTools, Index: 0},
		SizeBefore: accountant.Size{Bytes: rawLen(t, cl, "tools.0")},
		SizeAfter:  accountant.Size{Bytes: rawLen(t, fw, "tools.0")},
		ChangeID:   testNS + OpToolSchema + ":" + TextChangeID("decl-rewritten:", "a"),
		// A tools rewrite in place IS fingerprinted (unlike a relabel, see relabelOp's comment):
		// the engine's fingerprintApplies searches the rewrite's own section, not messages only.
		BeforeHash: itemHash(clDecl, false),
		AfterHash:  itemHash(fwDecl, false),
	}
	if want.BeforeHash == 0 || want.AfterHash == 0 || want.BeforeHash == want.AfterHash {
		t.Fatalf("test setup gave a degenerate hash pair: before=%d after=%d", want.BeforeHash, want.AfterHash)
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("rewrite in place:\n got %+v\nwant %+v", op, want)
	}
}

// The AfterHash of a tools rewrite in place must be the SAME hash Parse itself would give the
// forwarded declaration's own position (PosHash.Item, design Q12) -- not just a hash this package
// computed consistently with itself. A host that fingerprints with a different hash than Parse's own
// would never see fingerprintApplies resolve anything, since it compares against PosHash.Item exactly.
func TestEnvelopeOpsRewrittenInPlaceFingerprintMatchesParse(t *testing.T) {
	clDecl := `{"name":"a","description":"old"}`
	fwDecl := `{"name":"a","description":"new text"}`
	cl := `{"tools":[` + clDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[` + fwDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))

	clBody, _, err := Parse([]byte(cl))
	if err != nil {
		t.Fatalf("Parse(client): %v", err)
	}
	fwBody, _, err := Parse([]byte(fw))
	if err != nil {
		t.Fatalf("Parse(forwarded): %v", err)
	}
	// Tools is the first section Parse/NewBody hashes (Body.Start[0]), so op.At.Index maps straight
	// in; op.At.Section confirms this test did not drift onto another section.
	if op.At.Section != accountant.SectionTools {
		t.Fatalf("op.At.Section = %q, want tools", op.At.Section)
	}
	wantBefore := clBody.Pos[clBody.Start[0]+op.At.Index].Item
	wantAfter := fwBody.Pos[fwBody.Start[0]+op.At.Index].Item
	if op.BeforeHash != wantBefore || op.AfterHash != wantAfter {
		t.Errorf("fingerprint = {before:%d after:%d}, want Parse's own PosHash.Item {before:%d after:%d}",
			op.BeforeHash, op.AfterHash, wantBefore, wantAfter)
	}
}

func TestEnvelopeOpsHeadTTLRelabelAlone(t *testing.T) {
	clDecl := `{"name":"t","cache_control":{"type":"ephemeral"}}`
	fwDecl := `{"name":"t","cache_control":{"type":"ephemeral","ttl":"1h"}}`
	cl := `{"tools":[` + clDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[` + fwDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	h := itemHash(clDecl, false)
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpHeadTTL,
		At:         accountant.Position{Section: accountant.SectionTools, Index: 0},
		SizeBefore: accountant.Size{Bytes: len(clDecl)},
		SizeAfter:  accountant.Size{Bytes: len(fwDecl)},
		ChangeID:   TextChangeID("headttl:", "t"), // no host namespace; design §4.4 keys on "headttl:"
		// A relabel keeps equal BeforeHash/AfterHash; the engine's position rule, not its hash-based
		// end rule, decides a tools/system one (markByHash is messages-only, accountant#233).
		BeforeHash: h,
		AfterHash:  h,
		SetsTTL:    "1h",
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("head-TTL relabel alone:\n got %+v\nwant %+v", op, want)
	}
}

// The trickiest existing logic: a host rewrites a declaration AND relabels its mark to 1h. The two
// must split into a rewrite op (to the forwarded bytes without the ttl) and a headttl op.
func TestEnvelopeOpsHeadTTLRelabelMidRewrite(t *testing.T) {
	clDecl := `{"name":"t","description":"old","cache_control":{"type":"ephemeral"}}`
	fwDecl := `{"name":"t","description":"new and longer","cache_control":{"type":"ephemeral","ttl":"1h"}}`
	cl := `{"tools":[` + clDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[` + fwDecl + `],"messages":[{"role":"user","content":"hi"}]}`
	ops := EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil)
	if len(ops) != 2 {
		t.Fatalf("a rewrite plus a relabel must be two ops, got %d: %+v", len(ops), ops)
	}
	mid, ok := withoutHeadTTL(clDecl, fwDecl)
	if !ok {
		t.Fatal("withoutHeadTTL did not split the change")
	}
	rewrite, head := ops[0], ops[1]
	if rewrite.Operator != testPrefix+OpToolSchema || rewrite.SizeBefore.Bytes != len(clDecl) || rewrite.SizeAfter.Bytes != len(mid) {
		t.Errorf("rewrite op = %+v, want %s %d->%d", rewrite, testPrefix+OpToolSchema, len(clDecl), len(mid))
	}
	if rewrite.ChangeID != testNS+OpToolSchema+":"+TextChangeID("decl-rewritten:", "t") {
		t.Errorf("rewrite ChangeID = %q", rewrite.ChangeID)
	}
	// The rewrite half (everything but the relabel) IS fingerprinted: it is a content change, not a
	// relabel, so relabelOp's SectionMessages gate does not apply to it.
	wantBefore, wantAfter := itemHash(clDecl, false), itemHash(mid, false)
	if rewrite.BeforeHash != wantBefore || rewrite.AfterHash != wantAfter {
		t.Errorf("rewrite fingerprint = {before:%d after:%d}, want {before:%d after:%d}",
			rewrite.BeforeHash, rewrite.AfterHash, wantBefore, wantAfter)
	}
	if head.Operator != testPrefix+OpHeadTTL || head.SizeBefore.Bytes != len(mid) || head.SizeAfter.Bytes != len(fwDecl) {
		t.Errorf("head op = %+v, want %s %d->%d", head, testPrefix+OpHeadTTL, len(mid), len(fwDecl))
	}
	if head.ChangeID != TextChangeID("headttl:", "t") {
		t.Errorf("head ChangeID = %q, want the bare headttl: form", head.ChangeID)
	}
	// A relabel keeps equal BeforeHash/AfterHash; the engine's position rule, not its hash-based end
	// rule, decides a tools/system one (markByHash is messages-only, accountant#233).
	wantHeadHash := itemHash(mid, false)
	if head.BeforeHash != wantHeadHash || head.AfterHash != wantHeadHash || head.SetsTTL != "1h" {
		t.Errorf("head fingerprint = {before:%d after:%d ttl:%q}, want {before:%d after:%d ttl:\"1h\"}",
			head.BeforeHash, head.AfterHash, head.SetsTTL, wantHeadHash, wantHeadHash)
	}
}

func TestEnvelopeOpsSystemRelabel(t *testing.T) {
	clBlk := `{"type":"text","text":"sys","cache_control":{"type":"ephemeral"}}`
	fwBlk := `{"type":"text","text":"sys","cache_control":{"type":"ephemeral","ttl":"1h"}}`
	cl := `{"system":[` + clBlk + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"system":[` + fwBlk + `],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionSystem {
		t.Errorf("system relabel op = %+v", op)
	}
	if op.ChangeID != TextChangeID("headttl:0:", textOf(clBlk)) {
		t.Errorf("system relabel ChangeID = %q", op.ChangeID)
	}
	// A relabel keeps equal BeforeHash/AfterHash; the engine's position rule, not its hash-based end
	// rule, decides a tools/system one (markByHash is messages-only, accountant#233).
	wantHash := itemHash(clBlk, false)
	if op.BeforeHash != wantHash || op.AfterHash != wantHash || op.SetsTTL != "1h" {
		t.Errorf("system relabel fingerprint = {before:%d after:%d ttl:%q}, want {before:%d after:%d ttl:\"1h\"}",
			op.BeforeHash, op.AfterHash, op.SetsTTL, wantHash, wantHash)
	}
}

func TestEnvelopeOpsSystemRelabelTwoBlocksSameTextGetTwoChangeIDs(t *testing.T) {
	blk := func(ttl string) string {
		if ttl == "" {
			return `{"type":"text","text":"rules","cache_control":{"type":"ephemeral"}}`
		}
		return `{"type":"text","text":"rules","cache_control":{"type":"ephemeral","ttl":"` + ttl + `"}}`
	}
	cl := `{"system":[` + blk("") + `,` + blk("") + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"system":[` + blk("1h") + `,` + blk("1h") + `],"messages":[{"role":"user","content":"hi"}]}`
	ops := EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil)
	if len(ops) != 2 {
		t.Fatalf("got %d ops, want 2: %+v", len(ops), ops)
	}
	if ops[0].ChangeID == ops[1].ChangeID {
		t.Errorf("two system blocks with the same text got one ChangeID: %q", ops[0].ChangeID)
	}
}

func TestEnvelopeOpsSystemRewrite(t *testing.T) {
	clBlk := `{"type":"text","text":"sys one"}`
	fwBlk := `{"type":"text","text":"sys two now"}`
	cl := `{"system":[` + clBlk + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"system":[` + fwBlk + `],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpToolFilter || op.At.Section != accountant.SectionSystem {
		t.Errorf("system rewrite op = %+v", op)
	}
	if op.ChangeID != testNS+OpToolFilter+":"+TextChangeID("system-rewritten:0:", "sys one") {
		t.Errorf("system rewrite ChangeID = %q", op.ChangeID)
	}
	// A system block rewritten in place (not a relabel) IS fingerprinted, the same as a tools
	// declaration rewrite: relabelOp's SectionMessages gate is about the equal-hash relabel rule
	// only, not about this section.
	wantBefore, wantAfter := itemHash(clBlk, false), itemHash(fwBlk, false)
	if wantBefore == 0 || wantAfter == 0 || wantBefore == wantAfter {
		t.Fatalf("test setup gave a degenerate hash pair: before=%d after=%d", wantBefore, wantAfter)
	}
	if op.BeforeHash != wantBefore || op.AfterHash != wantAfter {
		t.Errorf("system rewrite fingerprint = {before:%d after:%d}, want {before:%d after:%d}",
			op.BeforeHash, op.AfterHash, wantBefore, wantAfter)
	}
}

// The system rewrite's AfterHash must be the SAME hash Parse itself gives the forwarded block's own
// position (PosHash.Item, design Q12): see TestEnvelopeOpsRewrittenInPlaceFingerprintMatchesParse for
// why this is a separate check from pinning itemHash's own output against itself.
func TestEnvelopeOpsSystemRewriteFingerprintMatchesParse(t *testing.T) {
	clBlk := `{"type":"text","text":"sys one"}`
	fwBlk := `{"type":"text","text":"sys two now"}`
	cl := `{"system":[` + clBlk + `],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"system":[` + fwBlk + `],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))

	clBody, _, err := Parse([]byte(cl))
	if err != nil {
		t.Fatalf("Parse(client): %v", err)
	}
	fwBody, _, err := Parse([]byte(fw))
	if err != nil {
		t.Fatalf("Parse(forwarded): %v", err)
	}
	if op.At.Section != accountant.SectionSystem {
		t.Fatalf("op.At.Section = %q, want system", op.At.Section)
	}
	// System is the second section Parse/NewBody hashes (Body.Start[1]).
	wantBefore := clBody.Pos[clBody.Start[1]+op.At.Index].Item
	wantAfter := fwBody.Pos[fwBody.Start[1]+op.At.Index].Item
	if op.BeforeHash != wantBefore || op.AfterHash != wantAfter {
		t.Errorf("fingerprint = {before:%d after:%d}, want Parse's own PosHash.Item {before:%d after:%d}",
			op.BeforeHash, op.AfterHash, wantBefore, wantAfter)
	}
}

func TestEnvelopeOpsSystemCountChangeIsUnexplained(t *testing.T) {
	cl := `{"system":[{"type":"text","text":"a"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"system":[{"type":"text","text":"a"},{"type":"text","text":"b"}],"messages":[{"role":"user","content":"hi"}]}`
	if ops := EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil); ops != nil {
		t.Errorf("a system block count change must give nil, got %+v", ops)
	}
}

// The anchor is the LAST element of the LAST populated section, checked messages, system, tools
// (accountant#223): with a non-empty messages array, the anchor is the last message, not the first
// system block -- but the ChangeID still comes from the FIRST element of the FIRST populated
// section, order system, tools, messages, so it stays the system block here.
func TestEnvelopeOpsRootTTLRelabel(t *testing.T) {
	sysBlk := `{"type":"text","text":"sys"}`
	msgBlk := `{"role":"user","content":"hi"}`
	cl := `{"cache_control":{"type":"ephemeral"},"system":[` + sysBlk + `],"messages":[` + msgBlk + `]}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"system":[` + sysBlk + `],"messages":[` + msgBlk + `]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	h := accountant.ItemHash([]byte(msgBlk))
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpHeadTTL,
		At:         accountant.Position{Section: accountant.SectionMessages, Index: 0},
		SizeBefore: accountant.Size{Bytes: len(msgBlk)},
		SizeAfter:  accountant.Size{Bytes: len(msgBlk)},
		ChangeID:   ContentChangeID("headttl:root:", json.RawMessage(sysBlk)),
		BeforeHash: h,
		AfterHash:  h,
		SetsTTL:    "1h",
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("root TTL relabel:\n got %+v\nwant %+v", op, want)
	}
}

// With two or more messages, index 0 is not also the last index: a regression to the first
// element would still pass a one-message test, but not this one (accountant#228 review round 1).
func TestEnvelopeOpsRootTTLRelabelAnchorsOnLastOfTwoMessages(t *testing.T) {
	msg0 := `{"role":"user","content":"hi"}`
	msg1 := `{"role":"assistant","content":"hello there"}`
	cl := `{"cache_control":{"type":"ephemeral"},"messages":[` + msg0 + `,` + msg1 + `]}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[` + msg0 + `,` + msg1 + `]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	h := accountant.ItemHash([]byte(msg1))
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpHeadTTL,
		At:         accountant.Position{Section: accountant.SectionMessages, Index: 1},
		SizeBefore: accountant.Size{Bytes: len(msg1)},
		SizeAfter:  accountant.Size{Bytes: len(msg1)},
		ChangeID:   ContentChangeID("headttl:root:", json.RawMessage(msg0)),
		BeforeHash: h,
		AfterHash:  h,
		SetsTTL:    "1h",
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("root TTL relabel, two messages:\n got %+v\nwant %+v", op, want)
	}
}

// The anchor is read from the FORWARDED body, not the client's: a context operator reports
// positions in its own output (design §4.3), and the envelope ops run last, so their own output is
// the forwarded body. A client body with 3 messages and a forwarded body with 2 (as if a splice
// upstream of this reporter had already folded two client messages into one) must anchor on the
// forwarded body's last message, not the client's (accountant#228 review round 2).
func TestEnvelopeOpsRootTTLRelabelAnchorsInForwardedBodyAcrossASplice(t *testing.T) {
	msg0 := `{"role":"user","content":"hi"}`
	msg1 := `{"role":"assistant","content":"one"}`
	msg2 := `{"role":"user","content":"two"}`
	summary := `{"role":"user","content":"a summary of one and two"}`
	cl := `{"cache_control":{"type":"ephemeral"},"messages":[` + msg0 + `,` + msg1 + `,` + msg2 + `]}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[` + msg0 + `,` + summary + `]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	h := accountant.ItemHash([]byte(summary))
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpHeadTTL,
		At:         accountant.Position{Section: accountant.SectionMessages, Index: 1},
		SizeBefore: accountant.Size{Bytes: len(summary)},
		SizeAfter:  accountant.Size{Bytes: len(summary)},
		ChangeID:   ContentChangeID("headttl:root:", json.RawMessage(msg0)),
		BeforeHash: h,
		AfterHash:  h,
		SetsTTL:    "1h",
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("root TTL relabel across a splice:\n got %+v\nwant %+v", op, want)
	}
}

// The anchor hash must be the MARK-FREE bytes, the same ones Parse gives NewBody for a message
// position: a regression to hashing the raw bytes would pass every other test here, since none of
// their anchor messages carries a mark of its own (accountant#228 review round 2).
func TestEnvelopeOpsRootTTLRelabelHashesAnchorWithoutItsOwnMark(t *testing.T) {
	msg0 := `{"role":"user","content":"hi"}`
	msg1 := `{"role":"assistant","content":"marked","cache_control":{"type":"ephemeral"}}`
	cl := `{"cache_control":{"type":"ephemeral"},"messages":[` + msg0 + `,` + msg1 + `]}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[` + msg0 + `,` + msg1 + `]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	markFree := `{"role":"assistant","content":"marked"}`
	want := accountant.ItemHash(WithoutCacheMarks([]byte(msg1), gjson.Parse(msg1)))
	if op.BeforeHash != want || op.AfterHash != want {
		t.Errorf("anchor hash = %d, want %d (the mark-free bytes, %s)", op.BeforeHash, want, markFree)
	}
	if op.BeforeHash == accountant.ItemHash([]byte(msg1)) {
		t.Errorf("anchor hash equals the hash of the MARKED bytes: the mark was not stripped")
	}
}

// With no system and an EMPTY messages array (still an array, so EnvelopeOps still runs), the
// anchor falls through to tools.
func TestEnvelopeOpsRootTTLRelabelAnchorsOnToolsWithNoSystemOrMessages(t *testing.T) {
	toolBlk := `{"name":"a"}`
	cl := `{"cache_control":{"type":"ephemeral"},"tools":[` + toolBlk + `],"messages":[]}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"tools":[` + toolBlk + `],"messages":[]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL {
		t.Fatalf("root TTL relabel, tools anchor: op = %+v", op)
	}
	if op.At != (accountant.Position{Section: accountant.SectionTools, Index: 0}) {
		t.Errorf("root TTL relabel, tools anchor: At = %+v, want tools index 0", op.At)
	}
	// The fingerprint and SetsTTL do not depend on the anchor's section (accountant#233): only the
	// engine's hash-based end rule is messages-only, the position rule decides a tools/system anchor.
	wantHash := itemHash(toolBlk, false)
	if op.BeforeHash != wantHash || op.AfterHash != wantHash || op.SetsTTL != "1h" {
		t.Errorf("root TTL relabel, tools anchor: fingerprint = {before:%d after:%d ttl:%q}, want {before:%d after:%d ttl:\"1h\"}",
			op.BeforeHash, op.AfterHash, op.SetsTTL, wantHash, wantHash)
	}
}

func TestEnvelopeOpsRootTTLRelabelAnchorsOnMessagesWithNoSystemOrTools(t *testing.T) {
	cl := `{"cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL {
		t.Fatalf("root TTL relabel, messages anchor: op = %+v", op)
	}
	if op.At != (accountant.Position{Section: accountant.SectionMessages, Index: 0}) {
		t.Errorf("root TTL relabel, messages anchor: At = %+v, want messages index 0", op.At)
	}
}

// EnvelopeOps reads the Responses wire by the body's own shape: instructions as system, input as
// messages. A body with no messages (or input) array gives no ops.
func TestEnvelopeOpsPerWire(t *testing.T) {
	// Messages wire: an added declaration.
	cl := []byte(`{"tools":[{"name":"a"}],"messages":[{"role":"user","content":"hi"}]}`)
	fw := []byte(`{"tools":[{"name":"a"},{"name":"b"}],"messages":[{"role":"user","content":"hi"}]}`)
	op := one(t, EnvelopeOps(cl, fw, testPrefix, testNS, nil))
	if op.At.Section != accountant.SectionTools || op.At.Index != 1 {
		t.Fatalf("Messages added declaration: %+v", op)
	}
	// Responses wire: an instructions edit shows as a system rewrite.
	rcl := []byte(`{"instructions":"s","input":[{"role":"user","content":"hi"}]}`)
	rfw := []byte(`{"instructions":"s2","input":[{"role":"user","content":"hi"}]}`)
	rop := one(t, EnvelopeOps(rcl, rfw, testPrefix, testNS, nil))
	if rop.At.Section != accountant.SectionSystem {
		t.Fatalf("Responses instructions edit: %+v", rop)
	}
	// No messages and no input array: no conversation, so no ops.
	if ops := EnvelopeOps([]byte(`{"tools":[{"name":"a"}]}`), []byte(`{"tools":[{"name":"a"},{"name":"b"}]}`), testPrefix, testNS, nil); ops != nil {
		t.Fatalf("a body with no messages array must give nil: %+v", ops)
	}
}

// toolDeclName reads every wire's name, including a Chat function name and a connector's server.
func TestToolDeclNameSources(t *testing.T) {
	for _, c := range []struct {
		raw, want string
	}{
		{`{"name":"fn"}`, "fn"},
		{`{"type":"function","function":{"name":"chatfn"}}`, "chatfn"},
		{`{"mcp_server_name":"srv"}`, "srv"},
		{`{"server_label":"lbl"}`, "lbl"},
		{`{"type":"web_search_20250101"}`, "web_search_20250101"},
		{`{"description":"no name"}`, ""},
	} {
		if got := toolDeclName(gjson.Parse(c.raw)); got != c.want {
			t.Errorf("toolDeclName(%s) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// A declaration named only by its connector server is matched and added like any other.
func TestEnvelopeOpsMatchesConnectorByServer(t *testing.T) {
	cl := `{"tools":[{"mcp_server_name":"srv"}],"messages":[{"role":"user","content":"hi"}]}`
	fw := `{"tools":[{"mcp_server_name":"srv"},{"name":"b"}],"messages":[{"role":"user","content":"hi"}]}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.At.Index != 1 || op.ChangeID != testNS+OpToolSchema+":"+TextChangeID("decl-added:", "b") {
		t.Errorf("connector body, added b: %+v", op)
	}
}

func TestEnvelopeOpsStandaloneCachePointIsNoSystemBlock(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":"hi"}]`
	cp := `{"cachePoint":{"type":"default"}}`
	// A rewrite of the last system block anchors at its kept index (1), not its wire index (2).
	cl := `{"system":[{"text":"a"},` + cp + `,{"text":"b one"}],` + msgs + `}`
	fw := `{"system":[{"text":"a"},` + cp + `,{"text":"b two now"}],` + msgs + `}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.At.Section != accountant.SectionSystem || op.At.Index != 1 {
		t.Errorf("rewrite anchored at %+v, want system index 1", op.At)
	}
	// A moved or dropped standalone mark books no operation (a relabel in place is covered by
	// TestEnvelopeOpsStandaloneCachePointRelabelBooksHeadTTL).
	for _, other := range []string{
		`{"system":[{"text":"a"},{"text":"b one"},` + cp + `],` + msgs + `}`,
		`{"system":[{"text":"a"},{"text":"b one"}],` + msgs + `}`,
	} {
		if ops := EnvelopeOps([]byte(cl), []byte(other), testPrefix, testNS, nil); len(ops) != 0 {
			t.Errorf("want no op, got %+v for %s", ops, other)
		}
	}
	// The same for tools.
	tcl := `{"tools":[{"name":"a"},` + cp + `,{"name":"b"}],` + msgs + `}`
	tfw := `{"tools":[{"name":"a"},{"name":"b"},` + cp + `],` + msgs + `}`
	if ops := EnvelopeOps([]byte(tcl), []byte(tfw), testPrefix, testNS, nil); len(ops) != 0 {
		t.Errorf("tools: want no op, got %+v", ops)
	}
}

func TestEnvelopeOpsRootRelabelSkipsStandaloneCachePoint(t *testing.T) {
	// An empty messages array keeps EnvelopeOps running (it only requires an array, not entries), and
	// lets the anchor fall through to system, which is what this test means to exercise.
	msgs := `"messages":[]`
	cp := `{"cachePoint":{"type":"default"}}`
	cl := `{"cache_control":{"type":"ephemeral"},"system":[` + cp + `,{"text":"a"}],` + msgs + `}`
	fw := `{"cache_control":{"type":"ephemeral","ttl":"1h"},"system":[` + cp + `,{"text":"a"}],` + msgs + `}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionSystem || op.At.Index != 0 {
		t.Errorf("root relabel op = %+v", op)
	}
	if op.ChangeID != ContentChangeID("headttl:root:", json.RawMessage(`{"text":"a"}`)) {
		t.Errorf("anchored on the standalone entry: %+v", op)
	}
}

func TestEnvelopeOpsCachePointKeyRelabelBooksHeadTTL(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":"hi"}]`
	clBlk := `{"text":"sys","cachePoint":{"type":"default"}}`
	fwBlk := `{"text":"sys","cachePoint":{"type":"default","ttl":"1h"}}`
	cl := `{"system":[` + clBlk + `],` + msgs + `}`
	fw := `{"system":[` + fwBlk + `],` + msgs + `}`
	op := one(t, EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionSystem || op.At.Index != 0 {
		t.Errorf("system relabel op = %+v", op)
	}
	if op.ChangeID != TextChangeID("headttl:0:", "sys") {
		t.Errorf("system relabel ChangeID = %q", op.ChangeID)
	}
	if op.SizeBefore.Bytes != len(clBlk) || op.SizeAfter.Bytes != len(fwBlk) {
		t.Errorf("system relabel sizes = %d -> %d", op.SizeBefore.Bytes, op.SizeAfter.Bytes)
	}

	// A tool: the relabel is booked as headttl with the declaration's name.
	clTool := `{"name":"a","cachePoint":{"type":"default"}}`
	fwTool := `{"name":"a","cachePoint":{"type":"default","ttl":"1h"}}`
	tcl := `{"tools":[` + clTool + `],` + msgs + `}`
	tfw := `{"tools":[` + fwTool + `],` + msgs + `}`
	op = one(t, EnvelopeOps([]byte(tcl), []byte(tfw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionTools {
		t.Errorf("tool relabel op = %+v", op)
	}
	if op.ChangeID != TextChangeID("headttl:", "a") {
		t.Errorf("tool relabel ChangeID = %q", op.ChangeID)
	}
	if op.SizeBefore.Bytes != len(clTool) || op.SizeAfter.Bytes != len(fwTool) {
		t.Errorf("tool relabel sizes = %d -> %d", op.SizeBefore.Bytes, op.SizeAfter.Bytes)
	}

	// A tool rewritten and relabelled: a rewrite up to the unlabelled bytes, then the headttl op.
	rwTool := `{"name":"a","description":"d","cachePoint":{"type":"default","ttl":"1h"}}`
	ops := EnvelopeOps([]byte(tcl), []byte(`{"tools":[`+rwTool+`],`+msgs+`}`), testPrefix, testNS, nil)
	if len(ops) != 2 || ops[1].Operator != testPrefix+OpHeadTTL {
		t.Errorf("rewrite+relabel ops = %+v", ops)
	}

}

// TestEnvelopeOpsStandaloneCachePointRelabelBooksHeadTTL is accountant#216: a standalone cachePoint
// entry is no position, so its own relabel used to book nothing. standaloneCachePointOps now
// anchors it on the last kept position before it, the same position breakpointsOf itself maps the
// mark's breakpoint to.
func TestEnvelopeOpsStandaloneCachePointRelabelBooksHeadTTL(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":"hi"}]`

	// system: anchored on the kept entry right before the mark.
	anchor := `{"text":"a"}`
	scl := `{"system":[` + anchor + `,{"cachePoint":{"type":"default"}}],` + msgs + `}`
	sfw := `{"system":[` + anchor + `,{"cachePoint":{"type":"default","ttl":"1h"}}],` + msgs + `}`
	op := one(t, EnvelopeOps([]byte(scl), []byte(sfw), testPrefix, testNS, nil))
	anchorHash := itemHash(anchor, false)
	want := accountant.Operation{
		Kind:       accountant.KindRewrite,
		Operator:   testPrefix + OpHeadTTL,
		At:         accountant.Position{Section: accountant.SectionSystem, Index: 0},
		SizeBefore: accountant.Size{Bytes: len(anchor)},
		SizeAfter:  accountant.Size{Bytes: len(anchor)},
		ChangeID:   ContentChangeID("headttl:cachepoint:system:0:0:", json.RawMessage(anchor)),
		// A relabel keeps equal BeforeHash/AfterHash; the engine's position rule, not its hash-based
		// end rule, decides a standalone cachePoint one (markByHash is messages-only, accountant#233).
		BeforeHash: anchorHash,
		AfterHash:  anchorHash,
		SetsTTL:    "1h",
	}
	if !reflect.DeepEqual(op, want) {
		t.Errorf("standalone system relabel:\n got %+v\nwant %+v", op, want)
	}

	// tools: the same rule, anchored on the kept tool declaration before the mark.
	tAnchor := `{"name":"a"}`
	tcl := `{"tools":[` + tAnchor + `,{"cachePoint":{"type":"default"}}],` + msgs + `}`
	tfw := `{"tools":[` + tAnchor + `,{"cachePoint":{"type":"default","ttl":"1h"}}],` + msgs + `}`
	op = one(t, EnvelopeOps([]byte(tcl), []byte(tfw), testPrefix, testNS, nil))
	if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionTools || op.At.Index != 0 {
		t.Errorf("standalone tools relabel op = %+v", op)
	}
	if op.SizeBefore.Bytes != len(tAnchor) || op.SizeAfter.Bytes != len(tAnchor) {
		t.Errorf("standalone tools relabel sizes = %d -> %d, want equal (%d)", op.SizeBefore.Bytes, op.SizeAfter.Bytes, len(tAnchor))
	}

	// A mark with nothing before it (the first entry of its section) protects nothing: no op, the
	// same limit breakpointsOf itself has.
	fcl := `{"system":[{"cachePoint":{"type":"default"}},{"text":"a"}],` + msgs + `}`
	ffw := `{"system":[{"cachePoint":{"type":"default","ttl":"1h"}},{"text":"a"}],` + msgs + `}`
	if ops := EnvelopeOps([]byte(fcl), []byte(ffw), testPrefix, testNS, nil); len(ops) != 0 {
		t.Errorf("leading standalone mark: want no op, got %+v", ops)
	}

	// A client already at 1h, or a forwarded body that stays at 5m: no relabel, no op.
	for _, other := range []struct{ cl, fw string }{
		{sfw, sfw}, // already 1h on both sides
		{scl, scl}, // still 5m on both sides
	} {
		if ops := EnvelopeOps([]byte(other.cl), []byte(other.fw), testPrefix, testNS, nil); len(ops) != 0 {
			t.Errorf("no change: want no op, got %+v", ops)
		}
	}

	// Section length mismatch (an entry inserted or removed elsewhere): the position of the mark
	// cannot be trusted, so no op is booked -- the pre-existing limit, for a shape the fix does not
	// cover yet.
	gfw := `{"system":[` + anchor + `,{"text":"extra"},{"cachePoint":{"type":"default","ttl":"1h"}}],` + msgs + `}`
	if ops := EnvelopeOps([]byte(scl), []byte(gfw), testPrefix, testNS, nil); len(ops) != 0 {
		t.Errorf("section length mismatch: want no op, got %+v", ops)
	}

	// A mark swapped for content at one index, with the section length unchanged: the shape this
	// reporter trusts is gone, so the whole section reports no standalone op (it still falls back to
	// whatever systemOps/toolsOps themselves can explain, which is not under test here).
	hfw := `{"system":[` + anchor + `,{"text":"was a mark"}],` + msgs + `}`
	if ops := EnvelopeOps([]byte(scl), []byte(hfw), testPrefix, testNS, nil); len(ops) != 0 {
		t.Errorf("mark swapped for content: want no op, got %+v", ops)
	}
}

// TestEnvelopeOpsTwoStandaloneCachePointMarksShareOneAnchor is the finding from the first review
// round of accountant#216's fix: breakpointsOf merges two marks after one anchor into one
// breakpoint there, but EnvelopeOps books one operation PER MARK (one for each occasion the host
// may stop or restart just one of them), so the two must still get two distinct ChangeIDs. Before
// the occurrence count was added, both got the same one, which fails the engine's unique-change
// check and withholds the whole request's saving, not just the marks' premium.
func TestEnvelopeOpsTwoStandaloneCachePointMarksShareOneAnchor(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":"hi"}]`
	anchor := `{"text":"a"}`
	mark := `{"cachePoint":{"type":"default"}}`
	cl := `{"system":[` + anchor + `,` + mark + `,` + mark + `],` + msgs + `}`
	fw := `{"system":[` + anchor + `,{"cachePoint":{"type":"default","ttl":"1h"}},{"cachePoint":{"type":"default","ttl":"1h"}}],` + msgs + `}`
	ops := EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil)
	if len(ops) != 2 {
		t.Fatalf("want 2 ops (one per mark), got %d: %+v", len(ops), ops)
	}
	if ops[0].ChangeID == ops[1].ChangeID {
		t.Errorf("both marks got the same ChangeID %q: the engine's unique-change check would withhold the whole request", ops[0].ChangeID)
	}
	for i, op := range ops {
		if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionSystem || op.At.Index != 0 {
			t.Errorf("op %d = %+v, want headttl at system index 0", i, op)
		}
		if op.SizeBefore.Bytes != len(anchor) || op.SizeAfter.Bytes != len(anchor) {
			t.Errorf("op %d sizes = %d -> %d, want equal (%d)", i, op.SizeBefore.Bytes, op.SizeAfter.Bytes, len(anchor))
		}
	}
	want0 := ContentChangeID("headttl:cachepoint:system:0:0:", json.RawMessage(anchor))
	want1 := ContentChangeID("headttl:cachepoint:system:0:1:", json.RawMessage(anchor))
	if ops[0].ChangeID != want0 || ops[1].ChangeID != want1 {
		t.Errorf("ChangeIDs = %q, %q, want %q, %q", ops[0].ChangeID, ops[1].ChangeID, want0, want1)
	}
}

// TestEnvelopeOpsStandaloneCachePointNextToAnchorsOwnRelabel is the case the first review round
// asked for directly: the anchor itself carries a key-form cachePoint relabel (#215) in the same
// request as a standalone mark's relabel right after it. The two are reported as two separate
// operations with distinct ChangeIDs, and the section sum still holds: systemOps books the
// anchor's own size change, standaloneCachePointOps books a zero-size-delta op at the same index.
func TestEnvelopeOpsStandaloneCachePointNextToAnchorsOwnRelabel(t *testing.T) {
	msgs := `"messages":[{"role":"user","content":"hi"}]`
	anchorCl := `{"text":"a","cachePoint":{"type":"default"}}`
	anchorFw := `{"text":"a","cachePoint":{"type":"default","ttl":"1h"}}`
	cl := `{"system":[` + anchorCl + `,{"cachePoint":{"type":"default"}}],` + msgs + `}`
	fw := `{"system":[` + anchorFw + `,{"cachePoint":{"type":"default","ttl":"1h"}}],` + msgs + `}`
	ops := EnvelopeOps([]byte(cl), []byte(fw), testPrefix, testNS, nil)
	if len(ops) != 2 {
		t.Fatalf("want 2 ops, got %d: %+v", len(ops), ops)
	}
	for _, op := range ops {
		if op.Operator != testPrefix+OpHeadTTL || op.At.Section != accountant.SectionSystem || op.At.Index != 0 {
			t.Errorf("op = %+v, want headttl at system index 0", op)
		}
	}
	if ops[0].SizeBefore.Bytes != len(anchorCl) || ops[0].SizeAfter.Bytes != len(anchorFw) {
		t.Errorf("anchor's own relabel sizes = %d -> %d, want %d -> %d", ops[0].SizeBefore.Bytes, ops[0].SizeAfter.Bytes, len(anchorCl), len(anchorFw))
	}
	if ops[1].SizeBefore.Bytes != len(anchorCl) || ops[1].SizeAfter.Bytes != len(anchorCl) {
		t.Errorf("standalone mark's op sizes = %d -> %d, want equal (%d)", ops[1].SizeBefore.Bytes, ops[1].SizeAfter.Bytes, len(anchorCl))
	}
	if ops[0].ChangeID == ops[1].ChangeID {
		t.Errorf("the anchor's own relabel and the standalone mark's relabel share one ChangeID: %q", ops[0].ChangeID)
	}
}
