package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithin(t *testing.T) {
	root := filepath.Join("a", "b")
	for _, tc := range []struct {
		path string
		want bool
	}{
		{root, true},
		{filepath.Join(root, "c"), true},
		{filepath.Join("a", "c"), false},
		{filepath.Join(root, "..", "c"), false},
	} {
		if got := Within(tc.path, root); got != tc.want {
			t.Errorf("Within(%q, %q) = %t, want %t", tc.path, root, got, tc.want)
		}
	}
}

func TestExistsAndIsDir(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if !Exists(dir) || !Exists(file) || Exists(filepath.Join(dir, "missing")) {
		t.Fatal("Exists did not tell the paths apart")
	}
	if !IsDir(dir) || IsDir(file) || IsDir(filepath.Join(dir, "missing")) {
		t.Fatal("IsDir did not tell the paths apart")
	}
}
