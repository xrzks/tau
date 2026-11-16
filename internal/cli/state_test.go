package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneScratchKeepsWhatIsInUse(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	dir := func(name string, age time.Duration, file bool) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-age)
		if file {
			f := filepath.Join(path, "plot.png")
			if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(f, when, when); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}

		return path
	}
	current := dir("current", 90*24*time.Hour, true)
	stale := dir("stale", 40*24*time.Hour, true)
	recent := dir("recent", 2*24*time.Hour, true)
	emptyOld := dir("empty-old", 2*time.Hour, false)
	emptyNew := dir("empty-new", time.Minute, false)

	// A file written in place keeps an old directory alive.
	touched := dir("touched", 40*24*time.Hour, true)
	if err := os.Chtimes(filepath.Join(touched, "plot.png"), now, now); err != nil {
		t.Fatal(err)
	}

	// A session running elsewhere keeps its scratch, however old and empty.
	locks := t.TempDir()
	live := dir("live", 2*time.Hour, false)
	lock, err := lockSession(locks, "live")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()

	pruneScratch(root, locks, "current", now)

	for path, want := range map[string]bool{current: true, stale: false, recent: true, emptyOld: false, emptyNew: true, touched: true, live: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

// A session left open for days keeps its snapshots: only those of sessions no
// process holds are pruned, together with their locks.
func TestPruneSnapshotsSkipsLiveSessions(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-48 * time.Hour)
	repo := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}

		return path
	}
	live, dead := repo("live"), repo("dead")
	lock, err := lockSession(root, "live")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	if err := os.Chtimes(lock.path, old, old); err != nil {
		t.Fatal(err)
	}
	// A crashed session's lock outlives it; its repository goes with it.
	stale := filepath.Join(root, "dead"+lockSuffix)
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	pruneSnapshots(root, time.Now())

	for path, want := range map[string]bool{live: true, lock.path: true, dead: false, stale: false} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

// One session cannot run in two processes: the second is refused until the
// first lets go.
func TestSessionLockIsExclusive(t *testing.T) {
	root := t.TempDir()
	first, err := lockSession(root, "s")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockSession(root, "s"); !errors.Is(err, errSessionInUse) {
		t.Fatalf("second lock: err = %v, want errSessionInUse", err)
	}
	first.release()
	second, err := lockSession(root, "s")
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	second.release()
}
