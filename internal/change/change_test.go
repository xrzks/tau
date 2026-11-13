package change

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/apply"
)

func newSet(t *testing.T) (*Set, string) {
	t.Helper()
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}

	return NewSet(root, filepath.Join(root, ".scratch")), root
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

func TestResolveScope(t *testing.T) {
	s, root := newSet(t)
	if p, err := s.Resolve("a/b.go"); err != nil || p != filepath.Join(root, "a/b.go") {
		t.Fatalf("Resolve = %q, %v", p, err)
	}
	outside := filepath.Join(t.TempDir(), "x.conf")
	if _, err := s.Resolve(outside); err == nil {
		t.Fatal("an unnamed path outside the root was allowed")
	}
	if _, err := s.Resolve(".scratch/f"); err == nil {
		t.Fatal("a scratch path was allowed")
	}
	s.Mention("fix the typo in @" + outside + ", please")
	if _, err := s.Resolve(outside); err != nil {
		t.Fatalf("named path refused: %v", err)
	}
}

func TestResolveRefusesSymlinkOut(t *testing.T) {
	s, root := newSet(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	if _, err := s.Resolve("link/f"); err == nil {
		t.Fatal("a symlink carried the edit outside the root")
	}
}

func TestStageComposesAndSettles(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "one\n")

	if err := s.Stage(path, []byte("two\n")); err != nil {
		t.Fatal(err)
	}
	if data, _, _ := s.Content(path); string(data) != "two\n" {
		t.Fatalf("staged view = %q", data)
	}
	if get(t, path) != "one\n" {
		t.Fatal("staging touched the file")
	}
	if err := s.Stage(path, []byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if s.Len() != 0 {
		t.Fatal("a change back to the original stayed pending")
	}
}

func TestApplyMergesDisjointChange(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "a\nb\nc\nd\ne\nf\ng\n")
	if err := s.Stage(path, []byte("A\nb\nc\nd\ne\nf\ng\n")); err != nil {
		t.Fatal(err)
	}
	put(t, path, "a\nb\nc\nd\ne\nf\nG\n")

	if err := s.Apply(path, apply.Local{}); err != nil {
		t.Fatal(err)
	}
	if got := get(t, path); got != "A\nb\nc\nd\ne\nf\nG\n" {
		t.Fatalf("merged = %q", got)
	}
	if s.Len() != 0 {
		t.Fatal("applied change still pending")
	}
}

func TestApplyRefusesOverlap(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "a\nb\n")
	if err := s.Stage(path, []byte("x\nb\n")); err != nil {
		t.Fatal(err)
	}
	put(t, path, "y\nb\n")
	if err := s.Apply(path, apply.Local{}); err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("err = %v, want an overlap", err)
	}
	if get(t, path) != "y\nb\n" {
		t.Fatal("conflicting apply changed the file")
	}
}

func TestMoveDeleteAndCreate(t *testing.T) {
	s, root := newSet(t)
	old, moved := filepath.Join(root, "old.txt"), filepath.Join(root, "dir", "new.txt")
	gone, made := filepath.Join(root, "gone.txt"), filepath.Join(root, "made.txt")
	put(t, old, "keep\n")
	put(t, gone, "bye\n")

	if err := s.Move(old, moved); err != nil {
		t.Fatal(err)
	}
	if err := s.Stage(moved, []byte("kept\n")); err != nil {
		t.Fatal(err)
	}
	if _, exists, _ := s.Content(old); exists {
		t.Fatal("moved-from path still reads as existing")
	}
	if err := s.Delete(gone); err != nil {
		t.Fatal(err)
	}
	if err := s.Stage(made, []byte("hi\n")); err != nil {
		t.Fatal(err)
	}

	var kinds []string
	for _, c := range s.Pending() {
		kinds = append(kinds, c.Kind())
	}
	if !reflect.DeepEqual(kinds, []string{"R", "D", "A"}) {
		t.Fatalf("kinds = %v", kinds)
	}
	for _, c := range s.Pending() {
		if err := s.Apply(c.Path, apply.Local{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("rename left the source")
	}
	if get(t, moved) != "kept\n" || get(t, made) != "hi\n" {
		t.Fatal("rename or create wrote the wrong content")
	}
	if _, err := os.Stat(gone); err == nil {
		t.Fatal("delete left the file")
	}
}

func TestDeleteOfCreatedFileUnstages(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "tmp.txt")
	if err := s.Stage(path, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(path); err != nil {
		t.Fatal(err)
	}
	if s.Len() != 0 {
		t.Fatal("create then delete left a change")
	}
}

func TestDiffAndStat(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "a\nb\nc\n")
	if err := s.Stage(path, []byte("a\nB\nc\nd\n")); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Get(path)
	diff := s.Diff(c)
	for _, want := range []string{"diff --git a/f.txt b/f.txt", "--- a/f.txt", "+++ b/f.txt", "-b", "+B", "+d"} {
		if !strings.Contains(diff, want) {
			t.Fatalf("diff lacks %q:\n%s", want, diff)
		}
	}
	if added, removed := Stat(c); added != 2 || removed != 1 {
		t.Fatalf("stat = +%d -%d, want +2 -1", added, removed)
	}
}

func TestMentions(t *testing.T) {
	got := Mentions("look at @~/.config/fish/config.fish, and @src/main.go. not an@email")
	want := []string{"~/.config/fish/config.fish", "src/main.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Mentions = %q, want %q", got, want)
	}
}
