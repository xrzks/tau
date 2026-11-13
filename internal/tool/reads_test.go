package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fileTools returns read and write sharing one record, as Default wires them,
// with write confined to a fresh scratch directory.
func fileTools(t *testing.T) (Read, Write, string) {
	t.Helper()
	reads := NewReads()
	scratch := t.TempDir()

	return Read{reads: reads}, Write{scratch: scratch, reads: reads}, scratch
}

// scratchFile puts a file with content in dir.
func scratchFile(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func fileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func run(t *testing.T, tl Tool, args string) error {
	t.Helper()

	_, err := tl.Run(context.Background(), []byte(args))

	return err
}

// touch rewrites a file the way an editor would, with a later mtime.
func touch(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

func TestWriteRefusesAFileNeverRead(t *testing.T) {
	_, w, scratch := fileTools(t)
	path := scratchFile(t, scratch, "mine\n")

	err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"x"}`, path))
	if err == nil || !strings.Contains(err.Error(), "has not been read") {
		t.Fatalf("error = %v, want a refusal", err)
	}
	if fileString(t, path) != "mine\n" {
		t.Fatal("file overwritten")
	}
}

func TestWriteAfterReadAndAgain(t *testing.T) {
	r, w, scratch := fileTools(t)
	path := scratchFile(t, scratch, "a\n")

	if err := run(t, r, fmt.Sprintf(`{"path":%q}`, path)); err != nil {
		t.Fatal(err)
	}
	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"b\n"}`, path)); err != nil {
		t.Fatalf("write after read: %v", err)
	}
	// The model's own write is the version it knows, so a second write needs
	// no second read.
	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"c\n"}`, path)); err != nil {
		t.Fatalf("second write: %v", err)
	}
}

func TestWriteCreatesWithoutRead(t *testing.T) {
	_, w, scratch := fileTools(t)
	path := filepath.Join(scratch, "new.txt")

	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"x"}`, path)); err != nil {
		t.Fatalf("write new file: %v", err)
	}
}

func TestWriteRefusesAFileChangedSinceRead(t *testing.T) {
	r, w, scratch := fileTools(t)
	path := scratchFile(t, scratch, "a\n")

	if err := run(t, r, fmt.Sprintf(`{"path":%q}`, path)); err != nil {
		t.Fatal(err)
	}
	touch(t, path, "user\n")

	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"b\n"}`, path)); err == nil || !strings.Contains(err.Error(), "changed since it was last read") {
		t.Fatalf("write error = %v, want a refusal", err)
	}
	if fileString(t, path) != "user\n" {
		t.Fatal("file overwritten")
	}

	// Reading again clears the way.
	if err := run(t, r, fmt.Sprintf(`{"path":%q}`, path)); err != nil {
		t.Fatal(err)
	}
	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"b\n"}`, path)); err != nil {
		t.Fatalf("write after reread: %v", err)
	}
}
