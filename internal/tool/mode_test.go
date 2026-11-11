package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBwrap puts a bwrap on PATH that records its arguments instead of running
// the command, so the test sees exactly what a read-only call spawns.
func fakeBwrap(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	log := filepath.Join(dir, "argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$0\" \"$@\" >\"$TAU_TEST_ARGV\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAU_TEST_ARGV", log)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	return log
}

func TestBashReadOnlySpawnsSandboxed(t *testing.T) {
	log := fakeBwrap(t)
	mode := NewMode(true)
	tool := Bash{mode: mode}

	mode.SetReadOnly(true)
	if _, err := tool.Run(context.Background(), []byte(`{"command":"echo hi"}`)); err != nil {
		t.Fatalf("bash: %v", err)
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("bwrap was not spawned: %v", err)
	}
	argv := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if filepath.Base(argv[0]) != "bwrap" {
		t.Fatalf("argv = %q, want bwrap first", argv)
	}
	if got, want := strings.Join(argv[1:4], " "), "--ro-bind / /"; got != want {
		t.Fatalf("argv = %q, want %q first", argv, want)
	}
	if got, want := strings.Join(argv[len(argv)-3:], " "), Shell()+" -c echo hi"; got != want {
		t.Fatalf("command = %q, want %q after the sandbox options", got, want)
	}
}

func TestBashWritableSpawnsTheShellDirectly(t *testing.T) {
	log := fakeBwrap(t)

	if _, err := (Bash{}).Run(context.Background(), []byte(`{"command":"echo hi"}`)); err != nil {
		t.Fatalf("bash: %v", err)
	}

	if data, err := os.ReadFile(log); err == nil {
		t.Fatalf("bwrap ran in write mode: %q", data)
	}
}

func TestSchemasWithholdWritingToolsInReadOnlyMode(t *testing.T) {
	mode := NewMode(true)
	names := func() string {
		var out []string
		for _, s := range Default(Config{Mode: mode}).Schemas() {
			out = append(out, s.Name)
		}

		return strings.Join(out, " ")
	}

	if got, want := names(), "read write edit bash "+searchTools(" ")+"search fetch"; got != want {
		t.Fatalf("schemas = %q, want %q", got, want)
	}

	mode.SetReadOnly(true)
	if got, want := names(), "read bash "+searchTools(" ")+"search fetch"; got != want {
		t.Fatalf("read-only schemas = %q, want %q", got, want)
	}
}

func TestWriteAndEditRefuseInReadOnlyMode(t *testing.T) {
	mode := NewMode(true)
	mode.SetReadOnly(true)

	path := filepath.Join(t.TempDir(), "file.txt")
	if _, err := (Write{mode: mode}).Run(context.Background(), []byte(`{"path":"`+path+`","content":"x"}`)); err == nil {
		t.Fatal("write succeeded in read-only mode")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("read-only write created the file")
	}

	if err := os.WriteFile(path, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Edit{mode: mode}).Run(context.Background(), []byte(`{"path":"`+path+`","edits":[{"old":"hello","new":"bye"}]}`)); err == nil {
		t.Fatal("edit succeeded in read-only mode")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "hello\n" {
		t.Fatalf("file = %q (%v), want it untouched", data, err)
	}
}
