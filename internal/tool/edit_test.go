package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// editSession is a launch directory with a scratch directory beside it.
func editSession(t *testing.T) (files, string, string) {
	t.Helper()
	root, scratch := t.TempDir(), t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}

	return files{root: root, scratch: scratch}, root, scratch
}

func call(t *testing.T, tl Tool, args any) (string, error) {
	t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tl.Run(context.Background(), data)

	return out.Text, err
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestEditWritesTheFile(t *testing.T) {
	f, root, _ := editSession(t)
	path := filepath.Join(root, "main.go")
	writeFile(t, path, "a := 1\nb := 1\n")

	if _, err := call(t, Edit{f}, map[string]any{"path": "main.go", "old": "1", "new": "2"}); err == nil || !strings.Contains(err.Error(), "occurs 2 times") {
		t.Fatalf("err = %v, want an ambiguity refusal", err)
	}
	out, err := call(t, Edit{f}, map[string]any{"path": "main.go", "old": "b := 1", "new": "b := 2"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "+1 -1") {
		t.Fatalf("out = %q, want the line counts", out)
	}
	if got := readFile(t, path); got != "a := 1\nb := 2\n" {
		t.Fatalf("file = %q", got)
	}
}

func TestEditKeepsCRLFAndMode(t *testing.T) {
	f, root, _ := editSession(t)
	path := filepath.Join(root, "win.sh")
	writeFile(t, path, "one\r\ntwo\r\n")
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, Edit{f}, map[string]any{"path": path, "old": "one\ntwo", "new": "uno\ndos"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "uno\r\ndos\r\n" {
		t.Fatalf("file = %q", got)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v; an edit keeps the file's permissions", info.Mode())
	}
}

func TestEditHintsAtWhitespace(t *testing.T) {
	f, root, _ := editSession(t)
	writeFile(t, filepath.Join(root, "f.go"), "\tif x {\n")
	_, err := call(t, Edit{f}, map[string]any{"path": "f.go", "old": "    if x {", "new": "if y {"})
	if err == nil || !strings.Contains(err.Error(), "whitespace") {
		t.Fatalf("err = %v, want the whitespace hint", err)
	}
}

func TestEditRefusesOutsideAndGitPaths(t *testing.T) {
	f, root, _ := editSession(t)
	outside := filepath.Join(t.TempDir(), "x")
	writeFile(t, outside, "a")
	if _, err := call(t, Edit{f}, map[string]any{"path": outside, "old": "a", "new": "b"}); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("err = %v, want a refusal", err)
	}

	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, Edit{f}, map[string]any{"path": "link", "old": "a", "new": "b"}); err == nil {
		t.Fatal("a symlink carried an edit out of the launch directory")
	}

	writeFile(t, filepath.Join(root, ".git", "config"), "a")
	if _, err := call(t, Edit{f}, map[string]any{"path": ".git/config", "old": "a", "new": "b"}); err == nil || !strings.Contains(err.Error(), ".git") {
		t.Fatalf("err = %v, want a .git refusal", err)
	}
}

func TestWriteCreatesProjectAndScratchFiles(t *testing.T) {
	f, root, scratch := editSession(t)
	w := Write{f}

	if _, err := call(t, w, map[string]any{"path": "dir/new.txt", "content": "hi\n"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(root, "dir", "new.txt")); got != "hi\n" {
		t.Fatalf("project file = %q", got)
	}
	path := filepath.Join(scratch, "fmt.go")
	if _, err := call(t, w, map[string]any{"path": path, "content": "package x\n"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "package x\n" {
		t.Fatalf("scratch file = %q", got)
	}
	if out, err := call(t, w, map[string]any{"path": path, "content": "package x\n"}); err != nil || !strings.Contains(out, "unchanged") {
		t.Fatalf("rewrite = %q, %v", out, err)
	}
}

func TestReadOnlyWritesScratchOnly(t *testing.T) {
	scratch := t.TempDir()
	tools := Default(Config{Scratch: scratch})
	for _, tl := range tools {
		if tl.Name() == "edit" && tl.Meta(nil).Offered {
			t.Error("edit offered in a read-only session")
		}
	}
	w := Write{files{scratch: scratch}}
	if _, err := call(t, w, map[string]any{"path": "a.txt", "content": "x"}); err != nil {
		t.Fatal(err)
	}
	if readFile(t, filepath.Join(scratch, "a.txt")) != "x" {
		t.Fatal("a relative path in a read-only session lands in scratch")
	}
	if _, err := call(t, w, map[string]any{"path": filepath.Join(t.TempDir(), "b.txt"), "content": "x"}); err == nil {
		t.Fatal("a read-only session wrote outside scratch")
	}
}

func TestEditRefusesEnvAndDisguisedGitPaths(t *testing.T) {
	f, root, _ := editSession(t)
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, ".git"), filepath.Join(root, "g")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{".env", "sub/.env.local", ".GIT/config", "g/hooks/pre-commit"} {
		if _, err := call(t, Write{f}, map[string]any{"path": path, "content": "x"}); err == nil {
			t.Errorf("write %s was allowed", path)
		}
	}
	if _, err := call(t, Write{f}, map[string]any{"path": "environment.go", "content": "x"}); err != nil {
		t.Errorf("write environment.go: %v", err)
	}
}

func TestWriteKeepsMixedLineEndings(t *testing.T) {
	f, root, _ := editSession(t)
	path := filepath.Join(root, "mixed.txt")
	writeFile(t, path, "one\r\ntwo\nthree\n")
	if _, err := call(t, Write{f}, map[string]any{"path": path, "content": "one\r\ntwo\nTHREE\n"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "one\r\ntwo\nTHREE\n" {
		t.Fatalf("file = %q; a mixed file is written as given", got)
	}
}

func TestWriteRefusesAFIFO(t *testing.T) {
	f, root, _ := editSession(t)
	path := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skip(err)
	}
	if _, err := call(t, Write{f}, map[string]any{"path": "pipe", "content": "x"}); err == nil {
		t.Fatal("write opened a FIFO")
	}
}

func TestWriteAcceptsTheResolvedLaunchDirectory(t *testing.T) {
	_, real, scratch := editSession(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	f := files{root: link, scratch: scratch}
	if _, err := call(t, Write{f}, map[string]any{"path": filepath.Join(real, "x"), "content": "x"}); err != nil {
		t.Fatalf("write through the resolved path: %v", err)
	}
}
