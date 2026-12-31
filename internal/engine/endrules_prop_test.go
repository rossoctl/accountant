package engine

import (
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A property test for the end rules (accountant#200, item 2).
//
// A generator builds a random script for one thread: a client body that grows, and a host pipeline of
// changes (in-place shrinks by up to 3 operators, 1-hour relabels on the cache mark, pure insertions,
// summary splices and pure removals). A simulator plays the script with the public calls (BeginRequest,
// Add, EndRequest, Compute). It builds the true forwarded body from the changes it really applies, so it
// knows which changes are still applied. After every request it checks 2 properties:
//
//  1. No sum or conservation check fails.
//  2. The active changes after Compute are the changes the simulator applied.
//
// A change is reported on its first request. After that the host either carries it (reports nothing) or
// reports it again. The host must report it again when its operation differs from the last reported one,
// because a carried change replays the stored operation. This keeps every script valid.
//
// Contract the generator assumes (see accountant#206): a host that reports a change again also reports
// every later change of its pipeline again, in pipeline order. The engine reads a carried change as
// earlier in the pipeline than every reported one.
//
// Out of scope: the client never edits an earlier message and never compacts. It only appends. The end
// rules that fire on a client edit or a compaction (design §4.3) have no coverage here.
//
// Defaults: a fixed seed list, under 10 s. Long run: ACCT_PROPTEST_N=100000 (sequences) and
// ACCT_PROPTEST_SEED (first seed). Print the shapes: ACCT_PROPTEST_VERBOSE=1. List the known shapes as
// failures: ACCT_PROPTEST_NOSKIP=1.

const propRelabel = 11

type propChange struct {
	ID     string
	Kind   string // shrink | relabel | insert | summary | remove
	Op     string // operator name
	Target string // shrink, relabel: key of the item. insert, summary, remove: the anchor key
	Frac   int    // shrink: percent of the input that stays
	N      int    // insert: items. summary, remove: items covered
	Size   int    // insert: size of each item. summary: size of the summary
}

type propStep struct {
	Append   []int // sizes of new client messages
	Stop     []string
	Add      []propChange
	Rereport []string
	Hot      bool // a hot request: the previous forwarded prefix is read
}

type propScript struct {
	Init  []int
	Steps []propStep
	// Raw turns off the rule that a change reported again makes every later change report again. The
	// generator never sets it. A named case sets it to show that rule is needed.
	Raw bool
	// FP makes every in-place change carry its fingerprint (Operation.BeforeHash, AfterHash). The default
	// mode sends none, so it tests the size rules as before. The generator never sets it: the test sets
	// it on each script it runs in fingerprint mode, and the named cases show both modes.
	FP bool
	// FPSplice makes every splice carry its fingerprint (Operation.InsertedHashes, RemovedHashes,
	// RemovedSizes). It is for use with FP. The default mode sends none, so the size and position rules decide.
	FPSplice bool
	// Dup makes the first inserted item of an insertion with an even number, and the item of every summary, carry the
	// text (so the hash) of the last client message that the script starts with: a duplicate hash. An insertion with
	// an odd number stays clean, so a clean insertion meets a summary that is not. ACCT_PROPTEST_DUP=1.
	Dup bool
	// Mixed makes every third splice carry no lists (FPSplice on the others): a thread with a splice without lists.
	// ACCT_PROPTEST_MIXED=1.
	Mixed bool
	// DupIns makes the first inserted item of every insertion, and the item of every summary, carry one text that no
	// client message has: two splices that insert the same hash. ACCT_PROPTEST_DUPINS=1.
	DupIns bool
	// DupOut makes the first inserted item of an insertion, and the item of a summary, carry the text of an item
	// that an earlier shrink in the pipeline produced (so its hash), when such an item is there and sits outside
	// the splice's own range: accountant#248, the inserted hash equals the AfterHash of an in-place change on
	// another item. ACCT_PROPTEST_DUPOUT=1.
	DupOut bool
}

// lists says whether the splice c carries its lists.
func (s propScript) lists(c propChange) bool {
	return s.FPSplice && (!s.Mixed || propNum(c.ID)%3 != 0)
}

// shape names the kinds of change in a script, and the kinds that the host stops.
func (s propScript) shape() string {
	kind := map[string]string{}
	var kinds, stops []string
	for _, st := range s.Steps {
		for _, c := range st.Add {
			kind[c.ID] = c.Kind
			kinds = append(kinds, c.Kind)
		}
	}
	for _, st := range s.Steps {
		for _, id := range st.Stop {
			if k, ok := kind[id]; ok {
				stops = append(stops, "stop-"+k)
			}
		}
	}
	sort.Strings(kinds)
	sort.Strings(stops)
	return strings.Join(kinds, ",") + " " + strings.Join(stops, ",")
}

func (s propScript) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "init %v\n", s.Init)
	for i, st := range s.Steps {
		fmt.Fprintf(&sb, "req %d: append %v stop %v rereport %v\n", i, st.Append, st.Stop, st.Rereport)
		for _, c := range st.Add {
			fmt.Fprintf(&sb, "    add %+v\n", c)
		}
	}
	return sb.String()
}

type propItem struct {
	key  string
	hash string
	size int
}

type propLive struct {
	spec    propChange
	stopped bool
	last    *Operation
}

// propFailure is one violated property.
type propFailure struct {
	Req    int
	Prop   string // sum | conservation | active
	Detail string
	// Section is the section of the failed check, "" for the active property.
	Section string
	// Dir says which side holds the change that the other side lacks, in every case, also when a check
	// failed: "extra" (the engine keeps a change the host dropped), "missing" (the engine ended a change
	// the host still applies), "both" or "same".
	Dir string
	// UnderSummary says that a change the host stopped has its item inside a range that a summary removed.
	UnderSummary bool
	// AutoStopped says that the simulator stopped a splice by itself: its target was gone, or the summary
	// no longer shrank what it covered. The host stopped it, as if the script had said so.
	AutoStopped bool
	// AutoAtInsert says that, in fingerprint mode, the simulator stopped a relabel by itself (the client's
	// mark left its item) and that item is the anchor of a pure insertion: accountant#198.
	AutoAtInsert bool
	Trace        []string
}

// sig is the failure the shrinker keeps: the property, its section and the direction.
func (f *propFailure) sig() string { return f.Prop + "/" + f.Section + "/" + f.Dir }

// kind is the failure a known shape must show: the property and the direction.
func (f *propFailure) kind() string { return f.Prop + "/" + f.Dir }

// propHashes is the ItemHash of each item: the hash of its mark-free bytes, as NewBody keeps it.
func propHashes(items []propItem) []uint64 {
	var out []uint64
	for _, it := range items {
		out = append(out, ItemHash([]byte(it.hash)))
	}
	return out
}

func propWired(items []propItem) Body {
	h := make([]string, len(items))
	w := make([]int, len(items))
	for i, it := range items {
		h[i], w[i] = it.hash, it.size
	}
	return wired(h, w)
}

// propShrunkHash finds the hash text of an item, at an index for which skip is false, that a shrink gave a new
// hash earlier in the pipeline (its hash holds "/", see the "shrink" case of propScript.play): the text that
// accountant#248's DupOut mode reuses as a splice's output, to collide with that in-place change's AfterHash.
func propShrunkHash(items []propItem, skip func(int) bool) (string, bool) {
	for i, it := range items {
		if (skip == nil || !skip(i)) && strings.Contains(it.hash, "/") {
			return it.hash, true
		}
	}
	return "", false
}

func propIndex(items []propItem, key string) int {
	for i, it := range items {
		if it.key == key {
			return i
		}
	}
	return -1
}

func sameOp(a, b *Operation) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.At == b.At && a.SizeBefore == b.SizeBefore && a.SizeAfter == b.SizeAfter &&
		reflectSplice(a.MessageSplice, b.MessageSplice)
}

func reflectSplice(a, b *MessageSplice) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// play runs a script and returns the first violated property, or nil.
func (s propScript) play() *propFailure {
	ts := NewTrackers()
	var client []propItem
	for i, n := range s.Init {
		client = append(client, propItem{key: "m" + itoa(i), hash: "m" + itoa(i), size: n})
	}
	var live []*propLive
	var trace []string
	removed := map[string]bool{} // the keys that a summary removed, in any request
	autoStopped := false
	markedInserted := map[string]bool{}
	// dupOutBindings freezes, per splice ID, the shrink output hash that DupOut mode picked the first time the
	// splice ran: a later request must keep reporting the same InsertedHashes for a carried change, even once
	// the shrink it copied is itself stopped (its hash would otherwise no longer be in `work` to find).
	dupOutBindings := map[string]string{}
	var autoRelabel []string // fingerprint mode: the items of the relabels that the host stopped
	clock := t0
	var prevWork []propItem
	prevBP := -1
	facts := EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}
	for ri, st := range s.Steps {
		autoRelabel = autoRelabel[:0] // for this request only: the #205 skip must not widen over requests
		for _, n := range st.Append {
			k := "m" + itoa(len(client))
			client = append(client, propItem{key: k, hash: k, size: n})
		}
		for _, id := range st.Stop {
			for _, l := range live {
				if l.spec.ID == id {
					l.stopped = true
				}
			}
		}
		for _, c := range st.Add {
			live = append(live, &propLive{spec: c})
		}
		lastKey := client[len(client)-1].key
		// the pipeline
		work := slices.Clone(client)
		type applied struct {
			l  *propLive
			op Operation
		}
		var ops []applied
		for li := 0; li < len(live); li++ {
			l := live[li]
			if l.stopped {
				continue
			}
			c := l.spec
			op := Operation{Kind: KindRewrite, Operator: c.Op, ChangeID: c.ID}
			ok := false
			switch c.Kind {
			case "shrink", "relabel":
				i := propIndex(work, c.Target)
				if i < 0 || (s.FP && c.Kind == "relabel" && c.Target != lastKey && !strings.HasPrefix(c.Target, "i")) {
					// In fingerprint mode the host stops a relabel when the client's mark leaves its item.
					if i >= 0 {
						autoRelabel = append(autoRelabel, c.Target) // a stop under a summary is accountant#205
					}
					break
				}
				before := work[i].size
				hashBefore := ItemHash([]byte(work[i].hash))
				after := before + propRelabel
				if c.Kind == "shrink" {
					if before < 40 {
						break
					}
					after = max(20, before*c.Frac/100)
					work[i].hash += "/" + c.ID
				}
				work[i].size = after
				op.At, op.SizeBefore, op.SizeAfter = msg(i), Size{Bytes: before}, Size{Bytes: after}
				if s.FP {
					op.BeforeHash, op.AfterHash = hashBefore, ItemHash([]byte(work[i].hash)) // a relabel: equal hashes
					if c.Kind == "relabel" {
						op.SetsTTL = "1h"
					}
				}
				ok = true
			case "insert":
				i := propIndex(work, c.Target)
				if i < 0 {
					break
				}
				var ins []propItem
				for j := 0; j < c.N; j++ {
					k := "i" + c.ID + "." + itoa(j)
					h := k
					if s.DupIns && j == 0 {
						h = "dupins"
					}
					if s.Dup && j == 0 && propNum(c.ID)%2 == 0 { // an insertion with an odd number stays clean
						h = "m" + itoa(len(s.Init)-1)
					}
					if s.DupOut && j == 0 {
						if hv, ok := dupOutBindings[c.ID]; ok {
							h = hv
						} else {
							if sh, ok := propShrunkHash(work, nil); ok {
								h = sh
							}
							dupOutBindings[c.ID] = h // freeze the first request's choice, collision or not
						}
					}
					ins = append(ins, propItem{key: k, hash: h, size: c.Size})
				}
				work = slices.Insert(work, i, ins...)
				op.At, op.SizeBefore, op.SizeAfter = msg(i), Size{}, Size{Bytes: c.N * c.Size}
				op.MessageSplice = &MessageSplice{At: i, Removed: 0, Inserted: c.N}
				if s.lists(c) {
					op.InsertedHashes = propHashes(ins)
				}
				if s.FP && !markedInserted[c.ID] && !slices.ContainsFunc(client, func(it propItem) bool { return it.size == c.Size }) {
					// The host also marks the first item that it inserted, with a relabel after the insertion
					// in the pipeline (accountant#196 shape: the relabel sits at the slot of a client item). Not when
					// its size equals a client size: the size test cannot tell them apart (a known limit).
					markedInserted[c.ID] = true
					live = append(live, &propLive{spec: propChange{ID: "rl-i" + c.ID, Kind: "relabel", Op: "headttl", Target: "i" + c.ID + ".0"}})
				}
				ok = true
			case "summary", "remove":
				i := propIndex(work, c.Target)
				if i < 0 || i+c.N > len(work) || (c.Kind == "remove" && c.N >= len(work)) {
					break
				}
				sum := 0
				for _, it := range work[i : i+c.N] {
					sum += it.size
				}
				ins, after := []propItem(nil), 0
				if c.Kind == "summary" {
					k := "s" + c.ID
					h := k
					if s.Dup {
						h = "m" + itoa(len(s.Init)-1)
					}
					if s.DupIns {
						h = "dupins"
					}
					if s.DupOut {
						if hv, ok := dupOutBindings[c.ID]; ok {
							h = hv
						} else {
							if sh, ok := propShrunkHash(work, func(idx int) bool { return idx >= i && idx < i+c.N }); ok {
								h = sh
							}
							dupOutBindings[c.ID] = h // freeze the first request's choice, collision or not
						}
					}
					ins, after = []propItem{{key: k, hash: h, size: c.Size}}, c.Size
					if sum <= c.Size {
						break
					}
				}
				for _, it := range work[i : i+c.N] {
					removed[it.key] = true // a removal reads its range too (accountant#205, accountant#149 once hid this)
				}
				if s.lists(c) {
					op.RemovedHashes, op.InsertedHashes = propHashes(work[i:i+c.N]), propHashes(ins)
					for _, it := range work[i : i+c.N] {
						op.RemovedSizes = append(op.RemovedSizes, int32(it.size))
					}
				}
				work = slices.Replace(work, i, i+c.N, ins...)
				op.At, op.SizeBefore, op.SizeAfter = msg(i), Size{Bytes: sum}, Size{Bytes: after}
				op.MessageSplice = &MessageSplice{At: i, Removed: c.N, Inserted: len(ins)}
				ok = true
			}
			if !ok {
				l.stopped = true // the target is gone: the host never applies it again
				autoStopped = autoStopped || propSplice(c)
				continue
			}
			ops = append(ops, applied{l, op})
		}
		// the client body and the request
		cbody := propWired(client)
		cbp := []Breakpoint{{Pos: msg(len(client) - 1), TTL: "1h"}}
		if s.FP {
			cbp[0].TTL = "5m" // the relabel is what sets the 1-hour mark
		}
		fbody := propWired(work)
		fi := propIndex(work, lastKey)
		if fi < 0 {
			fi = len(work) - 1
		}
		fbp := []Breakpoint{{Pos: msg(fi), TTL: "1h"}}
		if s.FP {
			fbp[0].TTL = "5m"
			for _, a := range ops {
				if a.l.spec.Kind == "relabel" && a.l.spec.Target == lastKey && propIndex(work, lastKey) >= 0 { // a removed item has no mark
					fbp[0].TTL = "1h"
				} else if a.l.spec.Kind == "relabel" {
					if j := propIndex(work, a.l.spec.Target); j == fi {
						fbp[0].TTL = "1h" // the relabel's own slot: a removal took lastKey, and fi fell back to it
					} else if j >= 0 {
						fbp = append(fbp, Breakpoint{Pos: msg(j), TTL: "1h"}) // the host marks the inserted item
					}
				}
			}
		}
		if st.Hot {
			clock = clock.Add(30 * time.Second)
		} else {
			clock = clock.Add(2 * time.Hour)
		}
		r := ts.BeginRequest(RequestMeta{RequestID: "r" + itoa(ri), Session: "s1", At: clock}, cbody, cbp)
		want := map[string]bool{}
		// A change that is reported again makes the host report every later change of the pipeline
		// again, in pipeline order: the host ran that part of the pipeline again. The engine reads a
		// carried change as earlier in the pipeline than every reported one, so a carried change after
		// a reported one is outside the contract (accountant#206).
		again := false
		for i, a := range ops {
			report := false
			op := a.op
			op.ID = "o" + itoa(i)
			if a.l.last == nil || !sameOp(a.l.last, &op) || slices.Contains(st.Rereport, a.l.spec.ID) {
				again = !s.Raw
				if s.Raw {
					report = true
				}
			}
			if again || report {
				r.Add(op)
				cp := op
				a.l.last = &cp
			}
			want[a.l.spec.ID] = true
		}
		r.EndRequest(Thread{ID: "main"}, fbody, fbp, facts)
		{
			var fk []string
			for _, it := range work {
				fk = append(fk, it.key+":"+itoa(it.size))
			}
			trace = append(trace, fmt.Sprintf("req %d fwd %v applied %v", ri, fk, func() (o []string) {
				for _, a := range ops {
					o = append(o, fmt.Sprintf("%s{at %d %d>%d sp %v}", a.l.spec.ID, a.op.At.Index, a.op.SizeBefore.Bytes, a.op.SizeAfter.Bytes, a.op.MessageSplice))
				}
				return
			}()))
		}
		total := fbody.cumBytes(len(work) - 1)
		cum := fbody.cumBytes(fi)
		u := Usage{Input: total - cum, CacheWrite: cum, CacheWrite1h: cum}
		if st.Hot && prevBP >= 0 {
			// the provider reads the previous entry when the body is the same up to the previous breakpoint
			same := prevBP < len(work)
			for j := 0; same && j <= prevBP; j++ {
				same = j < len(prevWork) && work[j] == prevWork[j]
			}
			if same {
				rd := fbody.cumBytes(prevBP)
				u = Usage{Input: total - max(cum, rd), CacheRead: rd, CacheWrite: max(0, cum-rd), CacheWrite1h: max(0, cum-rd)}
			}
		}
		prevWork, prevBP = slices.Clone(work), fi
		res := r.Compute(u)
		got := activeIDs(ts)
		var wantIDs []string
		for id := range want {
			wantIDs = append(wantIDs, id)
		}
		sort.Strings(got)
		sort.Strings(wantIDs)
		dir := "same"
		if !slices.Equal(got, wantIDs) {
			extra, missing := false, false
			for _, id := range got {
				extra = extra || !want[id]
			}
			for _, id := range wantIDs {
				missing = missing || !slices.Contains(got, id)
			}
			dir = map[[2]bool]string{{true, false}: "extra", {false, true}: "missing", {true, true}: "both"}[[2]bool{extra, missing}]
		}
		under := false
		atInsert := false
		for _, k := range autoRelabel {
			under = under || removed[k]
			for _, o := range s.info().by {
				atInsert = atInsert || (o.Kind == "insert" && o.Target == k)
			}
		}
		for _, x := range s.info().stopped {
			under = under || (x.Kind != "insert" && x.Kind != "summary" && x.Kind != "remove" && removed[x.Target])
		}
		for _, c := range res.Checks {
			if c.Check == CheckSum || c.Check == CheckConservation {
				return &propFailure{Req: ri, Prop: string(c.Check), Detail: c.Detail, Section: string(c.Section), Dir: dir, UnderSummary: under, AutoStopped: autoStopped, AutoAtInsert: atInsert, Trace: trace}
			}
		}
		if dir != "same" {
			return &propFailure{Req: ri, Prop: "active", Dir: dir, UnderSummary: under, AutoStopped: autoStopped, Detail: fmt.Sprintf("active %v, applied %v", got, wantIDs), Trace: trace}
		}
	}
	return nil
}

// ---- the generator

func genScript(rng *rand.Rand, removals, hot bool) propScript {
	nInit := 2 + rng.Intn(5)
	s := propScript{}
	nclient := nInit
	for i := 0; i < nInit; i++ {
		s.Init = append(s.Init, 300+rng.Intn(4000))
	}
	nreq := 2 + rng.Intn(5)
	var keys []string // the keys a change can target
	for i := 0; i < nInit; i++ {
		keys = append(keys, "m"+itoa(i))
	}
	var ids []string
	var openRelabel string
	next := 0
	newID := func(p string) string { next++; return p + itoa(next) }
	ops := []string{"A", "B", "C"}
	for ri := 0; ri < nreq; ri++ {
		var st propStep
		if ri > 0 {
			for n := rng.Intn(3); n > 0; n-- {
				st.Append = append(st.Append, 300+rng.Intn(3000))
				keys = append(keys, "m"+itoa(nclient))
				nclient++
			}
			if rng.Intn(4) == 0 {
				st.Stop = append(st.Stop, pick(rng, ids))
			}
			for _, id := range ids {
				if rng.Intn(5) == 0 {
					st.Rereport = append(st.Rereport, id)
				}
			}
		}
		// the 1-hour relabel follows the client's mark
		mark := "m" + itoa(nclient-1)
		if mark != openRelabel && rng.Intn(3) != 0 {
			if openRelabel != "" {
				st.Stop = append(st.Stop, "rl-"+openRelabel)
			}
			id := "rl-" + mark
			st.Add = append(st.Add, propChange{ID: id, Kind: "relabel", Op: "headttl", Target: mark})
			ids = append(ids, id)
			openRelabel = mark
		}
		st.Hot = hot && ri > 0 && rng.Intn(5) != 0
		for n := rng.Intn(3); n > 0; n-- {
			c := propChange{ID: newID("c"), Op: ops[rng.Intn(3)]}
			switch rng.Intn(10) {
			case 0, 1, 2, 3, 4:
				c.Kind, c.Target, c.Frac = "shrink", pick(rng, keys), 30+(next*7)%60 // distinct for each change: equal sizes are a known limit of the size test
				if rng.Intn(4) == 0 && len(st.Add) > 0 && st.Add[len(st.Add)-1].Kind == "shrink" {
					c.Target, c.Op = st.Add[len(st.Add)-1].Target, st.Add[len(st.Add)-1].Op // 2 changes by one operator on one message
				}
			case 5, 6:
				c.Kind, c.Target, c.N, c.Size = "insert", pick(rng, keys), 1+rng.Intn(3), 200+rng.Intn(800)
				for j := 0; j < c.N; j++ {
					keys = append(keys, "i"+c.ID+"."+itoa(j))
				}
			case 7, 8:
				c.Kind, c.Target, c.N, c.Size = "summary", pick(rng, keys), 1+rng.Intn(3), 100+rng.Intn(100)
			default:
				if !removals {
					c.Kind, c.Target, c.Frac = "shrink", pick(rng, keys), 30+(next*7)%60
					break
				}
				c.Kind, c.Target, c.N = "remove", pick(rng, keys), 1+rng.Intn(2)
			}
			st.Add = append(st.Add, c)
			ids = append(ids, c.ID)
		}
		s.Steps = append(s.Steps, st)
	}
	return s
}

func pick(rng *rand.Rand, xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	return xs[rng.Intn(len(xs))]
}

// ---- the shrinker

// shrink removes parts of the script while the same property stays violated.
func (s propScript) shrink(sig string) propScript {
	same := func(c propScript) bool { f := c.play(); return f != nil && f.sig() == sig }
	for changed := true; changed; {
		changed = false
		try := func(c propScript) {
			if same(c) {
				s, changed = c, true
			}
		}
		cp := func() propScript {
			c := propScript{Init: slices.Clone(s.Init), Raw: s.Raw, FP: s.FP, FPSplice: s.FPSplice, Dup: s.Dup, Mixed: s.Mixed, DupIns: s.DupIns, DupOut: s.DupOut}
			for _, st := range s.Steps {
				c.Steps = append(c.Steps, propStep{Append: slices.Clone(st.Append), Stop: slices.Clone(st.Stop),
					Add: slices.Clone(st.Add), Rereport: slices.Clone(st.Rereport), Hot: st.Hot})
			}
			return c
		}
		for i := len(s.Steps) - 1; i >= 0; i-- { // drop a request
			c := cp()
			c.Steps = slices.Delete(c.Steps, i, i+1)
			try(c)
		}
		for i := range s.Steps {
			for j := len(s.Steps[i].Add) - 1; j >= 0; j-- {
				c := cp()
				c.Steps[i].Add = slices.Delete(c.Steps[i].Add, j, j+1)
				try(c)
			}
			for j := len(s.Steps[i].Stop) - 1; j >= 0; j-- {
				c := cp()
				c.Steps[i].Stop = slices.Delete(c.Steps[i].Stop, j, j+1)
				try(c)
			}
			for j := len(s.Steps[i].Rereport) - 1; j >= 0; j-- {
				c := cp()
				c.Steps[i].Rereport = slices.Delete(c.Steps[i].Rereport, j, j+1)
				try(c)
			}
			for j := len(s.Steps[i].Append) - 1; j >= 0; j-- {
				c := cp()
				c.Steps[i].Append = slices.Delete(c.Steps[i].Append, j, j+1)
				try(c)
			}
		}
	}
	return s
}

// ---- the test

func propEnvInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

// propKind lists the kinds of change in a script, and the kinds that the host stops.
func (s propScript) kinds() (all, stopped map[string]bool) {
	all, stopped = map[string]bool{}, map[string]bool{}
	kind := map[string]string{}
	for _, st := range s.Steps {
		for _, c := range st.Add {
			kind[c.ID] = c.Kind
			all[c.Kind] = true
		}
	}
	for _, st := range s.Steps {
		for _, id := range st.Stop {
			if k, ok := kind[id]; ok {
				stopped[k] = true
			}
		}
	}
	return
}

func (s propScript) hasSplice() bool {
	all, _ := s.kinds()
	return all["insert"] || all["summary"] || all["remove"]
}

// propShape is a failure shape that an issue explains. A failing script is skipped as known only when
// it has the structural precondition of the issue (Match) and its failure has the property and the
// direction of the issue's Repro. Repro is the smallest script of the shape: it runs as a named case that
// skips while the shape still fails.
type propShape struct {
	Name  string
	Issue string
	Match func(s propScript, f *propFailure) bool
	// AnyDir lets the shape show any direction (#149, #203, #204 only): a stale or wrongly ended splice shifts the positions of other changes, so
	// they end or stay by mistake too.
	AnyDir bool
	Repro  propScript
}

// propInfo is what a Match reads from a script: the changes by ID, and the changes the host stops.
type propInfo struct {
	by      map[string]propChange
	stopped []propChange
	rereps  bool
}

func (s propScript) info() propInfo {
	in := propInfo{by: map[string]propChange{}}
	for _, st := range s.Steps {
		for _, c := range st.Add {
			in.by[c.ID] = c
		}
		in.rereps = in.rereps || len(st.Rereport) > 0
	}
	for _, st := range s.Steps {
		for _, id := range st.Stop {
			if c, ok := in.by[id]; ok {
				in.stopped = append(in.stopped, c)
			}
		}
	}
	return in
}

// splicePlaces replays the keys of the items of the script and says, for each insertion and removal, where a later
// splice may start to take its place: for an insertion its anchor and the items it inserted, for a removal the
// item that follows its range. The stops of the script are not replayed.
func (s propScript) splicePlaces() map[string][]string {
	var keys []string
	for i := range s.Init {
		keys = append(keys, "m"+itoa(i))
	}
	n := len(keys) // the client's messages so far: an appended message is named by this number
	out := map[string][]string{}
	for _, st := range s.Steps {
		for range st.Append {
			keys = append(keys, "m"+itoa(n))
			n++
		}
		for _, c := range st.Add {
			i := slices.Index(keys, c.Target)
			if c.Kind == "insert" {
				ins := []string{c.Target}
				var add []string
				for j := 0; j < c.N; j++ {
					k := "i" + c.ID + "." + itoa(j)
					ins, add = append(ins, k), append(add, k)
				}
				out[c.ID] = ins
				if i >= 0 {
					keys = slices.Insert(keys, i, add...)
				}
				continue
			}
			if i < 0 || i+c.N > len(keys) || (c.Kind != "summary" && c.Kind != "remove") {
				continue
			}
			if c.Kind == "remove" {
				if i+c.N < len(keys) {
					out[c.ID] = []string{keys[i+c.N]}
				} else {
					out[c.ID] = []string{"m" + itoa(n)} // at the tail: the next message that the client appends
				}
			}
			var add []string
			if c.Kind == "summary" {
				add = []string{"s" + c.ID}
			}
			keys = slices.Replace(keys, i, i+c.N, add...)
		}
	}
	return out
}

// propNum is the number in a change ID such as "c12".
func propNum(id string) int {
	n := 0
	for _, r := range id {
		if r >= '0' && r <= '9' {
			n = n*10 + int(r-'0')
		}
	}
	return n
}

func propSplice(c propChange) bool {
	return c.Kind == "insert" || c.Kind == "summary" || c.Kind == "remove"
}

// clientIndex is the index of a client key "m<i>", or -1 for an inserted key.
func clientIndex(key string) int {
	if n, err := strconv.Atoi(strings.TrimPrefix(key, "m")); err == nil && strings.HasPrefix(key, "m") {
		return n
	}
	return -1
}

var propShapes = []propShape{
	{
		// No splice in the script, and the host stops a change (the script says so) whose item has 2 other
		// in-place changes. A re-report or a stop by the simulator does not count.
		Name: "a stale change stays when a chain guard sees a partner that did not use its output", Issue: "accountant#199",
		Match: func(s propScript, _ *propFailure) bool {
			if s.hasSplice() {
				return false
			}
			in := s.info()
			for _, x := range in.stopped {
				n := 0
				for _, o := range in.by {
					if o.ID != x.ID && o.Target == x.Target {
						n++
					}
				}
				if n >= 2 {
					return true
				}
			}
			return false
		},
		Repro: propScript{Init: []int{1372, 2988, 1354}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}, {ID: "c3", Kind: "shrink", Op: "A", Target: "m2", Frac: 51}}},
			{Add: []propChange{{ID: "c4", Kind: "shrink", Op: "B", Target: "m2", Frac: 58}}},
			{Stop: []string{"rl-m2"}},
		}},
	},
	{
		// The host stops an in-place change on an item that an insertion added, or on the item at the
		// insertion's slot (the anchor).
		Name: "no rule ends a stopped change at a pure insertion", Issue: "accountant#198",
		Match: func(s propScript, f *propFailure) bool {
			if f != nil && f.AutoAtInsert {
				return true
			}
			in := s.info()
			for _, x := range in.stopped {
				if x.Kind != "shrink" && x.Kind != "relabel" {
					continue
				}
				for _, o := range in.by {
					if o.Kind == "insert" && (o.Target == x.Target || strings.HasPrefix(x.Target, "i"+o.ID+".")) {
						return true
					}
				}
			}
			return false
		},
		Repro: propScript{Init: []int{2422, 1853}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "C", Target: "m1", N: 3, Size: 525}, {ID: "c2", Kind: "shrink", Op: "B", Target: "ic1.1", Frac: 44}}},
			{Stop: []string{"c2"}},
		}},
	},
	{
		// The stopped change is the splice itself.
		Name: "no rule ends a stopped pure insertion, summary or removal", Issue: "accountant#203", AnyDir: true,
		Match: func(s propScript, f *propFailure) bool {
			for _, x := range s.info().stopped {
				if propSplice(x) {
					return true
				}
			}
			return f.AutoStopped
		},
		Repro: propScript{Init: []int{3287, 1968}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "summary", Op: "A", Target: "m0", N: 2, Size: 150}}},
			{Stop: []string{"c1"}},
		}},
	},
	{
		// A summary or a removal that starts at the anchor of an insertion or a removal, or at an item the insertion added.
		Name: "a summary right after a pure insertion ends the insertion", Issue: "accountant#204", AnyDir: true,
		Match: func(s propScript, _ *propFailure) bool {
			if s.FPSplice {
				return false // step 2 fixes this shape: a failure in that mode is new
			}
			in := s.info()
			starts := s.splicePlaces()
			for _, a := range in.by {
				for _, b := range in.by {
					if (a.Kind == "insert" || a.Kind == "remove") && (b.Kind == "summary" || b.Kind == "remove") && a.ID != b.ID &&
						slices.Contains(starts[a.ID], b.Target) {
						return true
					}
				}
			}
			return false
		},
		Repro: propScript{Init: []int{4276, 2750, 1369}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "B", Target: "m2", N: 3, Size: 922}}},
			{Add: []propChange{{ID: "c2", Kind: "summary", Op: "C", Target: "m2", N: 1, Size: 158}}},
		}},
	},
	{
		// Only by hand: the generator reports every later change again. Fixed by the fingerprint rule
		// (Option B, step 1): a hash search of the whole section does not depend on the mapped position,
		// so the wrong order no longer matters for the end rules. Open only for a host that sends no
		// hashes (TestEndRulesKnownShapesFingerprints).
		Name: "a change reported again while a later change of the pipeline is carried", Issue: "accountant#206",
		Match: func(propScript, *propFailure) bool { return false }, // the generator never builds it: see propScript.Raw
		Repro: propScript{Raw: true, Init: []int{1000, 1000, 1000, 1000, 1000}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "shrink", Op: "A", Target: "m3", Frac: 50}}},
			{Add: []propChange{{ID: "c2", Kind: "insert", Op: "B", Target: "m0", N: 1, Size: 500}}},
			{Rereport: []string{"c1"}},
			{},
		}},
	},
	{
		// A shrink on an item that a pure insertion added, and nothing is stopped. The engine ends the
		// shrink: direction "missing", the direction of the Repro. Fixed by the fingerprint rule (Option
		// B, step 1): the hash rule decides this change directly, instead of the ambiguous size match at
		// the inserted slot. Open only for a host that sends no hashes (TestEndRulesKnownShapesFingerprints).
		Name: "a change on an inserted item ends although the host still applies it", Issue: "accountant#207",
		Match: func(s propScript, _ *propFailure) bool {
			in := s.info()
			if len(in.stopped) > 0 {
				return false
			}
			for _, x := range in.by {
				for _, o := range in.by {
					if x.Kind == "shrink" && o.Kind == "insert" && strings.HasPrefix(x.Target, "i"+o.ID+".") {
						return true
					}
				}
			}
			return false
		},
		Repro: propScript{Init: []int{1000, 1000}, Steps: []propStep{
			{Append: []int{770}, Add: []propChange{{ID: "c5", Kind: "insert", Op: "B", Target: "m2", N: 1, Size: 770}}},
			{Add: []propChange{{ID: "c6", Kind: "shrink", Op: "C", Target: "ic5.0", Frac: 72}}},
			{},
		}},
	},
	{
		// The host stops an in-place change whose item a summary removed (the simulator tells).
		Name: "a stopped change inside a summarized range stays", Issue: "accountant#205",
		Match: func(s propScript, f *propFailure) bool { return f.UnderSummary },
		Repro: propScript{Init: []int{1480, 2001, 4295}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}}},
			{Append: []int{2402, 3110}, Stop: []string{"rl-m2"}, Add: []propChange{
				{ID: "rl-m4", Kind: "relabel", Op: "headttl", Target: "m4"},
				{ID: "c5", Kind: "summary", Op: "A", Target: "m2", N: 3, Size: 191}}},
		}},
	},
	{
		// Only with the splice fingerprints on: an insertion that a later removal removes whole leaves no trace.
		// Accepted (Option B, accountant#220): the forwarded body is the same whether the host applies both
		// changes or stops both, so no hash rule can tell them apart. The sum and conservation checks stay
		// correct either way, because the two claims cancel. Only the active list is too long, until the next
		// change to either item breaks the tie. This is not a bug to fix; it is documented in docs/design.md.
		Name: "an insertion that a later removal removes whole stays when the host stops both", Issue: "accountant#220", AnyDir: true,
		Match: func(s propScript, _ *propFailure) bool {
			if !s.FPSplice {
				return false
			}
			for _, a := range s.info().by {
				for _, x := range s.info().by {
					if a.Kind == "insert" && x.Kind == "remove" && strings.HasPrefix(x.Target, "i"+a.ID+".") {
						return true
					}
				}
			}
			return false
		},
		Repro: propScript{FP: true, FPSplice: true, Init: []int{4215, 1243, 2667, 333, 3640}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "B", Target: "m2", N: 2, Size: 587}, {ID: "c2", Kind: "remove", Op: "B", Target: "ic1.0", N: 2}}},
			{Stop: []string{"c1"}},
		}},
	},
}

var (
	propReproKindsOnce sync.Once
	propReproKinds     map[string]string
)

// propIssue returns the issues that explain a failing script, or "". The script must have the
// precondition of each issue. The failure must have the property of the issue's Repro, and its direction
// must be one the issues show together: "extra" and "missing" together make "both".
func propIssue(s propScript, f *propFailure) string {
	propReproKindsOnce.Do(func() {
		propReproKinds = map[string]string{}
		for _, k := range propShapes {
			if r := k.Repro.play(); r != nil {
				propReproKinds[k.Issue] = r.kind()
			}
		}
	})
	var issues []string
	dirs := map[string]bool{}
	for _, k := range propShapes {
		if s.FPSplice && propFixedByFPSplice[k.Issue] {
			continue // step 2 fixes this shape: a failure in that mode is new, and no known name may hide it
		}
		if !k.Match(s, f) {
			continue
		}
		rk := propReproKinds[k.Issue]
		if !k.AnyDir && !strings.HasPrefix(rk, f.Prop+"/") {
			continue
		}
		issues = append(issues, k.Issue)
		if k.AnyDir {
			dirs["extra"], dirs["missing"], dirs["both"], dirs["same"] = true, true, true, true
		}
		dirs[rk[strings.Index(rk, "/")+1:]] = true
	}
	if dirs["extra"] && dirs["missing"] {
		dirs["both"] = true
	}
	if len(issues) == 0 || !dirs[f.Dir] {
		return ""
	}
	return strings.Join(issues, "+")
}

// The named cases: each runs the smallest script of a shape. A case skips while the shape still fails,
// and says so when the shape is fixed, so the entry can go.
func TestEndRulesKnownShapes(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	for _, k := range propShapes {
		t.Run(strings.ReplaceAll(k.Issue, " ", "_")+"/"+strings.ReplaceAll(k.Name, " ", "_"), func(t *testing.T) {
			f := k.Repro.play()
			if f == nil {
				t.Logf("%s: fixed. Delete this entry from propShapes.", k.Issue)
				return
			}
			t.Skipf("%s: %s at request %d: %s", k.Issue, f.Prop, f.Req, f.Detail)
		})
	}
}

// propFixedByFPSplice are the shapes that step 2 fixes: their Repro must pass with the splice fingerprints on.
var propFixedByFPSplice = map[string]bool{"accountant#203": true, "accountant#204": true, "accountant#205": true}

// With fingerprints on, a shape that sits on in-place changes must not fail. The table says, for each shape,
// whether its Repro fails by default, with in-place fingerprints (FP) and with splice fingerprints too (FP and
// FPSplice). A shape that step 2 fixes must pass in the last mode and no shape may fail there that passes by default.
func TestEndRulesKnownShapesFingerprints(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	fixed := map[string]bool{"accountant#198": true, "accountant#206": true, "accountant#207": true}
	for _, k := range propShapes {
		r, rs := k.Repro, k.Repro
		r.FP = true
		rs.FP, rs.FPSplice = true, true
		base, f, fs := k.Repro.play(), r.play(), rs.play()
		t.Logf("%s: default fails=%v, FP fails=%v, FP+splices fails=%v", k.Issue, base != nil, f != nil, fs != nil)
		if f != nil && base == nil {
			t.Errorf("%s: passes by default and fails with fingerprints: %s", k.Issue, f.Detail)
		}
		if fixed[k.Issue] && f != nil {
			t.Errorf("%s: fingerprints must fix this shape, and it fails: %s", k.Issue, f.Detail)
		}
		if fs != nil && base == nil {
			t.Errorf("%s: passes by default and fails with splice fingerprints: %s", k.Issue, fs.Detail)
		}
		if fs != nil && propFixedByFPSplice[k.Issue] {
			t.Errorf("%s: must pass with splice fingerprints: %s", k.Issue, fs.Detail)
		}
	}
}

func TestEndRulesProperty(t *testing.T) { runEndRulesProperty(t, false, false) }

// The same scripts, with the fingerprint of every in-place change sent (accountant#200, Option B).
func TestEndRulesPropertyFingerprints(t *testing.T) { runEndRulesProperty(t, true, false) }

// The same scripts, with the fingerprint of every splice sent too (accountant#200, Option B, step 2).
func TestEndRulesPropertySpliceFingerprints(t *testing.T) { runEndRulesProperty(t, true, true) }

func runEndRulesProperty(t *testing.T, fp, splice bool) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	n := propEnvInt("ACCT_PROPTEST_N", 2000)
	first := propEnvInt("ACCT_PROPTEST_SEED", 1)
	verbose := os.Getenv("ACCT_PROPTEST_VERBOSE") != ""
	hot := os.Getenv("ACCT_PROPTEST_HOT") != ""
	noSkip := os.Getenv("ACCT_PROPTEST_NOSKIP") != ""     // list the known shapes too
	removals := os.Getenv("ACCT_PROPTEST_REMOVALS") != "" // pure removals fail by accountant#149 on replay
	dup := os.Getenv("ACCT_PROPTEST_DUP") != ""           // an inserted or summary item reuses a client message's text
	mixedOn := os.Getenv("ACCT_PROPTEST_MIXED") != ""     // every third splice carries no lists
	dupIns := os.Getenv("ACCT_PROPTEST_DUPINS") != ""     // two splices insert the same text
	dupOut := os.Getenv("ACCT_PROPTEST_DUPOUT") != ""     // a splice's output equals an in-place change's output
	regress, regressed := 0, propScript{}
	shapes := map[string]int{}
	var firstOfShape = map[string]propScript{}
	known := map[string]int{}
	for seed := first; seed < first+n; seed++ {
		s := genScript(rand.New(rand.NewSource(int64(seed))), removals, hot)
		s.FP, s.FPSplice, s.Dup, s.Mixed, s.DupIns, s.DupOut = fp, splice, dup, mixedOn, dupIns, dupOut
		f := s.play()
		if f == nil {
			continue
		}
		small := s.shrink(f.sig())
		sf := small.play()
		if iss := propIssue(small, sf); iss != "" && !noSkip {
			known[iss]++
			if verbose {
				known[iss+" | "+sf.Prop+" "+small.shape()]++
			}
			continue
		}
		if splice { // the lists must never make a passing sequence fail
			if c := s; func() bool { c.FPSplice = false; return c.play() == nil }() {
				regress++
				if regress == 1 {
					regressed = small
				}
			}
		}
		key := sf.sig() + " " + small.shape()
		if shapes[key]++; shapes[key] == 1 {
			firstOfShape[key] = small
			if verbose {
				t.Logf("seed %d: %s at req %d: %s\n%s", seed, sf.Prop, sf.Req, sf.Detail, small)
			}
		}
	}
	for iss, c := range known {
		t.Logf("known failure %s: %d sequences skipped", iss, c)
	}
	if regress > 0 {
		t.Errorf("%d sequences fail with the splice fingerprints and pass without them. The first, shrunk:\n%s", regress, regressed)
	}
	if len(shapes) > 0 {
		var keys []string
		for k := range shapes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			small := firstOfShape[k]
			f := small.play()
			t.Errorf("%d sequences: %s dir=%s [%s] at req %d: %s\n%s%s", shapes[k], f.Prop, f.Dir, small.shape(), f.Req, f.Detail, small, strings.Join(f.Trace, "\n")+"\n")
		}
	}
}
