package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// raycastHost points hostOS at macOS for one test and restores it afterwards.
func raycastHost(t *testing.T, goos string) {
	t.Helper()
	saved := hostOS
	hostOS = goos
	t.Cleanup(func() { hostOS = saved })
}

type raycastFixture struct {
	home, work, state, binary, clipboard string
}

// newRaycastFixture builds an isolated launch: a home, a project outside it, a
// state directory and the clipboard path beneath home.
func newRaycastFixture(t *testing.T) raycastFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := raycastFixture{
		home:      filepath.Join(base, "home"),
		work:      filepath.Join(base, "project with spaces"),
		state:     filepath.Join(base, "state", "tau"),
		binary:    filepath.Join(base, "bin", "tau-linux"),
		clipboard: filepath.Join(base, "home", raycastClipboard),
	}
	for _, dir := range []string{f.home, f.work, f.state, filepath.Dir(f.binary)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, f.binary, "companion\n")
	if err := os.Chmod(f.binary, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_STATE_HOME", filepath.Dir(f.state))
	t.Setenv("TAU_SANDBOX_ARGS", "")

	return f
}

func (f raycastFixture) plan(t *testing.T) *launch {
	t.Helper()
	p, err := newLaunch(Options{Scratch: f.work}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}

	return p
}

// mountFor returns the planned mount at dst.
func mountFor(p *launch, dst string) (mount, bool) {
	for _, m := range p.Mounts {
		if m.dst == dst {
			return m, true
		}
	}

	return mount{}, false
}

func TestRaycastClipboardIsMountedReadOnly(t *testing.T) {
	raycastHost(t, "darwin")
	f := newRaycastFixture(t)
	if err := os.MkdirAll(f.clipboard, 0o755); err != nil {
		t.Fatal(err)
	}

	p := f.plan(t)
	m, ok := mountFor(p, f.clipboard)
	if !ok {
		t.Fatalf("mounts = %+v, want the clipboard at %s", p.Mounts, f.clipboard)
	}
	if m.src != f.clipboard || !m.ro {
		t.Fatalf("mount = %+v, want the same path read-only", m)
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings = %v", p.Warnings)
	}

	// The path keeps its spaces as one argv element, and the read-only bind
	// comes after the home tmpfs it nests under.
	argv := p.argv()
	index := -1
	for i, arg := range argv {
		if arg == "type=bind,src="+f.clipboard+",dst="+f.clipboard+",ro" {
			index = i
		}
	}
	if index < 0 {
		t.Fatalf("argv = %v, want the clipboard bind", argv)
	}
	home := -1
	for i, arg := range argv {
		if strings.Contains(arg, "dst="+p.Home) && strings.HasPrefix(arg, "type=tmpfs") {
			home = i
		}
	}
	if home < 0 || home > index {
		t.Fatalf("home tmpfs at %d, clipboard at %d: want the parent first", home, index)
	}
	if cmd := p.command(); !strings.Contains(cmd, "'type=bind,src="+f.clipboard+",dst=") {
		t.Fatalf("dry-run command does not quote the clipboard path: %s", cmd)
	}
}

func TestMissingRaycastClipboardIsSilent(t *testing.T) {
	raycastHost(t, "darwin")
	f := newRaycastFixture(t)

	p := f.plan(t)
	if _, ok := mountFor(p, f.clipboard); ok {
		t.Fatal("an absent clipboard was mounted")
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings = %v, want silence", p.Warnings)
	}
	if _, err := os.Stat(f.clipboard); !os.IsNotExist(err) {
		t.Fatal("planning created the clipboard directory")
	}
}

func TestRaycastClipboardProblemsWarnAndSkip(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, f raycastFixture)
		want  string
	}{
		{
			name: "not a directory",
			setup: func(t *testing.T, f raycastFixture) {
				putFile(t, f.clipboard, "file\n")
			},
			want: "not a directory",
		},
		{
			name: "symlinked component",
			setup: func(t *testing.T, f raycastFixture) {
				real := filepath.Join(filepath.Dir(f.home), "elsewhere")
				if err := os.MkdirAll(real, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, filepath.Join(f.home, "Library")); err != nil {
					t.Skipf("symlink: %v", err)
				}
			},
			want: "symlinked path component",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raycastHost(t, "darwin")
			f := newRaycastFixture(t)
			tc.setup(t, f)

			p := f.plan(t)
			if _, ok := mountFor(p, f.clipboard); ok {
				t.Fatal("an unusable clipboard was mounted")
			}
			if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], tc.want) {
				t.Fatalf("warnings = %v, want %q", p.Warnings, tc.want)
			}
			var out strings.Builder
			p.reportWarnings(&out)
			if !strings.Contains(out.String(), tc.want) || !strings.HasPrefix(out.String(), "tau: ") {
				t.Fatalf("reported warnings = %q", out.String())
			}
		})
	}
}

func TestRaycastClipboardRefusesWritableOverlap(t *testing.T) {
	t.Run("workdir inside", func(t *testing.T) {
		raycastHost(t, "darwin")
		f := newRaycastFixture(t)
		if err := os.MkdirAll(f.clipboard, 0o755); err != nil {
			t.Fatal(err)
		}
		f.work = filepath.Join(f.clipboard, "project")
		if err := os.MkdirAll(f.work, 0o755); err != nil {
			t.Fatal(err)
		}

		_, err := newLaunch(Options{Scratch: f.work}, f.binary)
		if err == nil || !strings.Contains(err.Error(), "inside the Raycast clipboard") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("state inside", func(t *testing.T) {
		raycastHost(t, "darwin")
		f := newRaycastFixture(t)
		if err := os.MkdirAll(f.clipboard, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_STATE_HOME", f.clipboard)

		_, err := newLaunch(Options{Scratch: f.work}, f.binary)
		if err == nil || !strings.Contains(err.Error(), "state directory") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestAncestorWorkdirKeepsTheNestedMount(t *testing.T) {
	raycastHost(t, "darwin")
	f := newRaycastFixture(t)
	if err := os.MkdirAll(f.clipboard, 0o755); err != nil {
		t.Fatal(err)
	}
	f.work = filepath.Dir(f.clipboard)
	if err := os.MkdirAll(f.work, 0o755); err != nil {
		t.Fatal(err)
	}

	p := f.plan(t)
	if m, ok := mountFor(p, f.work); !ok || m.ro {
		t.Fatalf("ancestor workdir mount = %+v, %v", m, ok)
	}
	if m, ok := mountFor(p, f.clipboard); !ok || !m.ro {
		t.Fatalf("nested clipboard mount = %+v, %v", m, ok)
	}
}

func TestRaycastMountIsMacOSOnly(t *testing.T) {
	raycastHost(t, "linux")
	f := newRaycastFixture(t)
	if err := os.MkdirAll(f.clipboard, 0o755); err != nil {
		t.Fatal(err)
	}

	p := f.plan(t)
	if _, ok := mountFor(p, f.clipboard); ok {
		t.Fatal("the clipboard was mounted on a non-macOS host")
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings = %v", p.Warnings)
	}
}

func TestMountCollisionsKeepTheStrongerMode(t *testing.T) {
	p := &launch{mounted: make(map[string]bool)}
	if err := p.addMount("/work", "/d", false); err != nil {
		t.Fatal(err)
	}
	if err := p.addMount("/secret", "/d", true); err == nil {
		t.Fatal("a read-only request was dropped in favor of a writable mount")
	}
	if len(p.Mounts) != 1 || p.Mounts[0].ro {
		t.Fatalf("mounts = %+v", p.Mounts)
	}

	q := &launch{mounted: make(map[string]bool)}
	if err := q.addMount("/secret", "/d", true); err != nil {
		t.Fatal(err)
	}
	if err := q.addMount("/work", "/d", false); err != nil {
		t.Fatalf("a writable duplicate errored: %v", err)
	}
	if len(q.Mounts) != 1 || !q.Mounts[0].ro {
		t.Fatalf("mounts = %+v, want the read-only one kept", q.Mounts)
	}
}
