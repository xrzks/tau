package change

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newSet(t *testing.T) (*Set, string) {
	t.Helper()
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	s := New(root, filepath.Join(t.TempDir(), "snap"))
	// The first snapshot runs in the background; a test starts from its end.
	s.init.Do(s.setup)

	return s, root
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// turn runs fn between Begin and End, as a run does.
func turn(t *testing.T, s *Set, fn func()) {
	t.Helper()
	if err := s.Begin(); err != nil {
		t.Fatal(err)
	}
	fn()
	if err := s.End(); err != nil {
		t.Fatal(err)
	}
}

func kinds(s *Set) string {
	var out []string
	for _, c := range s.Pending() {
		out = append(out, c.Kind()+" "+s.Display(c.Path))
	}

	return strings.Join(out, ", ")
}

func TestTurnListsWhatChanged(t *testing.T) {
	s, root := newSet(t)
	put(t, filepath.Join(root, "keep.txt"), "a\n")
	put(t, filepath.Join(root, "mod.txt"), "old\n")
	put(t, filepath.Join(root, "gone.txt"), "x\n")
	put(t, filepath.Join(root, ".gitignore"), "dist/\n")

	turn(t, s, func() {
		put(t, filepath.Join(root, "mod.txt"), "new\n")
		put(t, filepath.Join(root, "sub/added.txt"), "hi\n")
		put(t, filepath.Join(root, "dist/out.js"), "built\n")
		_ = os.Remove(filepath.Join(root, "gone.txt"))
	})

	if got, want := kinds(s), "D gone.txt, M mod.txt, A sub/added.txt"; got != want {
		t.Fatalf("pending = %q, want %q", got, want)
	}
	c, _ := s.Get(filepath.Join(root, "mod.txt"))
	if added, removed := Stat(c); added != 1 || removed != 1 {
		t.Fatalf("stat = +%d -%d", added, removed)
	}
	if diff := s.Diff(c); !strings.Contains(diff, "-old") || !strings.Contains(diff, "+new") {
		t.Fatalf("diff:\n%s", diff)
	}
}

func TestEditsBetweenTurnsAreNotTau(t *testing.T) {
	s, root := newSet(t)
	turn(t, s, func() {})
	put(t, filepath.Join(root, "mine.txt"), "user\n")
	turn(t, s, func() {})
	if s.Len() != 0 {
		t.Fatalf("pending = %q; the user's file was attributed to tau", kinds(s))
	}
}

func TestRevertRestoresEachKind(t *testing.T) {
	s, root := newSet(t)
	mod, gone, added := filepath.Join(root, "mod.txt"), filepath.Join(root, "gone.txt"), filepath.Join(root, "new/added.txt")
	put(t, mod, "old\n")
	put(t, gone, "x\n")

	turn(t, s, func() {
		put(t, mod, "new\n")
		put(t, added, "hi\n")
		_ = os.Remove(gone)
	})
	for _, path := range []string{mod, gone, added} {
		if err := s.Revert(path); err != nil {
			t.Fatalf("revert %s: %v", path, err)
		}
	}
	if get(t, mod) != "old\n" || get(t, gone) != "x\n" {
		t.Fatal("revert did not restore the files")
	}
	if _, err := os.Stat(added); !os.IsNotExist(err) {
		t.Fatal("revert left the added file")
	}
	if s.Len() != 0 {
		t.Fatalf("pending after revert = %q", kinds(s))
	}
}

func TestRevertKeepsLaterUserEdit(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "old\n")
	turn(t, s, func() { put(t, path, "tau\n") })
	put(t, path, "user\n")

	if err := s.Revert(path); err == nil {
		t.Fatal("revert overwrote an edit made after the turn")
	}
	if get(t, path) != "user\n" {
		t.Fatal("the user's edit was lost")
	}
}

func TestLaterTurnsKeepTheFirstBase(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "one\n")
	turn(t, s, func() { put(t, path, "two\n") })
	turn(t, s, func() { put(t, path, "three\n") })

	if err := s.Revert(path); err != nil {
		t.Fatal(err)
	}
	if get(t, path) != "one\n" {
		t.Fatalf("file = %q; revert goes back to before the first turn", get(t, path))
	}
}

func TestChangeUndoneByALaterTurnSettles(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "one\n")
	turn(t, s, func() { put(t, path, "two\n") })
	turn(t, s, func() { put(t, path, "one\n") })
	if s.Len() != 0 {
		t.Fatalf("pending = %q", kinds(s))
	}
}

func TestKeepDropsWithoutTouching(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	turn(t, s, func() { put(t, path, "x\n") })
	s.Keep(path)
	if s.Len() != 0 || get(t, path) != "x\n" {
		t.Fatal("keep changed the file or left it pending")
	}
}

func TestBinaryChangeIsListedWithoutContent(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "img.bin")
	turn(t, s, func() { put(t, path, "\x00\x01\x02") })
	c, ok := s.Get(path)
	if !ok || c.Unreadable == "" || c.New != nil {
		t.Fatalf("change = %+v", c)
	}
}
