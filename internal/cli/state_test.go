package cli

import (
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

	pruneScratch(root, "current", now)

	for path, want := range map[string]bool{current: true, stale: false, recent: true, emptyOld: false, emptyNew: true, touched: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}
