// Package testutil holds helpers shared by tests. It is not imported by the
// built binary.
package testutil

import (
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Update rewrites golden files instead of comparing them.
var Update = flag.Bool("update", false, "rewrite golden files")

// Golden compares got with the file at path, or rewrites it when -update is set.
func Golden(t *testing.T, path string, got []byte) {
	t.Helper()

	// Resolve a relative path against the calling test's package, so a test that
	// chdirs still finds its fixtures.
	if !filepath.IsAbs(path) {
		if _, file, _, ok := runtime.Caller(1); ok {
			path = filepath.Join(filepath.Dir(file), path)
		}
	}

	// Keep a final newline for diff-friendly files, but never add a second one.
	if len(got) > 0 && !strings.HasSuffix(string(got), "\n") {
		got = append(got, '\n')
	}

	if *Update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run go test -update)", path, err)
	}
	if string(want) != string(got) {
		t.Errorf("golden %s mismatch\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}
