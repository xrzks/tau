package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditRejectsOversizeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.txt")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, maxFileBytes+1); err != nil {
		t.Fatal(err)
	}

	_, err := (Edit{}).Run(context.Background(), []byte(`{"path":"`+path+`","edits":[{"old":"x","new":"y"}]}`))
	if err == nil {
		t.Fatal("edit accepted a file over the size limit")
	}
	if !strings.Contains(err.Error(), "limit") {
		t.Fatalf("error = %v, want a size-limit error", err)
	}
}

func TestWriteRejectsOversizeContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.txt")
	content := strings.Repeat("a", maxFileBytes+1)
	args, err := json.Marshal(writeArgs{Path: path, Content: &content})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := (Write{}).Run(context.Background(), args); err == nil {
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
	if _, err := (Write{}).Run(context.Background(), args); err != nil {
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
