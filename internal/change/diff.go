package change

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	udiff "github.com/aymanbagabas/go-udiff"

	"github.com/xrzks/tau/internal/fsutil"
)

// merge applies the change from base to ours on top of theirs, the file as it
// is now. ok is false when the two changes touch the same lines.
func merge(base, ours, theirs []byte) ([]byte, bool) {
	switch {
	case bytes.Equal(theirs, base):
		return ours, true
	case bytes.Equal(ours, base), bytes.Equal(ours, theirs):
		return theirs, true
	}
	b := string(base)
	edits, ok := udiff.Merge(udiff.Lines(b, string(ours)), udiff.Lines(b, string(theirs)))
	if !ok {
		return nil, false
	}
	out, err := udiff.Apply(b, edits)
	if err != nil {
		return nil, false
	}

	return []byte(out), true
}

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

// Diff renders a change as a git-style unified diff, which git apply takes.
func (s *Set) Diff(c Change) string {
	to := s.Display(c.Path)
	from := to
	if c.From != "" {
		from = s.Display(c.From)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "diff --git %s %s\n", prefixed("a", from), prefixed("b", to))
	switch {
	case c.Deleted:
		b.WriteString("deleted file mode 100644\n")
	case !c.Existed:
		b.WriteString("new file mode 100644\n")
	case c.From != "":
		fmt.Fprintf(&b, "rename from %s\nrename to %s\n", from, to)
	}

	old, now := string(c.Old), string(c.New)
	if c.Deleted {
		now = ""
	}
	if old == now {
		return b.String()
	}
	oldName, newName := prefixed("a", from), prefixed("b", to)
	if !c.Existed {
		oldName = "/dev/null"
	}
	if c.Deleted {
		newName = "/dev/null"
	}
	b.WriteString(udiff.Unified(oldName, newName, old, now))

	return b.String()
}

// prefixed is a diff header path: git's a/ or b/ in front of a relative path,
// an absolute path as it is.
func prefixed(side, path string) string {
	if filepath.IsAbs(path) {
		return path
	}

	return side + "/" + path
}

// Stat counts the lines a change adds and removes.
func Stat(c Change) (added, removed int) {
	now := c.New
	if c.Deleted {
		now = nil
	}
	for _, e := range udiff.Lines(string(c.Old), string(now)) {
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

// Patch is every pending change as one patch.
func (s *Set) Patch() string {
	var b strings.Builder
	for _, c := range s.Pending() {
		b.WriteString(s.Diff(c))
	}

	return b.String()
}
