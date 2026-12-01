package change

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	if _, err := os.Stat(added); !errors.Is(err, fs.ErrNotExist) {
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

// A repository nested in the tree is left out of the snapshots, with or without
// a commit, and the next turn says so once; the rest is still tracked.
func TestNestedRepositoriesAreLeftOut(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	put(t, filepath.Join(root, "top.txt"), "a\n")
	put(t, filepath.Join(root, "empty repo/x.txt"), "x\n")
	put(t, filepath.Join(root, "deep/committed/y.txt"), "y\n")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git(filepath.Join(root, "empty repo"), "init", "-q")
	git(filepath.Join(root, "deep/committed"), "init", "-q")
	git(filepath.Join(root, "deep/committed"), "add", "y.txt")
	git(filepath.Join(root, "deep/committed"), "commit", "-qm", "y")

	s := New(root, filepath.Join(t.TempDir(), "snap"))
	s.init.Do(s.setup)
	err := s.Begin()
	if err == nil || !strings.Contains(err.Error(), "deep/committed, empty repo") {
		t.Fatalf("first Begin = %v, want the nested repositories named", err)
	}
	put(t, filepath.Join(root, "top.txt"), "b\n")
	put(t, filepath.Join(root, "deep/committed/y.txt"), "z\n")
	if err := s.End(); err != nil {
		t.Fatal(err)
	}
	if got, want := kinds(s), "M top.txt"; got != want {
		t.Fatalf("pending = %q, want %q", got, want)
	}
	if err := s.Begin(); err != nil {
		t.Fatalf("second Begin = %v, want the nested repositories told once", err)
	}
}

// .env files never enter a snapshot, so no secret is copied out of the tree.
func TestEnvFilesAreNotSnapshotted(t *testing.T) {
	s, root := newSet(t)
	put(t, filepath.Join(root, ".env"), "SECRET=1\n")
	put(t, filepath.Join(root, "web/.env.local"), "SECRET=1\n")
	put(t, filepath.Join(root, ".envs/dev.txt"), "tracked\n")

	turn(t, s, func() {
		put(t, filepath.Join(root, ".env"), "SECRET=2\n")
		put(t, filepath.Join(root, ".envs/dev.txt"), "changed\n")
	})

	if got, want := kinds(s), "M .envs/dev.txt"; got != want {
		t.Fatalf("pending = %q, want %q", got, want)
	}
	out, err := s.git(t.Context(), "ls-files")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), ".env\n") || strings.Contains(string(out), ".env.local") {
		t.Fatalf("snapshot holds .env files:\n%s", out)
	}
}

// A file that was gitignored before the turn is not in the snapshot, but it
// existed: un-ignoring and editing it does not make a revert delete it.
func TestRevertLeavesAFileThatWasIgnored(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "local.conf")
	put(t, filepath.Join(root, ".gitignore"), "local.conf\n")
	put(t, path, "precious\n")
	turn(t, s, func() {
		put(t, filepath.Join(root, ".gitignore"), "\n")
		put(t, path, "precious\nedited\n")
	})
	if err := s.Revert(path); err == nil {
		t.Fatal("revert deleted a file that existed before the turn")
	}
	if get(t, path) != "precious\nedited\n" {
		t.Fatalf("file = %q", get(t, path))
	}

	// A file new to the tree is tau's, and goes.
	added := filepath.Join(root, "fresh.txt")
	turn(t, s, func() { put(t, added, "new\n") })
	if err := s.Revert(added); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(added); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("revert left the added file")
	}
}

// A file the turn replaced with a directory is not put back over files that
// were added to the directory since, which no snapshot holds.
func TestRevertLeavesADirectoryWithFiles(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "foo")
	put(t, path, "file\n")
	turn(t, s, func() {
		_ = os.Remove(path)
		put(t, filepath.Join(path, "a"), "tau\n")
	})
	put(t, filepath.Join(path, "user.txt"), "user work\n")
	if err := s.Revert(path); err == nil {
		t.Fatal("revert replaced a directory holding the user's file")
	}
	if get(t, filepath.Join(path, "user.txt")) != "user work\n" {
		t.Fatal("the user's file was lost")
	}

	// Emptied, the directory gives way to the file again.
	_ = os.Remove(filepath.Join(path, "user.txt"))
	if err := s.Revert(filepath.Join(path, "a")); err != nil {
		t.Fatal(err)
	}
	if err := s.Revert(path); err != nil {
		t.Fatal(err)
	}
	if get(t, path) != "file\n" {
		t.Fatalf("file = %q", get(t, path))
	}
}

// The user's edit between two turns that both change a file is kept by a
// revert, which goes back to how the user left the file, not to before the
// first turn.
func TestRevertKeepsAnEditBetweenTurns(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "f.txt")
	put(t, path, "v0\n")
	turn(t, s, func() { put(t, path, "tau\n") })
	put(t, path, "tau\nuser\n")
	turn(t, s, func() { put(t, path, "tau\nuser\ntau again\n") })

	if err := s.Revert(path); err != nil {
		t.Fatal(err)
	}
	if got := get(t, path); got != "tau\nuser\n" {
		t.Fatalf("file = %q, want the user's edit kept", got)
	}
}

// The project's .gitattributes do not reach the snapshots, so a revert writes
// back the bytes that were on disk.
func TestRevertIgnoresGitattributes(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "a.txt")
	put(t, filepath.Join(root, ".gitattributes"), "* text eol=crlf\n")
	put(t, path, "lf\n")
	turn(t, s, func() { put(t, path, "changed\n") })

	if c, _ := s.Get(path); string(c.Old) != "lf\n" {
		t.Fatalf("old = %q", c.Old)
	}
	if err := s.Revert(path); err != nil {
		t.Fatal(err)
	}
	if got := get(t, path); got != "lf\n" {
		t.Fatalf("file = %q, want the original bytes", got)
	}
}

// A launch directory that holds tau's state, such as ~/.local, leaves the state
// and the snapshots out of the snapshots.
func TestStateInTheTreeIsLeftOut(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	s := New(root, filepath.Join(root, "state", "tau", "snapshots", "id"))
	s.init.Do(s.setup)
	path := filepath.Join(root, "a.txt")
	put(t, path, "a\n")
	turn(t, s, func() {
		put(t, path, "b\n")
		put(t, filepath.Join(root, "state", "tau", "sessions", "s.jsonl"), "{}\n")
	})
	if got, want := kinds(s), "M a.txt"; got != want {
		t.Fatalf("pending = %q, want %q", got, want)
	}
}

// A file over the size limit is listed, but its snapshot is not read into
// memory, and it still reverts.
func TestLargeFileIsNotRead(t *testing.T) {
	s, root := newSet(t)
	path := filepath.Join(root, "big.dat")
	big := strings.Repeat("x", 9<<20)
	put(t, path, big)
	turn(t, s, func() { put(t, path, big+"y") })

	s.mu.Lock()
	base := s.pending[path].base
	s.mu.Unlock()
	if data, existed, err := s.baseContent(t.Context(), base, path); data != nil || !existed || !errors.Is(err, errTooLarge) {
		t.Fatalf("baseContent = %d bytes, %t, %v; want nothing read", len(data), existed, err)
	}
	c, ok := s.Get(path)
	if !ok || c.Unreadable != errTooLarge.Error() || c.Old != nil || !c.Existed {
		t.Fatalf("change = {Existed: %t, Unreadable: %q, len(Old): %d}", c.Existed, c.Unreadable, len(c.Old))
	}
	if err := s.Revert(path); err != nil {
		t.Fatal(err)
	}
	if get(t, path) != big {
		t.Fatal("revert did not restore the large file")
	}
}

// New files over the snapshot's budget are left out, largest first, and the
// next Begin names them once; the rest is still tracked.
func TestLargeFilesOverTheBudgetAreLeftOut(t *testing.T) {
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	put(t, filepath.Join(root, "small.txt"), "a\n")
	put(t, filepath.Join(root, "mid.dat"), strings.Repeat("m", 300<<10))
	put(t, filepath.Join(root, "img/a.jpg"), strings.Repeat("a", 600<<10))
	put(t, filepath.Join(root, "img/b.jpg"), strings.Repeat("b", 700<<10))
	s := makeSet(root, filepath.Join(t.TempDir(), "snap"))
	s.budget = 1 << 20
	s.init.Do(s.setup)

	err := s.Begin()
	if err == nil || !strings.Contains(err.Error(), "1 large file") || !strings.HasSuffix(err.Error(), ": img/b.jpg") {
		t.Fatalf("first Begin = %v, want img/b.jpg named", err)
	}
	put(t, filepath.Join(root, "small.txt"), "b\n")
	put(t, filepath.Join(root, "img/b.jpg"), "now small\n")
	put(t, filepath.Join(root, "new.bin"), strings.Repeat("n", 2<<20))
	if err := s.End(); err != nil {
		t.Fatal(err)
	}
	if got, want := kinds(s), "M small.txt"; got != want {
		t.Fatalf("pending = %q, want %q", got, want)
	}
	out, err := s.git(t.Context(), "ls-tree", "-r", "--name-only", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Fields(string(out)), []string{"img/a.jpg", "mid.dat", "small.txt"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("snapshot holds %v, want %v", got, want)
	}
	if err := s.Begin(); err == nil || !strings.HasSuffix(err.Error(), "(2 MB), which would make every snapshot slow: new.bin") {
		t.Fatalf("second Begin = %v, want only new.bin named", err)
	}
	if err := s.Begin(); err != nil {
		t.Fatalf("third Begin = %v, want nothing left to tell", err)
	}
}

// A first snapshot that runs out of time says so, rather than how git died,
// and leaves no repository behind.
func TestFailedSetupSaysWhyAndLeavesNothing(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, "a.txt"), "a\n")
	gitDir := filepath.Join(t.TempDir(), "snap")
	s := makeSet(root, gitDir)
	s.setupTimeout = time.Nanosecond
	s.init.Do(s.setup)

	if err := s.Begin(); err == nil || !strings.HasSuffix(err.Error(), "timed out after 1ns") {
		t.Fatalf("Begin = %v, want the timeout", err)
	}
	if _, err := os.Stat(gitDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot repository is still there: %v", err)
	}
}
