package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestSeatbelt checks the profile for real: it plans a launch for each Git
// layout and runs a shell probe under it. It needs macOS, and it is skipped when
// the suite itself already runs under a Seatbelt profile, which cannot be nested:
//
//	go test ./internal/sandbox -run TestSeatbelt -count=1 -v
func TestSeatbelt(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt is macOS only")
	}
	if seatbeltConfined() {
		t.Skip("this suite already runs under a Seatbelt profile, which cannot be nested")
	}
	for _, c := range bubbleCases {
		if !c.git {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c)
			clearSandboxEnv(t)
			t.Chdir(f.cwd)

			// The temporary folder is writable, so a home inside it would prove
			// nothing about what is closed. /Users/Shared is outside it.
			home, err := os.MkdirTemp("/Users/Shared", "tau-seatbelt-")
			if err != nil {
				t.Skipf("no place outside the temporary folder for a home directory: %v", err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(home) })
			if home, err = filepath.EvalSymlinks(home); err != nil {
				t.Fatal(err)
			}
			f.home = home
			t.Setenv("HOME", home)

			p, err := newLaunch(Options{}, f.binary)
			if err != nil {
				t.Fatal(err)
			}
			putFile(t, filepath.Join(f.home, "home-file"), "the user's own file\n")
			args := []string{"-p", p.profile(), "/bin/sh", "-eu", "-c", probe, "probe",
				f.common, f.gitdir, f.state, f.root, f.home}
			cmd := exec.Command(sandboxExec, args...)
			cmd.Dir = f.cwd
			cmd.Env = append(os.Environ(), p.Env...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("probe: %v\n%s", err, out)
			}
		})
	}
}

const probe = `
common=$1 gitdir=$2 state=$3 top=$4 home=$5
blocked() {
    if "$@" 2>/dev/null; then
        echo "unexpectedly allowed: $*" >&2
        exit 1
    fi
}
for file in "$common/config" "$common/config.worktree" "$gitdir/config.worktree" "$common/worktrees/sibling/config.worktree" "$common/hooks/pre-commit"; do
    test -f "$file"
    test -r "$file"
    blocked sh -c 'printf changed >> "$1"' probe "$file"
    blocked rm -f "$file"
done
if [ -f "$top/.git" ]; then
    blocked sh -c 'printf changed >> "$1"' probe "$top/.git"
    blocked rm -f "$top/.git"
fi
blocked sh -c 'printf hook > "$1/new-hook"' probe "$common/hooks"
blocked mv "$common/hooks" "$common/hooks-replaced"
# Metadata that does not exist yet cannot be created either: the rule, not a
# list of protected paths, is what stops it being written.
blocked mkdir "$common/refs/new-directory"
blocked mkdir "$top/.git/new-directory"
printf replacement > replacement-config
blocked mv replacement-config "$common/config"
# The read path the agent and the file picker use still works, but staging
# gives up at the read-only index.
test "$(git rev-parse --show-toplevel)" = "$top"
test "$(git rev-parse --absolute-git-dir)" = "$gitdir"
git status --short >/dev/null
git ls-files >/dev/null
printf project > integration-probe
blocked git add -- integration-probe
test ! -e "$gitdir/index"
# Writable places: the project, the state directory, /tmp, the temporary folder
# and the caches the host's tools share.
printf state > "$state/integration-probe"
printf temp > /tmp/tau-integration-probe
rm /tmp/tau-integration-probe
printf temp > "$(mktemp)"
mkdir -p "$home/.cache/tau-probe" "$home/Library/Caches/tau-probe" "$home/go/pkg/mod/tau-probe"
# Everything else is not: the home directory, the programs in it and the root.
blocked sh -c 'printf changed >> "$1"' probe "$home/home-file"
blocked rm "$home/home-file"
blocked sh -c 'printf new > "$1/integration-probe"' probe "$home"
# A cache's parents can be created on a fresh machine but not moved or removed.
blocked mv "$home/go" /tmp/tau-integration-moved
blocked rmdir "$home/Library/Caches"
blocked mkdir -p "$home/go/bin"
blocked mkdir -p "$home/.ssh"
blocked sh -c 'printf root > /tau-root-write'
# Reading is not restricted, including secrets: the sandbox guards writes only.
test -s "$home/home-file"
# .env files can be read but not changed or removed; examples are not secrets.
test -s .env
blocked sh -c 'printf changed >> .env'
blocked rm .env.local
printf changed >> .env.example
`
