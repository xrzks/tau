package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A CRLF checkout must be editable with the LF text read handed back.
func TestEditMatchesCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crlf.txt")
	if err := os.WriteFile(path, []byte("a\r\nb\r\nc\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	args := fmt.Sprintf(`{"path":%q,"old":"a\nb","new":"x\ny"}`, path)
	if _, err := (Edit{}).Run(context.Background(), []byte(args)); err != nil {
		t.Fatalf("edit: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "x\r\ny\r\nc\r\n"; string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}
