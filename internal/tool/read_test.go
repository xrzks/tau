package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLines(t *testing.T, name string, n int) string { //nolint:unparam // name kept for readable call sites
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	var b strings.Builder
	for i := 1; i <= n; i++ {
		_, _ = fmt.Fprintf(&b, "line %d\n", i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func read(t *testing.T, args string) string {
	t.Helper()

	res, err := (Read{}).Run(context.Background(), []byte(args))
	out := res.Text
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	return out
}

func TestReadPagedWindow(t *testing.T) {
	path := writeLines(t, "file.txt", 100)

	out := read(t, `{"path":"`+path+`","offset":40,"limit":3}`)
	if want := "40\tline 40\n41\tline 41\n42\tline 42\n[tau: showing lines 40-42; use offset=43 for more]\n"; out != want {
		t.Fatalf("read = %q, want %q", out, want)
	}

	out = read(t, `{"path":"`+path+`","offset":98,"limit":3}`)
	if want := "98\tline 98\n99\tline 99\n100\tline 100\n"; out != want {
		t.Fatalf("read = %q, want %q", out, want)
	}
}

func TestReadStripsCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "crlf.txt")
	if err := os.WriteFile(path, []byte("a\r\nb\r\nc\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := read(t, fmt.Sprintf(`{"path":%q}`, path))
	if want := "1\ta\n2\tb\n3\tc\n"; out != want {
		t.Fatalf("read = %q, want %q", out, want)
	}
}

func TestReadCapsLinesAndPointsAtNextOffset(t *testing.T) {
	path := writeLines(t, "file.txt", maxReadLines+50)

	out := read(t, `{"path":"`+path+`"}`)
	if got := strings.Count(out, "\n"); got != maxReadLines+1 {
		t.Fatalf("read returned %d lines, want %d plus a marker", got, maxReadLines)
	}
	if !strings.Contains(out, fmt.Sprintf("use offset=%d for more", maxReadLines+1)) {
		t.Fatalf("read did not point at the next offset: %q", out[:200])
	}

	out = read(t, fmt.Sprintf(`{"path":%q,"offset":%d}`, path, maxReadLines+1))
	if strings.Contains(out, "for more") {
		t.Fatalf("last window still claimed more lines: %q", out)
	}
	if !strings.Contains(out, "\tline 2050\n") {
		t.Fatalf("last window = %q, want line 2050", out)
	}
}

func TestReadClampsLimit(t *testing.T) {
	path := writeLines(t, "file.txt", maxReadLines+10)

	out := read(t, `{"path":"`+path+`","limit":100000}`)
	if got := strings.Count(out, "\n"); got != maxReadLines+1 {
		t.Fatalf("read returned %d lines, want %d plus a marker", got, maxReadLines)
	}
}

func TestReadRejectsOversizeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "large.log")
	line := strings.Repeat("x", 99) + "\n"
	content := strings.Repeat(line, (maxFileBytes/len(line))+100)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := (Read{}).Run(context.Background(), []byte(fmt.Sprintf(`{"path":%q,"limit":2}`, path)))
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("error = %v, want a byte-limit error", err)
	}
}

func TestReadRejectsBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bin.dat")
	if err := os.WriteFile(path, []byte("a\x00b"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := (Read{}).Run(context.Background(), []byte(fmt.Sprintf(`{"path":%q}`, path)))
	if err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("error = %v, want a binary error", err)
	}
}

func TestReadOffsetPastEOFReportsLength(t *testing.T) {
	path := writeLines(t, "file.txt", 3)

	out := read(t, `{"path":"`+path+`","offset":10}`)
	if want := fmt.Sprintf("[tau: %s has 3 lines; offset=10 is past the end]\n", path); out != want {
		t.Fatalf("read = %q, want %q", out, want)
	}
}

// One huge line is cut and marked, so it cannot fill the output on its own.
func TestReadCutsLongLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "min.js")
	long := strings.Repeat("x", 10000)
	if err := os.WriteFile(path, []byte("short\n"+long+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := read(t, fmt.Sprintf(`{"path":%q}`, path))
	lines := strings.Split(out, "\n")
	if lines[0] != "1\tshort" {
		t.Fatalf("first line = %q", lines[0])
	}
	if len(lines[1]) > maxReadLineBytes+100 || !strings.HasSuffix(lines[1], "[tau: line cut at 2000 of 10000 bytes]") {
		t.Fatalf("long line = %d bytes ending %q, want it cut and marked", len(lines[1]), lines[1][max(0, len(lines[1])-60):])
	}
}
