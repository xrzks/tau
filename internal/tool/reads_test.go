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

// fileTools returns read, write and edit sharing one record, as Default wires
// them.
func fileTools() (Read, Write, Edit) {
	reads := NewReads()

	return Read{reads: reads}, Write{reads: reads}, Edit{reads: reads}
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
	_, w, _ := fileTools()
	path := editFile(t, "mine\n")

	err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"x"}`, path))
	if err == nil || !strings.Contains(err.Error(), "has not been read") {
		t.Fatalf("error = %v, want a refusal", err)
	}
	if fileString(t, path) != "mine\n" {
		t.Fatal("file overwritten")
	}
}

func TestWriteAfterReadAndAgain(t *testing.T) {
	r, w, _ := fileTools()
	path := editFile(t, "a\n")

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
	_, w, _ := fileTools()
	path := filepath.Join(t.TempDir(), "new.txt")

	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"x"}`, path)); err != nil {
		t.Fatalf("write new file: %v", err)
	}
}

func TestWriteAndEditRefuseAFileChangedSinceRead(t *testing.T) {
	r, w, e := fileTools()
	path := editFile(t, "a\n")

	if err := run(t, r, fmt.Sprintf(`{"path":%q}`, path)); err != nil {
		t.Fatal(err)
	}
	touch(t, path, "user\n")

	if err := run(t, w, fmt.Sprintf(`{"path":%q,"content":"b\n"}`, path)); err == nil || !strings.Contains(err.Error(), "changed since it was last read") {
		t.Fatalf("write error = %v, want a refusal", err)
	}
	if err := run(t, e, fmt.Sprintf(`{"path":%q,"edits":[{"old":"user","new":"b"}]}`, path)); err == nil || !strings.Contains(err.Error(), "changed since it was last read") {
		t.Fatalf("edit error = %v, want a refusal", err)
	}
	if fileString(t, path) != "user\n" {
		t.Fatal("file overwritten")
	}

	// Reading again clears the way.
	if err := run(t, r, fmt.Sprintf(`{"path":%q}`, path)); err != nil {
		t.Fatal(err)
	}
	if err := run(t, e, fmt.Sprintf(`{"path":%q,"edits":[{"old":"user","new":"b"}]}`, path)); err != nil {
		t.Fatalf("edit after reread: %v", err)
	}
}

// Exact matching guards edit, so a file never read may still be edited.
func TestEditWithoutRead(t *testing.T) {
	_, _, e := fileTools()
	path := editFile(t, "a\n")

	if err := run(t, e, fmt.Sprintf(`{"path":%q,"edits":[{"old":"a","new":"b"}]}`, path)); err != nil {
		t.Fatalf("edit: %v", err)
	}
}
