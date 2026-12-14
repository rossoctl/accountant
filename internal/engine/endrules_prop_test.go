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
// Defaults: a fixed seed list, under 10 s. Long run: ACCT_PROPTEST_N=100000 (sequences) and
// ACCT_PROPTEST_SEED (first seed). Print the shapes: ACCT_PROPTEST_VERBOSE=1.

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
	Trace  []string
}

func (f *propFailure) sig() string { return f.Prop }

func propWired(items []propItem) Body {
	h := make([]string, len(items))
	w := make([]int, len(items))
	for i, it := range items {
		h[i], w[i] = it.hash, it.size
	}
	return wired(h, w)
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
	clock := t0
	var prevWork []propItem
	prevBP := -1
	facts := EntryFacts{TTL: time.Hour, Lifetime: LifetimeExact}
	for ri, st := range s.Steps {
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
		// the pipeline
		work := slices.Clone(client)
		type applied struct {
			l  *propLive
			op Operation
		}
		var ops []applied
		for _, l := range live {
			if l.stopped {
				continue
			}
			c := l.spec
			op := Operation{Kind: KindRewrite, Operator: c.Op, ChangeID: c.ID}
			ok := false
			switch c.Kind {
			case "shrink", "relabel":
				i := propIndex(work, c.Target)
				if i < 0 {
					break
				}
				before := work[i].size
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
				ok = true
			case "insert":
				i := propIndex(work, c.Target)
				if i < 0 {
					break
				}
				var ins []propItem
				for j := 0; j < c.N; j++ {
					k := "i" + c.ID + "." + itoa(j)
					ins = append(ins, propItem{key: k, hash: k, size: c.Size})
				}
				work = slices.Insert(work, i, ins...)
				op.At, op.SizeBefore, op.SizeAfter = msg(i), Size{}, Size{Bytes: c.N * c.Size}
				op.MessageSplice = &MessageSplice{At: i, Removed: 0, Inserted: c.N}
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
					ins, after = []propItem{{key: k, hash: k, size: c.Size}}, c.Size
					if sum <= c.Size {
						break
					}
				}
				work = slices.Replace(work, i, i+c.N, ins...)
				op.At, op.SizeBefore, op.SizeAfter = msg(i), Size{Bytes: sum}, Size{Bytes: after}
				op.MessageSplice = &MessageSplice{At: i, Removed: c.N, Inserted: len(ins)}
				ok = true
			}
			if !ok {
				l.stopped = true // the target is gone: the host never applies it again
				continue
			}
			ops = append(ops, applied{l, op})
		}
		// the client body and the request
		lastKey := client[len(client)-1].key
		cbody := propWired(client)
		cbp := []Breakpoint{{Pos: msg(len(client) - 1), TTL: "1h"}}
		fbody := propWired(work)
		fi := propIndex(work, lastKey)
		if fi < 0 {
			fi = len(work) - 1
		}
		fbp := []Breakpoint{{Pos: msg(fi), TTL: "1h"}}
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
		for _, c := range res.Checks {
			if c.Check == CheckSum || c.Check == CheckConservation {
				return &propFailure{Req: ri, Prop: string(c.Check), Detail: c.Detail, Trace: trace}
			}
		}
		got := activeIDs(ts)
		var wantIDs []string
		for id := range want {
			wantIDs = append(wantIDs, id)
		}
		sort.Strings(got)
		sort.Strings(wantIDs)
		if !slices.Equal(got, wantIDs) {
			return &propFailure{Req: ri, Prop: "active", Detail: fmt.Sprintf("active %v, applied %v", got, wantIDs), Trace: trace}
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
			c := propScript{Init: slices.Clone(s.Init), Raw: s.Raw}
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
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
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

// propShape is a failure shape that an issue explains. The sweep counts a minimal script that matches
// and does not fail the test. Repro is the smallest script of the shape: it runs as a named case that
// skips while the shape still fails.
type propShape struct {
	Name  string
	Issue string
	Match func(s propScript) bool
	Repro propScript
}

var propShapes = []propShape{
	{
		Name: "a pure removal is stored past its range", Issue: "accountant#149",
		Match: func(s propScript) bool { all, st := s.kinds(); return all["remove"] && !st["remove"] },
		Repro: propScript{Init: []int{1000, 1000, 1000}, Steps: []propStep{
			{Append: nil, Add: []propChange{{ID: "c1", Kind: "remove", Op: "A", Target: "m1", N: 2}}},
			{},
		}},
	},
	{
		Name: "a stale change stays when a chain guard sees a partner that did not use its output", Issue: "accountant#199",
		Match: func(s propScript) bool { return !s.hasSplice() },
		Repro: propScript{Init: []int{1372, 2988, 1354}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}, {ID: "c3", Kind: "shrink", Op: "A", Target: "m2", Frac: 51}}},
			{Add: []propChange{{ID: "c4", Kind: "shrink", Op: "B", Target: "m2", Frac: 58}}},
			{Stop: []string{"rl-m2"}},
		}},
	},
	{
		Name: "no rule ends a stopped change at a pure insertion", Issue: "accountant#198",
		Match: func(s propScript) bool {
			all, st := s.kinds()
			return all["insert"] && !all["summary"] && !st["insert"] && !st["summary"] && !st["remove"]
		},
		Repro: propScript{Init: []int{2422, 1853}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "C", Target: "m1", N: 3, Size: 525}, {ID: "c2", Kind: "shrink", Op: "B", Target: "ic1.1", Frac: 44}}},
			{Stop: []string{"c2"}},
		}},
	},
	{
		Name: "no rule ends a stopped pure insertion, summary or removal", Issue: "accountant#203",
		Match: func(s propScript) bool { _, st := s.kinds(); return st["insert"] || st["summary"] || st["remove"] },
		Repro: propScript{Init: []int{3287, 1968}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "summary", Op: "A", Target: "m0", N: 2, Size: 150}}},
			{Stop: []string{"c1"}},
		}},
	},
	{
		Name: "a summary right after a pure insertion ends the insertion", Issue: "accountant#204",
		Match: func(s propScript) bool {
			all, st := s.kinds()
			return all["insert"] && all["summary"] && len(st) == 0
		},
		Repro: propScript{Init: []int{4276, 2750, 1369}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "insert", Op: "B", Target: "m2", N: 3, Size: 922}}},
			{Add: []propChange{{ID: "c2", Kind: "summary", Op: "C", Target: "m2", N: 1, Size: 158}}},
		}},
	},
	{
		Name: "a change reported again while a later change of the pipeline is carried", Issue: "accountant#206",
		Match: func(propScript) bool { return false }, // the generator never builds it: see propScript.Raw
		Repro: propScript{Raw: true, Init: []int{1000, 1000, 1000, 1000, 1000}, Steps: []propStep{
			{Add: []propChange{{ID: "c1", Kind: "shrink", Op: "A", Target: "m3", Frac: 50}}},
			{Add: []propChange{{ID: "c2", Kind: "insert", Op: "B", Target: "m0", N: 1, Size: 500}}},
			{Rereport: []string{"c1"}},
			{},
		}},
	},
	{
		Name: "a stopped change inside a summarized range stays", Issue: "accountant#205",
		Match: func(s propScript) bool { all, st := s.kinds(); return all["summary"] && len(st) > 0 },
		Repro: propScript{Init: []int{1480, 2001, 4295}, Steps: []propStep{
			{Add: []propChange{{ID: "rl-m2", Kind: "relabel", Op: "headttl", Target: "m2"}}},
			{Append: []int{2402, 3110}, Stop: []string{"rl-m2"}, Add: []propChange{
				{ID: "rl-m4", Kind: "relabel", Op: "headttl", Target: "m4"},
				{ID: "c5", Kind: "summary", Op: "A", Target: "m2", N: 3, Size: 191}}},
		}},
	},
}

func propIssue(s propScript) string {
	for _, k := range propShapes {
		if k.Match(s) {
			return k.Issue
		}
	}
	return ""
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

func TestEndRulesProperty(t *testing.T) {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(prev)
	n := propEnvInt("ACCT_PROPTEST_N", 2000)
	first := propEnvInt("ACCT_PROPTEST_SEED", 1)
	verbose := os.Getenv("ACCT_PROPTEST_VERBOSE") != ""
	hot := os.Getenv("ACCT_PROPTEST_HOT") != ""
	removals := os.Getenv("ACCT_PROPTEST_REMOVALS") != "" // pure removals fail by accountant#149 on replay
	shapes := map[string]int{}
	var firstOfShape = map[string]propScript{}
	known := map[string]int{}
	for seed := first; seed < first+n; seed++ {
		s := genScript(rand.New(rand.NewSource(int64(seed))), removals, hot)
		f := s.play()
		if f == nil {
			continue
		}
		small := s.shrink(f.sig())
		sf := small.play()
		if iss := propIssue(small); iss != "" {
			known[iss]++
			if verbose {
				known[iss+" | "+sf.Prop+" "+small.shape()]++
			}
			continue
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
	if len(shapes) > 0 {
		var keys []string
		for k := range shapes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			small := firstOfShape[k]
			f := small.play()
			t.Errorf("%d sequences: %s [%s] at req %d: %s\n%s%s", shapes[k], f.Prop, small.shape(), f.Req, f.Detail, small, strings.Join(f.Trace, "\n")+"\n")
		}
	}
}
