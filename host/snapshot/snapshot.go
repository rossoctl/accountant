// Package snapshot saves and restores a host's accounting state to one file on disk, so a restart
// does not drop the state of every live thread. Every host built on accountant keeps this state in
// memory (the library does no I/O, R26), and each wrote the same save/restore code on its own
// before this package existed (accountant#150).
//
// The state is opaque to this package. A host gets the library's own blob from
// accountant.Trackers.Snapshot, and gives it back to accountant.Trackers.Restore. This package only
// carries those bytes to and from a file, atomically, with the age of the content recorded inside
// the file. A host that keeps more state beside the library's blob (for example a sibling-store
// export, or a per-signature count table) passes it in Payload.Extra as its own opaque JSON.
//
// # What this package does, and what it leaves to the host
//
//   - Save writes Payload to a file atomically: a temp file in the same directory, synced, then a
//     rename, so a crash mid-write never leaves a half-written file under the final name, and the
//     previously saved file survives a failed save.
//   - Load reads it back and removes any temp file a crash left beside it.
//   - Payload.Age gives the age of the content from the embedded SavedAt, not the file's mtime: a
//     copy, a backup or a restore changes the mtime but not the content's real age (this is the one
//     clear improvement over mtime; see SavedAt).
//
// The host keeps every policy that depends on its own concepts:
//
//   - The max age. No provider cache outlives the longest TTL, so a host refuses a too-old file; the
//     exact limit, and whether a part of the payload (a count table keyed by hash, say) survives past
//     it, is the host's rule. Load returns the Payload with its age; the host decides.
//   - Any version or hash gate. Payload.Format is a host-defined int this package round-trips but
//     never reads. accountant.Trackers.Restore already has its own internal version and rejects a
//     mismatched blob, so Format is only for the host's own payload format (for example a body-hash
//     scheme the host bumps by hand). A host that needs no such gate leaves Format zero.
//   - Any size bound. Trimming an over-large file means understanding the payload's internal shape,
//     which this package deliberately does not have, so a host that needs a cap trims its own blobs
//     before it builds the Payload (see the wiring document in docs/).
//
// This module is separate from the accountant root module for the reason the whole host module is
// (accountant#150); this package itself imports only the standard library. It knows no host: no
// sweep, no preset, no host component name, only an opaque state blob, opaque extra payloads, and
// the time a file was saved.
package snapshot

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Payload is one saved accounting state. State is the library's accountant.Trackers.Snapshot blob,
// which the host gets separately and passes in; encoding/json writes a []byte as base64. Extra holds
// any further opaque JSON the host keeps beside the state, each under the host's own key. SavedAt and
// Format are described on their fields.
type Payload struct {
	// SavedAt is when the host built this payload. The age of the content is measured from it, not
	// from the file's mtime: a copy, a backup or a restore from backup changes the mtime and leaves
	// the content's real age as it was, so an mtime-based age can wrongly accept expired state or
	// reject fresh state. The host sets it (usually time.Now().UTC()); Payload.Age reads it back.
	SavedAt time.Time `json:"savedAt"`
	// Format is a host-defined version of the host's OWN payload (State plus Extra), not of the
	// library's blob: accountant.Trackers.Restore already rejects a blob whose internal version it
	// does not know, so Format is only for a format this package's caller controls (for example a
	// body-hash scheme a host bumps by hand). This package round-trips it and never reads it; the
	// host checks it after Load. A host with no such gate leaves it zero.
	Format int `json:"format,omitempty"`
	// State is the opaque library blob (accountant.Trackers.Snapshot's output).
	State []byte `json:"state"`
	// Extra holds any further opaque payloads the host persists beside State, keyed by the host's own
	// names. This package never reads inside a value; the host marshals and unmarshals its own.
	Extra map[string]json.RawMessage `json:"extra,omitempty"`
}

// Age is how old the payload's content is at now, from the embedded SavedAt. A host compares it with
// its own max age. A negative age means the file was saved in the future (the clock stepped back),
// which a host may treat as an unknown age. Age does not read the file's mtime, by design (SavedAt).
func (p Payload) Age(now time.Time) time.Duration { return now.Sub(p.SavedAt) }

// Save writes p to path atomically. It creates path's directory if it is missing, writes p as JSON to
// a temp file in that directory, syncs the temp file, closes it, sets its mode to 0600 and renames it
// over path. The rename is atomic, so a reader of path sees either the whole old file or the whole new
// one, never a half-written file; and a crash before the rename leaves path untouched. Mode 0600
// because the state holds session and thread ids, though no request content (R2).
func Save(path string, p Payload) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	// MkdirAll so the first save works when the directory does not exist yet; it is a no-op when the
	// directory is already there. 0700 for the same reason as the file's 0600.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	// A no-op once the rename below has moved the temp away; on any error path it removes the temp so
	// a failed save leaves no litter (removeStaleTemps cleans one a crash leaves).
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	// Synced before the rename, or a power loss can leave the renamed file empty.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// Load reads a payload Save wrote. It first removes any temp file a crash left beside path (between
// CreateTemp and the rename); removeStaleTemps' own age bound makes this safe to call even while a
// Save or a Keep is running on the same path, so Load is not only a startup call. It returns the
// error from reading or unmarshaling as-is: a caller tells a first start from a real failure with
// errors.Is(err, fs.ErrNotExist). Load does not check the age or the Format; the host applies its own
// rules to the returned Payload (see the package doc).
func Load(path string) (Payload, error) {
	removeStaleTemps(path)
	data, err := os.ReadFile(path)
	if err != nil {
		return Payload{}, err
	}
	var p Payload
	if err := json.Unmarshal(data, &p); err != nil {
		return Payload{}, err
	}
	return p, nil
}

// staleTempAge is how old a temp file must be before removeStaleTemps removes it. Save's own temp
// file never lives past Save's few milliseconds of work; a temp this old can only be the kind a
// crash leaves. The bound keeps Load safe to call while a Save or a Keep is in flight on the same
// path: it never touches an active save's temp file, only one a crash already abandoned.
const staleTempAge = time.Minute

// removeStaleTemps deletes the temp files a crash between CreateTemp and the rename left beside
// path, so disk does not fill with them over many restarts. It skips a temp younger than
// staleTempAge, so a concurrent Save (for example Keep's periodic save, running while something
// else calls Load) never loses its own in-progress temp file to this cleanup.
func removeStaleTemps(path string) {
	old, err := filepath.Glob(path + ".tmp-*")
	if err != nil {
		return
	}
	now := time.Now()
	for _, f := range old {
		info, err := os.Stat(f)
		if err != nil || now.Sub(info.ModTime()) < staleTempAge {
			continue
		}
		os.Remove(f)
	}
}

// Keep saves the state every period until ctx is cancelled, then saves once more and returns. period
// must be positive (time.NewTicker panics otherwise); a host with no periodic save, only a save on
// stop, should not call Keep at all.
//
// A host runs it as one goroutine. On each tick it calls build; build returns the payload to save
// and a bool that reports whether anything changed since the last save. Keep calls build on every
// tick either way, but skips the write entirely when build reports no change, so an idle tick costs
// only the host's own dirty check, not a write. If a tick's save fails, Keep logs it and keeps
// running; the next tick retries, as long as build keeps reporting the state dirty.
//
// On ctx cancellation Keep does one final save, and ignores build's bool: a shutdown should persist
// the freshest state even if the periodic path kept up, and the extra build costs nothing at a stop.
// Keep returns the final save's error, or nil on a clean stop, so the caller's shutdown path can act
// on it.
func Keep(ctx context.Context, path string, period time.Duration, build func() (Payload, bool)) error {
	t := time.NewTicker(period)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			p, _ := build()
			return Save(path, p)
		case <-t.C:
			p, changed := build()
			if !changed {
				continue
			}
			if err := Save(path, p); err != nil {
				slog.Warn("snapshot: could not save the accounting state", "path", path, "err", err)
			}
		}
	}
}
