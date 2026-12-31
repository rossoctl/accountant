package engine

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// snapshotVersion is the format of [Trackers.Snapshot]. Restore refuses any other value.
const snapshotVersion = 1

// wireSnapshot is the saved form of a set of Trackers. It holds no content (R2): no message text.
// It holds hashes, sizes, positions, and the IDs and names the state needs (session and thread keys,
// operator names, ChangeIDs, model names, setting values, times and TTL strings).
type wireSnapshot struct {
	Version int           `json:"version"`
	Threads *[]wireThread `json:"threads"`
}

type wireThread struct {
	Key       string      `json:"key"`
	Created   time.Time   `json:"created"`
	Active    []Operation `json:"active,omitempty"`
	PrevPrint *wirePrint  `json:"prevPrint,omitempty"`
	Cache     CacheState  `json:"cache"`
	Version   uint64      `json:"stateVersion"`
	// Requests and FirstApplied are absent in a snapshot made before they existed. Restore then
	// gives 0 and nil, and each active change ages from the Restore (snapshotVersion stays 1).
	Requests     uint64            `json:"requests,omitempty"`
	FirstApplied map[string]uint64 `json:"firstApplied,omitempty"`
	// BaselineCut is where the baseline compacted (R58). Absent in a snapshot made before it existed.
	BaselineCut *wireCut `json:"baselineCut,omitempty"`
}

// wireCut is a baselineCut with its 64-bit hash as a decimal string. BreakUsed and Fired are pointers,
// and never omitted by Snapshot, so a value this version wrote is always present. A snapshot made before
// one of them existed (accountant#250, v3) leaves it absent, and Restore then takes it as true: the cut's
// one real break may already have happened before the upgrade (before this PR, an in-cut break was
// counted, not InBaseline), so denying the free break is the only direction that can only lower a saving
// (R45).
type wireCut struct {
	At        int    `json:"at"`
	Hash      string `json:"hash"`
	BreakUsed *bool  `json:"breakUsed"`
	Fired     *bool  `json:"fired"`
}

// wireBody is a Body whose 64-bit hashes are decimal strings, so a JavaScript reader does not round
// them.
type wireBody struct {
	Start [3]int    `json:"start"`
	Pos   []wirePos `json:"pos"`
}

type wirePos struct {
	Hash   string `json:"hash"`
	Bytes  int32  `json:"bytes"`
	Media  int32  `json:"media,omitempty"`
	Opaque int32  `json:"opaque,omitempty"`
	// OpaqueCounted and OpaqueTokens are the host's counts (design D16). A restored body keeps them, so
	// a removal of a thinking block after a restart still saves its own count.
	OpaqueCounted int32 `json:"opaqueCounted,omitempty"`
	OpaqueTokens  int32 `json:"opaqueTokens,omitempty"`
	// Item is PosHash.Item as a decimal string, "" when unset.
	Item string `json:"item,omitempty"`
}

func toWireBody(b Body) wireBody {
	w := wireBody{Start: b.Start, Pos: make([]wirePos, len(b.Pos))}
	for i, p := range b.Pos {
		w.Pos[i] = wirePos{Hash: strconv.FormatUint(p.Hash, 10), Bytes: p.Bytes, Media: p.Media, Opaque: p.Opaque,
			OpaqueCounted: p.OpaqueCounted, OpaqueTokens: p.OpaqueTokens}
		if p.Item != 0 {
			w.Pos[i].Item = strconv.FormatUint(p.Item, 10)
		}
	}
	return w
}

func fromWireBody(w wireBody) (Body, error) {
	b := Body{Start: w.Start}
	if len(w.Pos) > 0 {
		b.Pos = make([]PosHash, len(w.Pos))
	}
	for i, p := range w.Pos {
		h, err := strconv.ParseUint(p.Hash, 10, 64)
		if err != nil {
			return Body{}, err
		}
		b.Pos[i] = PosHash{Hash: h, Bytes: p.Bytes, Media: p.Media, Opaque: p.Opaque, OpaqueCounted: p.OpaqueCounted, OpaqueTokens: p.OpaqueTokens}
		if p.Item != "" {
			if b.Pos[i].Item, err = strconv.ParseUint(p.Item, 10, 64); err != nil {
				return Body{}, err
			}
		}
	}
	b.buildPrefix()
	return b, nil
}

type wirePrint struct {
	Thread               string          `json:"thread,omitempty"`
	Model                string          `json:"model,omitempty"`
	ModelKey             string          `json:"modelKey,omitempty"`
	CacheScope           string          `json:"cacheScope,omitempty"`
	At                   time.Time       `json:"at"`
	Client               wireBody        `json:"client"`
	Forwarded            wireBody        `json:"forwarded"`
	ClientBreakpoints    []Breakpoint    `json:"clientBreakpoints,omitempty"`
	ForwardedBreakpoints []Breakpoint    `json:"forwardedBreakpoints,omitempty"`
	Cached               Position        `json:"cached"`
	Splices              []MessageSplice `json:"splices,omitempty"`
}

// Snapshot returns the state of every thread as JSON. It holds no content (R2): no message text. It
// holds hashes, sizes, positions, and the IDs and names the state needs (session and thread keys,
// operator names, ChangeIDs, model names, setting values, times and TTL strings). A host saves it
// before a restart and passes it to [Trackers.Restore] after. It does no I/O. The same state gives
// the same bytes. It returns an error when the state cannot be encoded, for example a request time
// outside the years 0 to 9999 (Compute prices such a request without error).
func (ts *Trackers) Snapshot() ([]byte, error) {
	return ts.SnapshotSince(time.Time{})
}

// SnapshotSince is [Trackers.Snapshot] without the threads last seen before cutoff: a thread idle
// past every cache TTL has no live provider cache left to save, and most of a long-running host's
// saved state is threads like that. A thread's age is what trim already uses: its previous
// request's At, else its Created. The threads a cutoff leaves out stay in memory; only the saved
// state leaves them out. The host chooses cutoff, because only the host knows how long its own
// keep-alive pings can keep a cache alive past a thread's last request. A zero cutoff keeps every
// thread, the same as Snapshot.
//
// The copy of each kept thread is built while the lock is held; the sort and the JSON encoding run
// after it is released, so a large snapshot no longer blocks BeginRequest for the whole encode.
func (ts *Trackers) SnapshotSince(cutoff time.Time) ([]byte, error) {
	ts.mu.Lock()
	threads := make([]wireThread, 0, len(ts.m))
	for k, t := range ts.m {
		if !cutoff.IsZero() && t.lastSeen().Before(cutoff) {
			continue
		}
		s := t.snapshot()
		wt := wireThread{Key: k, Created: t.created, Active: s.Active, Cache: s.Cache, Version: s.Version,
			Requests: s.Requests, FirstApplied: s.FirstApplied}
		if bc := s.baselineCut; bc != nil {
			used, fired := bc.BreakUsed, bc.Fired
			wt.BaselineCut = &wireCut{At: bc.At, Hash: strconv.FormatUint(bc.Hash, 10), BreakUsed: &used, Fired: &fired}
		}
		if p := s.PrevPrint; p != nil {
			wt.PrevPrint = &wirePrint{Thread: p.Thread, Model: p.Model, ModelKey: p.ModelKey, CacheScope: p.CacheScope, At: p.At, Client: toWireBody(p.Client),
				Forwarded: toWireBody(p.Forwarded), ClientBreakpoints: p.ClientBreakpoints,
				ForwardedBreakpoints: p.ForwardedBreakpoints, Cached: p.Cached, Splices: p.splices}
		}
		threads = append(threads, wt)
	}
	ts.mu.Unlock()
	slices.SortFunc(threads, func(a, b wireThread) int { return strings.Compare(a.Key, b.Key) })
	out, err := json.Marshal(wireSnapshot{Version: snapshotVersion, Threads: &threads})
	if err != nil {
		return nil, fmt.Errorf("accountant: snapshot: %w", err)
	}
	return out, nil
}

// Restore replaces the state of every thread with the one in data, made by [Trackers.Snapshot]. On
// an error it changes nothing. It refuses a snapshot with no threads field, an empty thread key, a
// key twice, or a change recorded after the thread's next request (a firstApplied value above
// requests + 1). An EndRequest that runs during Restore can be lost: stop the traffic first. The count
// of [Trackers.Trimmed] is not part of the snapshot.
func (ts *Trackers) Restore(data []byte) error {
	var w wireSnapshot
	if err := json.Unmarshal(data, &w); err != nil {
		return fmt.Errorf("accountant: restore: %w", err)
	}
	if w.Version != snapshotVersion {
		return fmt.Errorf("accountant: restore: snapshot version %d, want %d", w.Version, snapshotVersion)
	}
	if w.Threads == nil {
		return fmt.Errorf("accountant: restore: no threads field")
	}
	m := make(map[string]*Tracker, len(*w.Threads))
	for _, wt := range *w.Threads {
		if wt.Key == "" {
			return fmt.Errorf("accountant: restore: empty thread key")
		}
		if _, dup := m[wt.Key]; dup {
			return fmt.Errorf("accountant: restore: thread key %q twice", wt.Key)
		}
		st := ThreadState{Active: wt.Active, Cache: wt.Cache, Version: wt.Version, Requests: wt.Requests,
			FirstApplied: withFirstApplied(wt.Active, wt.FirstApplied, wt.Requests, nil)}
		for _, first := range st.FirstApplied {
			// EndRequest records a change at the request it has not yet counted: Requests + 1.
			if first > st.Requests+1 {
				return fmt.Errorf("accountant: restore: thread %q: a change entered after the next request", wt.Key)
			}
		}
		if bc := wt.BaselineCut; bc != nil {
			h, err := strconv.ParseUint(bc.Hash, 10, 64)
			if err != nil || bc.At < 0 {
				return fmt.Errorf("accountant: restore: thread %q: bad baseline cut", wt.Key)
			}
			// Absent (a snapshot made before the field existed) restores true: denying the free break
			// it could give can only lower a saving (R45), never raise one.
			used, fired := true, true
			if bc.BreakUsed != nil {
				used = *bc.BreakUsed
			}
			if bc.Fired != nil {
				fired = *bc.Fired
			}
			st.baselineCut = &baselineCut{At: bc.At, Hash: h, BreakUsed: used, Fired: fired}
		}
		if p := wt.PrevPrint; p != nil {
			c, err := fromWireBody(p.Client)
			if err != nil {
				return fmt.Errorf("accountant: restore: %w", err)
			}
			f, err := fromWireBody(p.Forwarded)
			if err != nil {
				return fmt.Errorf("accountant: restore: %w", err)
			}
			st.PrevPrint = &Fingerprint{Thread: p.Thread, Model: p.Model, ModelKey: p.ModelKey, CacheScope: p.CacheScope, At: p.At, Client: c, Forwarded: f,
				ClientBreakpoints: p.ClientBreakpoints, ForwardedBreakpoints: p.ForwardedBreakpoints,
				Cached: p.Cached, splices: p.Splices}
		}
		m[wt.Key] = &Tracker{state: st, created: wt.Created}
	}
	ts.mu.Lock()
	ts.m = m
	ts.mu.Unlock()
	return nil
}

// Trimmed returns how many threads the trim has dropped since the set was made. A host can export
// it as a metric. A dropped thread loses its active changes (design §6.1, Q13).
func (ts *Trackers) Trimmed() uint64 {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.trimmed
}
