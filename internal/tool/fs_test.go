package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteRejectsOversizeContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.txt")
	content := strings.Repeat("a", maxFileBytes+1)
	args, err := json.Marshal(writeArgs{Path: path, Content: &content})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := (Write{scratch: filepath.Dir(path)}).Run(context.Background(), args); err == nil {
		t.Fatal("write accepted content over the size limit")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("oversize write created the file")
	}
}

func TestWriteFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	content := "new"
	args, err := json.Marshal(writeArgs{Path: link, Content: &content})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Write{scratch: dir}).Run(context.Background(), args); err != nil {
		t.Fatalf("write: %v", err)
	}

	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link = %v, err = %v; want the symlink kept", fi, err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("target = %q, want %q", data, content)
	}
}

func TestWriteStaysInScratch(t *testing.T) {
	scratch := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	w := Write{scratch: scratch, reads: NewReads()}

	for _, path := range []string{outside, "../escape.txt", scratch, filepath.Join(scratch, "..", "sibling.txt")} {
		args := fmt.Sprintf(`{"path":%q,"content":"x"}`, path)
		if _, err := w.Run(context.Background(), []byte(args)); err == nil || !strings.Contains(err.Error(), "outside the scratch directory") {
			t.Errorf("write %s: error = %v, want a refusal", path, err)
		}
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("write created a file outside scratch")
	}

	// A relative path lands in scratch.
	if _, err := w.Run(context.Background(), []byte(`{"path":"sub/plot.py","content":"print(1)\n"}`)); err != nil {
		t.Fatalf("write relative: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(scratch, "sub", "plot.py")); err != nil || string(data) != "print(1)\n" {
		t.Fatalf("scratch file = %q, %v", data, err)
	}

	if (Write{}).Meta(nil).Offered {
		t.Fatal("write offered without a scratch directory")
	}
}
