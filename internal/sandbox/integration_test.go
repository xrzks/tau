package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPodman checks the mounts for real. It is opt-in because it needs a working
// rootless Podman and an already-built image:
//
//	TAU_SANDBOX_TEST_PODMAN=1 go test ./internal/sandbox -run TestPodman -count=1 -v
func TestPodman(t *testing.T) {
	if os.Getenv("TAU_SANDBOX_TEST_PODMAN") != "1" {
		t.Skip("set TAU_SANDBOX_TEST_PODMAN=1 with a usable local " + image + " image")
	}
	if _, err := exec.LookPath("podman"); err != nil {
		t.Fatalf("Podman explicitly requested but unavailable: %v", err)
	}
	for _, c := range bubbleCases {
		if !c.git {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c)
			t.Chdir(f.cwd)
			p, err := newLaunch(Options{}, f.binary)
			if err != nil {
				t.Fatal(err)
			}
			args := p.argv()
			imageAt := -1
			for i, arg := range args {
				if arg == image {
					imageAt = i

					break
				}
			}
			if imageAt < 0 {
				t.Fatal("image argument missing")
			}
			// Preserve the security and mount arguments, replace the entrypoint
			// with a probe. Podman reads -e NAME values from its own environment,
			// so name them explicitly before handing it the real one.
			run := append([]string{}, args[1:imageAt]...)
			for i := 0; i+1 < len(run); i++ {
				if run[i] == "-e" && !strings.Contains(run[i+1], "=") {
					run[i+1] += "=" + os.Getenv(run[i+1])
				}
			}
			run = append(run, "--entrypoint=/bin/sh", image, "-eu", "-c", probe, "probe",
				f.common, f.gitdir, f.state, f.secret, fmt.Sprint(c.nested), f.parent, f.root,
				filepath.Join(f.root, instructionName))
			cmd := exec.Command(args[0], run...)
			cmd.Dir = f.cwd
			cmd.Env = originalEnv
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("probe: %v\n%s", err, out)
			}
		})
	}
}

const probe = `
common=$1 gitdir=$2 state=$3 secret=$4 nested=$5 parent=$6 top=$7 guidance=$8
blocked() {
    if "$@" 2>/dev/null; then
        echo "unexpectedly allowed: $*" >&2
        exit 1
    fi
}
test -x /usr/local/bin/tau
blocked sh -c 'printf changed >> /usr/local/bin/tau'
blocked rm -f /usr/local/bin/tau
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
# Metadata that does not exist yet cannot be created either: the mount, not a
# list of protected paths, is what stops a hook or config being planted.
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
printf state > "$state/integration-probe"
printf temp > /tmp/taububble-integration-probe
test "$(stat -c %u "$HOME")" = "$(id -u)"
test "$(stat -c %g "$HOME")" = "$(id -g)"
test "$(stat -c %a "$HOME")" = 755
printf home > "$HOME/integration-probe"
blocked sh -c 'printf root > /taububble-root-write'
# A non-root process cannot write / even without --read-only; check the
# kernel's actual mount flags rather than trusting that permission failure.
awk '$5 == "/" { print $6 }' /proc/self/mountinfo | grep -Eq '(^|,)ro(,|$)'
grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
grep -Eq '^CapEff:[[:space:]]+0+$' /proc/self/status
# /dev/null bind masks are character devices, not regular files.
test -e .env
test -r .env
test "$(wc -c < .env)" -eq 0
test -e .env.local
test -r .env.local
test "$(wc -c < .env.local)" -eq 0
test -s .env.example
test -s .env.sample
test -s .env.template
test ! -e "$secret"
if [ "$nested" = true ]; then
    test ! -e "$parent"
    # Ancestor guidance loads inside, and only that one ancestor file.
    test -s "$guidance"
    blocked sh -c 'printf changed >> "$1"' probe "$guidance"
fi
`
