package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestSeatbelt checks the profile for real: it plans a launch and runs a shell
// probe under it, with and without --no-cwd. It needs macOS, and it is skipped
// when the suite itself already runs under a Seatbelt profile, which cannot be
// nested:
//
//	go test ./internal/sandbox -run TestSeatbelt -count=1 -v
func TestSeatbelt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS only")
	}
	if seatbeltConfined() {
		t.Skip("this suite already runs under a Seatbelt profile, which cannot be nested")
	}
	for _, c := range []struct {
		name     string
		noCwd    bool
		fromHome bool
		probe    string
	}{
		{name: "default", probe: probeDefault},
		{name: "no cwd", noCwd: true, probe: probeNoCwd},
		{name: "no cwd from home", noCwd: true, fromHome: true, probe: probeNoCwdHome},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)

			// The temporary folder is writable, so a home or a project inside it
			// would prove nothing about what is closed. /Users/Shared is outside it.
			root, err := os.MkdirTemp("/Users/Shared", "tau-seatbelt-")
			if err != nil {
				t.Skipf("no place outside the temporary folder for a home directory: %v", err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(root) })
			if root, err = filepath.EvalSymlinks(root); err != nil {
				t.Fatal(err)
			}
			f.home = filepath.Join(root, "home")
			f.cwd = filepath.Join(root, "project")
			putFile(t, filepath.Join(f.home, "home-file"), "the user's own file\n")
			putFile(t, filepath.Join(f.cwd, "notes.txt"), "project file\n")
			t.Setenv("HOME", f.home)
			launchDir := f.cwd
			if c.fromHome {
				launchDir = f.home
			}
			t.Chdir(launchDir)

			p, err := newLaunch(Options{NoCwd: c.noCwd}, f.binary)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"-p", p.profile(), "/bin/sh", "-eu", "-c", probeHelpers + c.probe, "probe",
				f.state, f.cwd, f.home}
			cmd := exec.Command(sandboxExec, args...)
			cmd.Dir = p.Dir
			cmd.Env = append(os.Environ(), p.Env...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("probe: %v\n%s", err, out)
			}
		})
	}
}

const probeHelpers = `
state=$1 cwd=$2 home=$3
blocked() {
    if "$@" 2>/dev/null; then
        echo "unexpectedly allowed: $*" >&2
        exit 1
    fi
}
`

const probeDefault = `
# The launch directory is read, never written.
test "$(pwd -P)" = "$cwd"
test -s notes.txt
ls >/dev/null
blocked sh -c 'printf changed >> notes.txt'
blocked rm notes.txt
blocked sh -c 'printf new > new-file'
blocked mkdir new-directory
# Writable places: the state directory with its scratch directories, /tmp, the
# temporary folder and the caches the host's tools share.
mkdir -p "$state/scratch/probe"
printf scratch > "$state/scratch/probe/file"
printf temp > /tmp/tau-integration-probe
rm /tmp/tau-integration-probe
printf temp > "$(mktemp)"
mkdir -p "$home/.cache/tau-probe" "$home/Library/Caches/tau-probe" "$home/go/pkg/mod/tau-probe"
# Everything else is not: the home directory, the programs in it and the root.
blocked sh -c 'printf changed >> "$1"' probe "$home/home-file"
blocked rm "$home/home-file"
blocked mkdir -p "$home/go/bin"
blocked mkdir -p "$home/.ssh"
blocked sh -c 'printf root > /tau-root-write'
# Reading elsewhere is not restricted.
test -s "$home/home-file"
`

const probeNoCwd = `
# tau starts in its state directory, and the launch directory's contents are
# hidden: neither its files nor its listing can be read.
test "$(pwd -P)" = "$state"
blocked cat "$cwd/notes.txt"
blocked ls "$cwd"
# Names and metadata stay visible, so a path can still be resolved.
test -e "$cwd/notes.txt"
# Scratch still works, and so does reading the rest of the machine.
mkdir -p "$state/scratch/probe"
printf scratch > "$state/scratch/probe/file"
test -s "$state/scratch/probe/file"
test -s "$home/home-file"
`

const probeNoCwdHome = `
# Launched from $HOME, the home directory is hidden but the caches in it are not.
blocked cat "$home/home-file"
blocked ls "$home"
mkdir -p "$home/.cache/tau-probe"
printf cache > "$home/.cache/tau-probe/file"
test -s "$home/.cache/tau-probe/file"
`
