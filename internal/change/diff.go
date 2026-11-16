package change

import (
	"path/filepath"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"

	"github.com/xrzks/tau/internal/fsutil"
)

// Display is how path is shown: relative to the launch directory when it is
// under it, absolute otherwise.
func (s *Set) Display(path string) string {
	if fsutil.Within(path, s.root) {
		if rel, err := filepath.Rel(s.root, path); err == nil {
			return filepath.ToSlash(rel)
		}
	}

	return path
}

// Diff renders a change as a unified diff.
func (s *Set) Diff(c Change) string {
	name := s.Display(c.Path)
	oldName, newName := "a/"+name, "b/"+name
	if !c.Existed {
		oldName = "/dev/null"
	}
	if !c.Exists {
		newName = "/dev/null"
	}

	return udiff.Unified(oldName, newName, string(c.Old), string(c.New))
}

// Stat counts the lines a change adds and removes.
func Stat(c Change) (added, removed int) {
	for _, e := range udiff.Lines(string(c.Old), string(c.New)) {
		old := string(c.Old[e.Start:e.End])
		removed += strings.Count(old, "\n")
		if old != "" && !strings.HasSuffix(old, "\n") {
			removed++
		}
		added += strings.Count(e.New, "\n")
		if e.New != "" && !strings.HasSuffix(e.New, "\n") {
			added++
		}
	}

	return added, removed
}
