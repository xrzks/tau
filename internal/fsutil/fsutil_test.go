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

// On a case-insensitive volume a launch directory spelled in another case is
// still $HOME, and stays read-only.
func TestEditableKnowsHomeInAnyCase(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "Home")
	if err := os.MkdirAll(filepath.Join(home, "project"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	other := filepath.Join(base, "hOME")
	if _, err := os.Stat(other); err != nil {
		t.Skip("this volume is case-sensitive")
	}
	if Editable(other) {
		t.Errorf("Editable(%q) = true for $HOME %q", other, home)
	}
	if Editable(base) {
		t.Errorf("Editable(%q) = true above $HOME", base)
	}
	if !Editable(filepath.Join(other, "project")) {
		t.Errorf("a project under $HOME is not editable")
	}
}
