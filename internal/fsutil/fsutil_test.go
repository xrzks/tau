package fsutil

import (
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
