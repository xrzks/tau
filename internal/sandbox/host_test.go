package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxBinaryIsBesideExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	// Neither a different working directory nor obsolete source settings
	// influence the companion path.
	t.Chdir(t.TempDir())
	t.Setenv("TAU_SANDBOX_SRC", t.TempDir())
	got, err := linuxBinary()
	if want := filepath.Join(filepath.Dir(exe), "tau-linux"); err != nil || got != want {
		t.Fatalf("linuxBinary() = %q, %v; want %q", got, err, want)
	}
}

func executable(t *testing.T, path, content string) {
	t.Helper()
	putFile(t, path, content)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareChecksOnlyPrerequisites(t *testing.T) {
	for _, tc := range []struct {
		name, binary, podman, want string
	}{
		{name: "missing companion", want: "just build"},
		{name: "non executable companion", binary: "file", want: "just build"},
		{name: "directory companion", binary: "directory", want: "just build"},
		{name: "missing Podman", binary: "executable", want: noPodman},
		{name: "missing image", binary: "executable", podman: "exit 1", want: "just sandbox-image"},
		{name: "ready", binary: "executable", podman: "exit 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "tau-linux")
			switch tc.binary {
			case "file":
				putFile(t, binary, "not executable")
			case "directory":
				if err := os.Mkdir(binary, 0o755); err != nil {
					t.Fatal(err)
				}
			case "executable":
				executable(t, binary, "companion fixture")
			}
			// No Go or just on PATH. Podman is allowed only an image-existence
			// check; attempts to build, pull or launch fail this test.
			t.Setenv("PATH", dir)
			log := filepath.Join(dir, "podman.log")
			if tc.podman != "" {
				t.Setenv("PODMAN_LOG", log)
				executable(t, filepath.Join(dir, "podman"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PODMAN_LOG\"\n"+tc.podman+"\n")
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
			if tc.podman != "" {
				got, err := os.ReadFile(log)
				if want := "image exists " + image + "\n"; err != nil || string(got) != want {
					t.Fatalf("Podman calls = %q, %v; want %q", got, err, want)
				}
			}
		})
	}
}

func TestScratchDoesNotMountLaunchDirectory(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "non git"})
	t.Chdir(f.cwd)
	scratch := filepath.Join(f.base, "scratch")
	p, err := newLaunch(Options{Scratch: scratch}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	mounts := bubbleMounts(t, p.argv())
	if _, ok := mounts[f.cwd]; ok {
		t.Fatal("scratch launch exposed the original working directory")
	}
	if m := mounts[scratch]; m.src != scratch || m.ro {
		t.Fatalf("scratch mount = %+v, want writable %s", m, scratch)
	}
}
