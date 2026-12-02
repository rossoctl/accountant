package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestSaveLoadRoundTrip proves every Payload field survives a save and a load unchanged.
func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	want := Payload{
		SavedAt: time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC),
		Format:  7,
		State:   []byte("opaque-library-blob\x00\x01\xff"),
		Extra: map[string]json.RawMessage{
			"thinking": json.RawMessage(`{"sig-a":12,"sig-b":34}`),
			"siblings": json.RawMessage(`{"session-1":{"main":{"bytes":100}}}`),
		},
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !got.SavedAt.Equal(want.SavedAt) {
		t.Errorf("SavedAt = %v, want %v", got.SavedAt, want.SavedAt)
	}
	if got.Format != want.Format {
		t.Errorf("Format = %d, want %d", got.Format, want.Format)
	}
	if string(got.State) != string(want.State) {
		t.Errorf("State = %q, want %q", got.State, want.State)
	}
	if len(got.Extra) != len(want.Extra) {
		t.Fatalf("Extra has %d keys, want %d", len(got.Extra), len(want.Extra))
	}
	for k, v := range want.Extra {
		if string(got.Extra[k]) != string(v) {
			t.Errorf("Extra[%q] = %s, want %s", k, got.Extra[k], v)
		}
	}
}

// TestSaveCreatesMissingDir proves the first save works when the directory does not exist (MkdirAll).
func TestSaveCreatesMissingDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "c", "state.json")
	if err := Save(path, Payload{State: []byte("x")}); err != nil {
		t.Fatalf("Save into a missing directory: %v", err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load after Save into a missing directory: %v", err)
	}
}

// TestSaveSetsMode0600 proves the saved file is not world- or group-readable.
func TestSaveSetsMode0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := Save(path, Payload{State: []byte("x")}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode = %o, want 600", perm)
	}
}

// TestLoadMissingFileIsNotExist proves a caller can tell a first start from a real failure.
func TestLoadMissingFileIsNotExist(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load of a missing file: err = %v, want a fs.ErrNotExist", err)
	}
}

// TestLoadRejectsGarbage proves a corrupt file is an error, not a half-read Payload.
func TestLoadRejectsGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load of a garbage file: want an error, got nil")
	}
}

// TestAgeFromSavedAtNotMtime is the core of design decision 1: the age comes from the embedded
// SavedAt, never from the file's mtime. It writes a file, then forces the file's mtime far into the
// past (as a backup or a copy would), and proves Load still reports the real, recent age.
func TestAgeFromSavedAtNotMtime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	now := time.Now().UTC()
	savedAt := now.Add(-2 * time.Minute) // content is 2 minutes old
	if err := Save(path, Payload{SavedAt: savedAt, State: []byte("x")}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Make the file look 48 hours old on disk, the way a copy/backup/restore would. If the age used
	// the mtime, it would read ~48h and a host would wrongly discard fresh state.
	stale := now.Add(-48 * time.Hour)
	if err := os.Chtimes(path, stale, stale); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	age := got.Age(now)
	if age < time.Minute || age > 3*time.Minute {
		t.Errorf("Age = %v, want about 2m (from SavedAt, not the 48h mtime)", age)
	}
}

// TestFailedSaveKeepsOldFile proves a save that fails after the previous good save leaves the
// previous file intact: the atomic temp+rename never truncates path. It forces the failure by
// removing write permission from the directory, so CreateTemp fails and path is never touched.
func TestFailedSaveKeepsOldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	v1 := Payload{SavedAt: time.Now().UTC(), State: []byte("version-1")}
	if err := Save(path, v1); err != nil {
		t.Fatalf("first Save: %v", err)
	}

	// Remove write permission so the next Save cannot create its temp file.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })

	err := Save(path, Payload{SavedAt: time.Now().UTC(), State: []byte("version-2")})
	if err == nil {
		t.Fatal("Save into a read-only directory: want an error, got nil")
	}

	// Restore permission so Load can read, then prove version-1 survived untouched.
	os.Chmod(dir, 0o700)
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load after the failed save: %v", err)
	}
	if string(got.State) != "version-1" {
		t.Errorf("State = %q after a failed save, want the untouched %q", got.State, "version-1")
	}
}

// TestSaveLeavesNoTempFile proves a successful save leaves no temp litter behind.
func TestSaveLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := Save(path, Payload{State: []byte("x")}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	temps, _ := filepath.Glob(path + ".tmp-*")
	if len(temps) != 0 {
		t.Errorf("a successful save left temp files: %v", temps)
	}
}

// TestLoadRemovesStaleTemps proves a temp file a crash left behind is cleaned on Load, and does not
// affect the real file.
func TestLoadRemovesStaleTemps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := Save(path, Payload{State: []byte("real")}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// Simulate a crash between CreateTemp and the rename: a half-written temp beside path.
	stale := path + ".tmp-crash123"
	if err := os.WriteFile(stale, []byte("half written"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if string(got.State) != "real" {
		t.Errorf("State = %q, want %q: a stale temp must not affect the real file", got.State, "real")
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("stale temp still present after Load: %v", err)
	}
}

// TestKeepLifecycle proves the periodic saver: it saves a dirty tick, skips a clean tick, and does a
// final save on cancellation even when the last build reports no change.
func TestKeepLifecycle(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")

	var mu sync.Mutex
	state := []byte("v0")
	dirty := true
	builds := 0
	set := func(s string, d bool) {
		mu.Lock()
		state = []byte(s)
		dirty = d
		mu.Unlock()
	}
	build := func() (Payload, bool) {
		mu.Lock()
		defer mu.Unlock()
		builds++
		return Payload{SavedAt: time.Now().UTC(), State: append([]byte(nil), state...)}, dirty
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Keep(ctx, path, 5*time.Millisecond, build) }()

	// A dirty tick must land "v1" on disk.
	set("v1", true)
	waitForState(t, path, "v1")

	// A clean tick must not change the file. Record how many builds have run, then flip to clean with
	// a would-be new state and confirm the file stays at "v1".
	set("v2-never-saved", false)
	mu.Lock()
	buildsAtClean := builds
	mu.Unlock()
	// Let several ticks pass.
	for {
		mu.Lock()
		n := builds
		mu.Unlock()
		if n >= buildsAtClean+3 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if got := readState(t, path); got != "v1" {
		t.Fatalf("file = %q after clean ticks, want it unchanged at %q", got, "v1")
	}

	// Cancellation must do a final save of the freshest state, even though dirty is false.
	set("v3-final", false)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Keep returned: %v", err)
	}
	if got := readState(t, path); got != "v3-final" {
		t.Errorf("file = %q after stop, want the final-saved %q", got, "v3-final")
	}
}

func readState(t *testing.T, path string) string {
	t.Helper()
	p, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return string(p.State)
}

func waitForState(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p, err := Load(path); err == nil && string(p.State) == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("state %q never appeared on disk at %s", want, path)
}
