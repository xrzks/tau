package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A CRLF checkout must survive a read-then-write round trip with LF content.
func TestWriteKeepsCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crlf.txt")
	if err := os.WriteFile(path, []byte("a\r\nb\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	args := fmt.Sprintf(`{"path":%q,"content":"x\ny\n"}`, path)
	if _, err := (Write{scratch: filepath.Dir(path)}).Run(context.Background(), []byte(args)); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "x\r\ny\r\n"; string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

func TestWriteNewFileIsLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.txt")

	args := fmt.Sprintf(`{"path":%q,"content":"x\ny\n"}`, path)
	if _, err := (Write{scratch: filepath.Dir(path)}).Run(context.Background(), []byte(args)); err != nil {
		t.Fatalf("write: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "x\ny\n"; string(got) != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}
