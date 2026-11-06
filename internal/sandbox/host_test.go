package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecutableIsTheRunningProgram(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	// The working directory and obsolete settings do not influence the path.
	t.Chdir(t.TempDir())
	t.Setenv("TAU_SANDBOX_SRC", t.TempDir())
	if got, err := executable(); err != nil || got != exe {
		t.Fatalf("executable() = %q, %v; want %q", got, err, exe)
	}
}

func putExecutable(t *testing.T, path, content string) {
	t.Helper()
	putFile(t, path, content)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareChecksOnlyPrerequisites(t *testing.T) {
	for _, tc := range []struct {
		name, binary, want string
	}{
		{name: "missing executable", want: "is missing or not executable"},
		{name: "non executable file", binary: "file", want: "is missing or not executable"},
		{name: "directory", binary: "directory", want: "is missing or not executable"},
		{name: "ready", binary: "executable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "tau")
			switch tc.binary {
			case "file":
				putFile(t, binary, "not executable")
			case "directory":
				if err := os.Mkdir(binary, 0o755); err != nil {
					t.Fatal(err)
				}
			case "executable":
				putExecutable(t, binary, "tau fixture")
			}
			p := launch{Binary: binary}
			err := p.prepare()
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("prepare() = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestScratchIsWritableInPlaceOfTheLaunchDirectory(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "non git"})
	t.Chdir(f.cwd)
	scratch := filepath.Join(f.base, "scratch")
	p, err := newLaunch(Options{Scratch: scratch}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if has(p.Writable, f.cwd) {
		t.Fatal("scratch launch left the original working directory writable")
	}
	if !has(p.Writable, scratch) {
		t.Fatalf("writable = %v, want %s", p.Writable, scratch)
	}
}
