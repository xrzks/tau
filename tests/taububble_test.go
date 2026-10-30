package launcher_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const bubbleImage = "localhost/taububble:latest"

type bubbleCase struct {
	name   string
	linked bool
	nested bool
}

var bubbleCases = []bubbleCase{
	{name: "ordinary root"},
	{name: "ordinary nested", nested: true},
	{name: "linked root", linked: true},
	{name: "linked nested", linked: true, nested: true},
}

type bubbleFixture struct {
	base, root, cwd, common, gitdir, home, state, tmp, secret, parent string
	env                                                               []string
	protected                                                         map[string][]byte
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func newBubbleFixture(t *testing.T, c bubbleCase, gitRepo bool) *bubbleFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &bubbleFixture{base: base, protected: make(map[string][]byte)}
	f.root = filepath.Join(base, "project with spaces")
	f.cwd = f.root
	if c.nested {
		f.cwd = filepath.Join(f.root, "nested directory")
	}
	f.home = filepath.Join(base, "isolated home")
	f.state = filepath.Join(base, "isolated state", "tau")
	f.tmp = filepath.Join(base, "isolated tmp")
	for _, dir := range []string{f.cwd, f.home, f.state, f.tmp} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	// An allowlist deliberately excludes ambient Git, tmux, launcher knobs,
	// credentials, and the caller's HOME and XDG settings.
	f.env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.home,
		"XDG_STATE_HOME=" + filepath.Dir(f.state), "TMPDIR=" + f.tmp,
		"LANG=C", "LC_ALL=C", "TERM=dumb", "GIT_CONFIG_NOSYSTEM=1"}
	f.secret = filepath.Join(base, "unrelated sibling", "secret")
	f.parent = filepath.Join(f.root, "parent-working-secret")
	putFile(t, f.secret, "not available in container\n")
	putFile(t, f.parent, "parent working file\n")
	for _, name := range []string{".env", ".env.local", ".env.example", ".env.sample", ".env.template"} {
		putFile(t, filepath.Join(f.cwd, name), "fixture secret\n")
	}
	if !gitRepo {
		return f
	}
	f.common = filepath.Join(f.root, ".git")
	f.gitdir = f.common
	if c.linked {
		f.common = filepath.Join(base, "main checkout", ".git")
		f.gitdir = filepath.Join(f.common, "worktrees", "linked checkout")
	}
	for _, dir := range []string{filepath.Join(f.common, "objects"), filepath.Join(f.common, "refs", "heads"), f.gitdir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	protect := func(path, content string) {
		putFile(t, path, content)
		f.protected[path] = []byte(content)
	}
	putFile(t, filepath.Join(f.common, "HEAD"), "ref: refs/heads/main\n")
	protect(filepath.Join(f.common, "config"), "[core]\n\trepositoryformatversion = 1\n\tbare = false\n[extensions]\n\tworktreeConfig = true\n")
	protect(filepath.Join(f.common, "hooks", "pre-commit"), "#!/bin/sh\nexit 0\n")
	protect(filepath.Join(f.common, "config.worktree"), "[core]\n\tlogallrefupdates = true\n")
	protect(filepath.Join(f.common, "worktrees", "sibling", "config.worktree"), "[core]\n\tlogallrefupdates = true\n")
	if c.linked {
		pointer := f.gitdir
		if c.nested {
			// Git permits relative gitdir pointers as well as absolute ones.
			pointer, err = filepath.Rel(f.root, f.gitdir)
			if err != nil {
				t.Fatal(err)
			}
		}
		protect(filepath.Join(f.root, ".git"), "gitdir: "+pointer+"\n")
		putFile(t, filepath.Join(f.gitdir, "HEAD"), "ref: refs/heads/main\n")
		putFile(t, filepath.Join(f.gitdir, "commondir"), "../..\n")
		putFile(t, filepath.Join(f.gitdir, "gitdir"), filepath.Join(f.root, ".git")+"\n")
		protect(filepath.Join(f.gitdir, "config.worktree"), "[core]\n\tlogallrefupdates = true\n")
	}
	// Validate the hand-built layout using read-only Git commands only.
	for _, check := range []struct{ flag, want string }{
		{"--absolute-git-dir", f.gitdir}, {"--show-toplevel", f.root},
	} {
		out := runBubbleCommand(t, f.cwd, f.env, "git", "rev-parse", check.flag)
		if strings.TrimSpace(string(out)) != check.want {
			t.Fatalf("git %s = %q, want %q", check.flag, out, check.want)
		}
	}
	t.Cleanup(func() {
		for path, want := range f.protected {
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("protected host file changed: %s: %v; got %q", path, err, got)
			}
		}
	})
	return f
}

func runBubbleCommand(t *testing.T, cwd string, env []string, name string, args ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = cwd, env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v (context: %v)\n%s", name, args, err, ctx.Err(), out)
	}
	return out
}

func bubbleLauncher(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate tests")
	}
	return filepath.Join(filepath.Dir(file), "..", "taububble")
}

// tauBinary is the host-built binary the launcher mounts as the container's
// entrypoint.
func tauBinary(t *testing.T) string {
	t.Helper()
	return filepath.Join(filepath.Dir(bubbleLauncher(t)), ".taububble", "tau-linux")
}

func dryBubble(t *testing.T, f *bubbleFixture) []string {
	t.Helper()
	bin := filepath.Join(f.base, "fake bin")
	sentinel := filepath.Join(f.base, "podman was called")
	putFile(t, filepath.Join(bin, "podman"), "#!/bin/sh\nprintf called > \"$PODMAN_SENTINEL\"\nexit 97\n")
	if err := os.Chmod(filepath.Join(bin, "podman"), 0755); err != nil {
		t.Fatal(err)
	}
	env := append(append([]string{}, f.env...), "PATH="+bin+":"+os.Getenv("PATH"), "PODMAN_SENTINEL="+sentinel, "TAUBUBBLE_DRYRUN=1")
	out := runBubbleCommand(t, f.cwd, env, "bash", bubbleLauncher(t), "--build", "argument with spaces")
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("dry-run contacted Podman: %v", err)
	}
	// Only evaluate trusted launcher output, never fixture or user shell input.
	decoded := runBubbleCommand(t, f.cwd, f.env, "bash", "-c", `eval "set -- $1"; printf '%s\0' "$@"`, "decode", string(out))
	if len(decoded) == 0 || decoded[len(decoded)-1] != 0 {
		t.Fatalf("invalid decoded command: %q", decoded)
	}
	return strings.Split(string(decoded[:len(decoded)-1]), "\x00")
}

type bubbleMount struct {
	src, dst string
	ro       bool
}

func bubbleMounts(t *testing.T, args []string) map[string]bubbleMount {
	t.Helper()
	mounts := make(map[string]bubbleMount)
	for i := 0; i < len(args); i++ {
		if args[i] != "--mount" {
			continue
		}
		i++
		if i == len(args) {
			t.Fatal("missing --mount value")
		}
		var m bubbleMount
		for _, field := range strings.Split(args[i], ",") {
			switch {
			case strings.HasPrefix(field, "src="):
				m.src = strings.TrimPrefix(field, "src=")
			case strings.HasPrefix(field, "dst="):
				m.dst = strings.TrimPrefix(field, "dst=")
			case field == "ro":
				m.ro = true
			}
		}
		if m.dst == "" {
			t.Fatalf("mount without destination: %q", args[i])
		}
		if _, exists := mounts[m.dst]; exists {
			t.Errorf("duplicate mount destination: %s", m.dst)
		}
		mounts[m.dst] = m
	}
	return mounts
}

func assertBubbleCommand(t *testing.T, f *bubbleFixture, c bubbleCase, args []string) {
	t.Helper()
	has := func(parts ...string) bool {
		for i := 0; i+len(parts) <= len(args); i++ {
			if strings.Join(args[i:i+len(parts)], "\x00") == strings.Join(parts, "\x00") {
				return true
			}
		}
		return false
	}
	for _, parts := range [][]string{
		{"podman", "run"}, {"--rm"}, {"--init"}, {"--pull=never"},
		{"--userns=keep-id"}, {"--cap-drop=all"}, {"--security-opt", "no-new-privileges"},
		{"--security-opt", "label=disable"}, {"--read-only"},
		{"--tmpfs=/tmp:rw,exec,mode=1777"},
		{"--mount", "type=tmpfs,dst=" + f.home + ",tmpfs-mode=0755,exec,U=true"},
		{"-w", f.cwd}, {"-e", "HOME=" + f.home},
		{bubbleImage, "argument with spaces"},
	} {
		if !has(parts...) {
			t.Errorf("missing exact arguments %q", parts)
		}
	}
	if f.common != "" {
		for _, parts := range [][]string{
			{"-e", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1"}, {"-e", "GIT_OPTIONAL_LOCKS=0"},
		} {
			if !has(parts...) {
				t.Errorf("missing exact arguments %q", parts)
			}
		}
	}
	mounts := bubbleMounts(t, args)
	wantMount := func(src, dst string, ro bool) {
		t.Helper()
		if got, ok := mounts[dst]; !ok || got != (bubbleMount{src, dst, ro}) {
			t.Errorf("mount %s = %+v (present %v), want src=%s ro=%v", dst, got, ok, src, ro)
		}
	}
	wantMount("", f.home, false)
	wantMount(f.cwd, f.cwd, false)
	wantMount(f.state, f.state, false)
	// The dry run builds nothing, so the launcher must not require the binary
	// to exist before printing the command.
	wantMount(tauBinary(t), "/usr/local/bin/tau", true)
	for _, name := range []string{".env", ".env.local"} {
		wantMount("/dev/null", filepath.Join(f.cwd, name), true)
	}
	for _, name := range []string{".env.example", ".env.sample", ".env.template"} {
		if _, ok := mounts[filepath.Join(f.cwd, name)]; ok {
			t.Errorf("example file masked: %s", name)
		}
	}
	if f.common != "" {
		// Git metadata is read-only as a whole; the per-file masks are gone.
		wantMount(filepath.Join(f.root, ".git"), filepath.Join(f.root, ".git"), true)
		wantMount(f.common, f.common, true)
		if c.linked {
			// The worktree's git dir is inside the common dir, so it needs no
			// separate mount.
			if _, ok := mounts[f.gitdir]; ok {
				t.Errorf("redundant mount inside the common dir: %s", f.gitdir)
			}
		}
	}
	// Only the workdir, state, ephemeral home and Go volumes may be writable.
	// In particular Git metadata, nested launch ancestors, and unrelated host
	// files must stay read-only or unmounted.
	for dst, m := range mounts {
		switch dst {
		case f.home, f.cwd, f.state, "/tmp/go/pkg/mod", "/tmp/go-cache":
			if m.ro {
				t.Errorf("unexpected read-only mount: %+v", m)
			}
		default:
			if !m.ro {
				t.Errorf("unexpected writable/broad mount: %+v", m)
			}
		}
	}
}

func TestTaububbleDryRun(t *testing.T) {
	for _, c := range append(append([]bubbleCase{}, bubbleCases...), bubbleCase{name: "non git"}) {
		t.Run(c.name, func(t *testing.T) {
			f := newBubbleFixture(t, c, c.name != "non git")
			assertBubbleCommand(t, f, c, dryBubble(t, f))
		})
	}
}

func TestTaububbleRefusesRootWorkdir(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The root workdir must be refused too: the containment pattern there has
	// to be "/*", not "//*", which would never match $HOME.
	for _, cwd := range []string{"/", "//"} {
		cmd := exec.Command("bash", bubbleLauncher(t))
		cmd.Dir = cwd
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TAUBUBBLE_DRYRUN=1"}
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Errorf("%s: expected refusal, got %q", cwd, out)
		} else if !strings.Contains(string(out), "workdir contains $HOME") {
			t.Errorf("%s: unexpected output: %q", cwd, out)
		}
	}
}

func TestTaububblePodman(t *testing.T) {
	if os.Getenv("TAUBUBBLE_TEST_PODMAN") != "1" {
		t.Skip("set TAUBUBBLE_TEST_PODMAN=1 with a usable local localhost/taububble:latest image")
	}
	if _, err := exec.LookPath("podman"); err != nil {
		t.Fatalf("Podman explicitly requested but unavailable: %v", err)
	}
	// The dry run does not build, but the launch it describes mounts the
	// host-built binary, so it has to exist for the engine.
	if _, err := os.Stat(tauBinary(t)); err != nil {
		if err := os.MkdirAll(filepath.Dir(tauBinary(t)), 0755); err != nil {
			t.Fatal(err)
		}
		build := exec.Command("go", "build", "-trimpath", "-o", tauBinary(t), "./cmd/tau")
		build.Dir = filepath.Join(filepath.Dir(bubbleLauncher(t)))
		build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build tau: %v\n%s", err, out)
		}
	}
	for _, c := range bubbleCases {
		t.Run(c.name, func(t *testing.T) {
			f := newBubbleFixture(t, c, true)
			// The engine must retain the host HOME/XDG/connection settings to
			// find its actual image store (or the Podman machine on macOS).
			runBubbleCommand(t, f.cwd, os.Environ(), "podman", "image", "exists", bubbleImage)
			args := dryBubble(t, f)
			assertBubbleCommand(t, f, c, args)
			image := -1
			for i, arg := range args {
				if arg == bubbleImage {
					image = i
					break
				}
			}
			if image < 0 {
				t.Fatal("image argument missing")
			}
			// Preserve security/mount arguments, replace the entrypoint and tau
			// arguments. Freeze forwarded env values to the fixture environment
			// so the engine can use host settings without forwarding those into
			// the probe. --pull=never forbids an implicit image download.
			run := append([]string{}, args[1:image]...)
			for i := 0; i+1 < len(run); i++ {
				if run[i] != "-e" || strings.Contains(run[i+1], "=") {
					continue
				}
				for _, entry := range f.env {
					if strings.HasPrefix(entry, run[i+1]+"=") {
						run[i+1] = entry
						break
					}
				}
			}
			run = append(run, "--entrypoint=/bin/sh", bubbleImage, "-eu", "-c", bubbleProbe, "probe",
				f.common, f.gitdir, f.state, f.secret, fmt.Sprint(c.nested), f.parent, filepath.Join(f.root, ".git"), f.root)
			runBubbleCommand(t, f.cwd, os.Environ(), args[0], run...)
		})
	}
}

const bubbleProbe = `
common=$1 gitdir=$2 state=$3 secret=$4 nested=$5 parent=$6 pointer=$7 top=$8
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
if [ -f "$pointer" ]; then
    blocked sh -c 'printf changed >> "$1"' probe "$pointer"
    blocked rm -f "$pointer"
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
if [ "$nested" = true ]; then test ! -e "$parent"; fi
`

// dryBubbleArgs runs the launcher in dry-run mode with explicit arguments and
// decodes the command it would have run.
func dryBubbleArgs(t *testing.T, f *bubbleFixture, args ...string) []string {
	t.Helper()
	env := append(append([]string{}, f.env...), "TAUBUBBLE_DRYRUN=1")
	out := runBubbleCommand(t, f.cwd, env, "bash", append([]string{bubbleLauncher(t)}, args...)...)
	decoded := runBubbleCommand(t, f.cwd, env, "bash", "-c",
		`eval "set -- $1"; printf '%s\0' "$@"`, "decode", string(out))
	if len(decoded) == 0 || decoded[len(decoded)-1] != 0 {
		t.Fatalf("invalid decoded command: %q", decoded)
	}

	return strings.Split(string(decoded[:len(decoded)-1]), "\x00")
}

// afterImage returns the arguments the launcher passes to tau: everything after
// the image name.
func afterImage(t *testing.T, args []string) []string {
	t.Helper()
	for i, a := range args {
		if a == bubbleImage {
			return args[i+1:]
		}
	}
	t.Fatalf("no image name in %q", args)

	return nil
}

func TestTaububbleForwardsOnlyDeepSeekCredentialByDefault(t *testing.T) {
	f := newBubbleFixture(t, bubbleCase{name: "ordinary root"}, false)
	f.env = append(f.env, "DEEPSEEK_API_KEY=deepseek-test-key",
		"OPENAI_API_KEY=unrelated-key", "OPENROUTER_API_KEY=unrelated-key")

	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprintf("explicit=%t", explicit), func(t *testing.T) {
			fixture := *f
			if explicit {
				fixture.env = append(append([]string{}, f.env...), "TAUBUBBLE_ENV=OPENAI_API_KEY OPENROUTER_API_KEY")
			}
			args := dryBubbleArgs(t, &fixture)
			forwarded := make(map[string]bool)
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-e" {
					forwarded[args[i+1]] = true
				}
			}
			if !forwarded["DEEPSEEK_API_KEY"] {
				t.Fatal("DeepSeek credential not forwarded")
			}
			for _, key := range []string{"OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
				if forwarded[key] != explicit {
					t.Fatalf("%s forwarded = %t, want %t", key, forwarded[key], explicit)
				}
			}
		})
	}
}

func TestTaububbleDoesNotPublishPortsOrRewriteTauArguments(t *testing.T) {
	f := newBubbleFixture(t, bubbleCase{name: "ordinary root"}, false)

	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "interactive"},
		{name: "headless", args: []string{"-p", "hi", "-model", "x"}, want: []string{"-p", "hi", "-model", "x"}},
		{name: "build flag", args: []string{"--build", "-p", "hi"}, want: []string{"-p", "hi"}},
		// Removed launcher flags are passed to tau like any unknown flag; tau
		// rejects them rather than the launcher turning them into a web server.
		{name: "removed serve flag", args: []string{"--serve"}, want: []string{"--serve"}},
		{name: "removed port argument", args: []string{"--serve", "9100"}, want: []string{"--serve", "9100"}},
		{name: "removed equals flag", args: []string{"--serve=9101"}, want: []string{"--serve=9101"}},
		{name: "removed subcommand", args: []string{"serve"}, want: []string{"serve"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := dryBubbleArgs(t, f, tc.args...)
			for _, a := range args {
				// Only Podman's arguments matter; tau's -p is a prompt.
				if a == bubbleImage {
					break
				}
				if a == "--publish" || a == "--publish-all" || a == "-P" || a == "-p" ||
					strings.HasPrefix(a, "--publish=") {
					t.Fatalf("unexpected port publishing: %q", args)
				}
			}
			if got := afterImage(t, args); strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("tau argv = %q, want %q", got, tc.want)
			}
		})
	}
}
