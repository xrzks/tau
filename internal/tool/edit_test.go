package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/change"
)

// editSession is a launch directory with a scratch directory beside it and the
// edit tools wired to one change set.
func editSession(t *testing.T, review Reviewer) (edits, string, string) {
	t.Helper()
	root, scratch := t.TempDir(), t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}

	return edits{changes: change.NewSet(root, scratch), review: review}, root, scratch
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

func staged(t *testing.T, e edits, path string) string {
	t.Helper()
	data, exists, err := e.changes.Content(path)
	if err != nil || !exists {
		t.Fatalf("content of %s: exists=%v err=%v", path, exists, err)
	}

	return string(data)
}

func TestEditStagesWithoutWriting(t *testing.T) {
	e, root, _ := editSession(t, nil)
	path := filepath.Join(root, "main.go")
	writeFile(t, path, "a := 1\nb := 1\n")

	if _, err := call(t, Edit{e}, map[string]any{"path": "main.go", "old": "1", "new": "2"}); err == nil || !strings.Contains(err.Error(), "occurs 2 times") {
		t.Fatalf("err = %v, want an ambiguity refusal", err)
	}
	out, err := call(t, Edit{e}, map[string]any{"path": "main.go", "old": "b := 1", "new": "b := 2"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Staged") {
		t.Fatalf("out = %q, want it to say the change is staged", out)
	}
	if got := staged(t, e, path); got != "a := 1\nb := 2\n" {
		t.Fatalf("staged = %q", got)
	}
	if data, _ := os.ReadFile(path); string(data) != "a := 1\nb := 1\n" {
		t.Fatal("edit wrote the file")
	}
}

func TestEditKeepsCRLF(t *testing.T) {
	e, root, _ := editSession(t, nil)
	path := filepath.Join(root, "win.txt")
	writeFile(t, path, "one\r\ntwo\r\n")
	if _, err := call(t, Edit{e}, map[string]any{"path": path, "old": "one\ntwo", "new": "uno\ndos"}); err != nil {
		t.Fatal(err)
	}
	if got := staged(t, e, path); got != "uno\r\ndos\r\n" {
		t.Fatalf("staged = %q", got)
	}
}

func TestEditHintsAtWhitespace(t *testing.T) {
	e, root, _ := editSession(t, nil)
	writeFile(t, filepath.Join(root, "f.go"), "\tif x {\n")
	_, err := call(t, Edit{e}, map[string]any{"path": "f.go", "old": "    if x {", "new": "if y {"})
	if err == nil || !strings.Contains(err.Error(), "whitespace") {
		t.Fatalf("err = %v, want the whitespace hint", err)
	}
}

func TestEditRefusesUnnamedOutsidePath(t *testing.T) {
	e, _, _ := editSession(t, nil)
	outside := filepath.Join(t.TempDir(), "x")
	writeFile(t, outside, "a")
	if _, err := call(t, Edit{e}, map[string]any{"path": outside, "old": "a", "new": "b"}); err == nil || !strings.Contains(err.Error(), "@") {
		t.Fatalf("err = %v, want a refusal that names @", err)
	}
	e.changes.Mention("@" + outside)
	if _, err := call(t, Edit{e}, map[string]any{"path": outside, "old": "a", "new": "b"}); err != nil {
		t.Fatal(err)
	}
}

func TestReplaceAcrossFiles(t *testing.T) {
	if rgPath() == "" {
		t.Skip("rg is not installed")
	}
	e, root, _ := editSession(t, nil)
	writeFile(t, filepath.Join(root, "a.go"), "foo()\nfoo()\n")
	writeFile(t, filepath.Join(root, "sub", "b.go"), "x := foo\n")
	writeFile(t, filepath.Join(root, "c.txt"), "foo\n")

	out, err := call(t, Replace{edits: e}, map[string]any{"find": "foo", "replace": "bar$1", "glob": "*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3 replacements in 2 files") {
		t.Fatalf("out = %q", out)
	}
	if got := staged(t, e, filepath.Join(root, "a.go")); got != "bar$1()\nbar$1()\n" {
		t.Fatalf("literal replacement expanded $1: %q", got)
	}
	if _, ok := e.changes.Get(filepath.Join(root, "c.txt")); ok {
		t.Fatal("glob did not exclude c.txt")
	}

	if _, err := call(t, Replace{edits: e}, map[string]any{"find": `bar\$1\(\)`, "replace": "baz()", "regex": true, "path": "a.go"}); err != nil {
		t.Fatal(err)
	}
	if got := staged(t, e, filepath.Join(root, "a.go")); got != "baz()\nbaz()\n" {
		t.Fatalf("a replace over a staged file = %q", got)
	}
	if _, err := call(t, Replace{edits: e}, map[string]any{"find": `(\w+) := bar\$1`, "replace": "${1} := qux", "regex": true}); err != nil {
		t.Fatal(err)
	}
	if got := staged(t, e, filepath.Join(root, "sub", "b.go")); got != "x := qux\n" {
		t.Fatalf("regex groups = %q", got)
	}
}

func TestWriteStagesProjectFilesAndWritesScratch(t *testing.T) {
	e, root, scratch := editSession(t, nil)
	w := Write{scratch: scratch, edits: e}

	if _, err := call(t, w, map[string]any{"path": "new.txt", "content": "hi\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err == nil {
		t.Fatal("write created a project file without approval")
	}
	if c, ok := e.changes.Get(filepath.Join(root, "new.txt")); !ok || c.Kind() != "A" {
		t.Fatalf("change = %+v, %v; want a staged creation", c, ok)
	}

	formatted := filepath.Join(scratch, "fmt.go")
	if _, err := call(t, w, map[string]any{"path": formatted, "content": "package x\n"}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(formatted); string(data) != "package x\n" {
		t.Fatal("scratch write did not land")
	}
	if _, err := call(t, w, map[string]any{"path": "x.go", "from": formatted}); err != nil {
		t.Fatal(err)
	}
	if got := staged(t, e, filepath.Join(root, "x.go")); got != "package x\n" {
		t.Fatalf("from = %q", got)
	}
}

func TestDeleteMoveAndReadSeeStaging(t *testing.T) {
	e, root, _ := editSession(t, nil)
	writeFile(t, filepath.Join(root, "old.txt"), "body\n")
	writeFile(t, filepath.Join(root, "gone.txt"), "x\n")

	if _, err := call(t, Move{e}, map[string]any{"from": "old.txt", "to": "new/name.txt"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, Delete{e}, map[string]any{"path": "gone.txt"}); err != nil {
		t.Fatal(err)
	}

	wd, _ := os.Getwd()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	r := Read{changes: e.changes}
	out, err := call(t, r, map[string]any{"path": "new/name.txt"})
	if err != nil || !strings.Contains(out, "pending change") || !strings.Contains(out, "body") {
		t.Fatalf("read of moved file = %q, %v", out, err)
	}
	if _, err := call(t, r, map[string]any{"path": "gone.txt"}); err == nil {
		t.Fatal("read of a file staged for removal succeeded")
	}
}

func TestEachReviewRunsAfterStaging(t *testing.T) {
	var got []string
	review := func(_ context.Context, paths []string) (string, error) {
		got = paths
		return "- f.txt: applied", nil
	}
	e, root, _ := editSession(t, review)
	writeFile(t, filepath.Join(root, "f.txt"), "a\n")

	if !(Edit{e}).Meta(nil).Unbounded {
		t.Fatal("a reviewed edit waits on the user, so it must not time out")
	}
	out, err := call(t, Edit{e}, map[string]any{"path": "f.txt", "old": "a", "new": "b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != filepath.Join(root, "f.txt") || !strings.Contains(out, "applied") {
		t.Fatalf("reviewed %v, out %q", got, out)
	}
}

func TestReadOnlyWithholdsEditTools(t *testing.T) {
	for _, tl := range Default(Config{Scratch: t.TempDir()}) {
		switch tl.Name() {
		case "edit", "replace", "delete", "move":
			if tl.Meta(nil).Offered {
				t.Errorf("%s offered in a read-only session", tl.Name())
			}
		}
	}
}
