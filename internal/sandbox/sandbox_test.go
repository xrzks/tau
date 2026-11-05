package sandbox

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// originalEnv is the environment the test binary started with, before any test
// redirects HOME and friends. Podman itself needs it to find its image store.
var originalEnv = os.Environ()

type bubbleCase struct {
	name   string
	linked bool
	nested bool
	git    bool
}

var bubbleCases = []bubbleCase{
	{name: "ordinary root", git: true},
	{name: "ordinary nested", nested: true, git: true},
	{name: "linked root", linked: true, git: true},
	{name: "linked nested", linked: true, nested: true, git: true},
	{name: "non git"},
}

type fixture struct {
	base, root, cwd, common, gitdir, home, state, binary, tmp string
	secret, parent                                            string
	protected                                                 map[string][]byte
}

func putFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newFixture(t *testing.T, c bubbleCase) *fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{base: base, protected: make(map[string][]byte)}
	f.root = filepath.Join(base, "project with spaces")
	f.cwd = f.root
	if c.nested {
		f.cwd = filepath.Join(f.root, "nested directory")
	}
	f.home = filepath.Join(base, "isolated home")
	f.state = filepath.Join(base, "isolated state", "tau")
	f.binary = filepath.Join(base, "bin", "tau-linux")
	f.tmp = filepath.Join(base, "isolated tmp")
	for _, dir := range []string{f.cwd, f.home, f.state, f.tmp} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_STATE_HOME", filepath.Dir(f.state))
	t.Setenv("TMPDIR", f.tmp)
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "C")
	t.Setenv("TERM", "dumb")

	// Mount planning needs only a companion path, never a source tree or Go.
	putFile(t, f.binary, "fixture binary\n")
	if err := os.Chmod(f.binary, 0o755); err != nil {
		t.Fatal(err)
	}
	// Host files the launch must not reveal: a sibling of the launch directory
	// and, for a nested launch, the ancestor working tree.
	f.secret = filepath.Join(base, "unrelated sibling", "secret")
	f.parent = filepath.Join(f.root, "parent-working-secret")
	putFile(t, f.secret, "not available in container\n")
	putFile(t, f.parent, "parent working file\n")
	// Guidance sits at the project root: inside the workdir for a root launch,
	// above it for a nested one.
	putFile(t, filepath.Join(f.root, instructionName), "fixture project guidance\n")
	for _, name := range []string{".env", ".env.local", ".env.example", ".env.sample", ".env.template"} {
		putFile(t, filepath.Join(f.cwd, name), "fixture secret\n")
	}
	if !c.git {
		return f
	}
	f.common = filepath.Join(f.root, ".git")
	f.gitdir = f.common
	if c.linked {
		f.common = filepath.Join(base, "main checkout", ".git")
		f.gitdir = filepath.Join(f.common, "worktrees", "linked checkout")
	}
	for _, dir := range []string{filepath.Join(f.common, "objects"), filepath.Join(f.common, "refs", "heads"), f.gitdir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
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
		out := runGit(t, f.cwd, "rev-parse", check.flag)
		if strings.TrimSpace(out) != check.want {
			t.Fatalf("git %s = %q, want %q", check.flag, out, check.want)
		}
	}
	t.Cleanup(func() {
		for path, want := range f.protected {
			if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
				t.Errorf("protected host file changed: %s: %v; got %q", path, err, got)
			}
		}
	})

	return f
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}

	return string(out)
}

func TestPlan(t *testing.T) {
	for _, c := range bubbleCases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c)
			t.Chdir(f.cwd)
			p, err := newLaunch(Options{Args: []string{"argument with spaces"}}, f.binary)
			if err != nil {
				t.Fatal(err)
			}
			assertCommand(t, f, c, p.argv())
		})
	}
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

func assertCommand(t *testing.T, f *fixture, c bubbleCase, args []string) {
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
		// The state directory is named by its resolved path, since inside tau
		// re-derives it from $XDG_STATE_HOME and an ephemeral $HOME.
		{"-e", "XDG_STATE_HOME=" + filepath.Dir(f.state)},
		// The container says it is tau's own, not somebody else's.
		{"-e", SandboxedEnv + "=1"},
		{image, "argument with spaces"},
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
	wantMount(f.binary, "/usr/local/bin/tau", true)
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
	// Ancestor guidance is mounted because a nested launch loads instructions
	// from the project root down; the working directory's own file is already
	// covered by its writable mount.
	guidance := filepath.Join(f.root, instructionName)
	if c.nested {
		wantMount(guidance, guidance, true)
	} else if _, ok := mounts[guidance]; ok {
		t.Errorf("redundant guidance mount inside the workdir: %s", guidance)
	}
	// Only the workdir, state, ephemeral home and Go volumes may be writable.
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

// Guidance loads from the project root down to the working directory, so every
// ancestor directory with a file has to be mounted, not just the root.
func TestPlanMountsEveryAncestorInstruction(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary", git: true})
	middle := filepath.Join(f.root, "middle")
	deep := filepath.Join(middle, "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(middle, instructionName), "middle guidance\n")
	t.Chdir(deep)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	mounts := bubbleMounts(t, p.argv())
	for _, dir := range []string{f.root, middle} {
		path := filepath.Join(dir, instructionName)
		if m, ok := mounts[path]; !ok || m != (bubbleMount{path, path, true}) {
			t.Errorf("guidance mount %s = %+v (present %v), want read-only", path, m, ok)
		}
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings = %v", p.Warnings)
	}
}

// A symlinked guidance file could point anywhere on the host, so it stays out
// and the launch says so instead of skipping it silently.
func TestPlanSkipsSymlinkedInstructions(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary nested", nested: true, git: true})
	path := filepath.Join(f.root, instructionName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.secret, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := bubbleMounts(t, p.argv())[path]; ok {
		t.Errorf("symlinked guidance mounted: %s", path)
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "is a symlink") {
		t.Fatalf("warnings = %v, want one about a symlink", p.Warnings)
	}
}

func TestPlanRefusesHomeWorkdir(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	// The root workdir must be refused too: it contains every $HOME.
	for _, cwd := range []string{"/", "//"} {
		t.Chdir(cwd)
		if _, err := newLaunch(Options{}, "/bin/tau-linux"); err == nil || !strings.Contains(err.Error(), "workdir contains $HOME") {
			t.Errorf("%s: plan error = %v, want a refusal", cwd, err)
		}
	}
}

func TestEnvironmentAllowlist(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root"})
	t.Setenv("DEEPSEEK_API_KEY", "deepseek-test-key")
	t.Setenv("OPENAI_API_KEY", "unrelated-key")
	t.Setenv("OPENROUTER_API_KEY", "unrelated-key")

	for _, explicit := range []bool{false, true} {
		name := "default"
		if explicit {
			name = "explicit"
			t.Setenv("TAU_SANDBOX_ENV", "OPENAI_API_KEY OPENROUTER_API_KEY")
		} else {
			t.Setenv("TAU_SANDBOX_ENV", "")
		}
		t.Run(name, func(t *testing.T) {
			t.Chdir(f.cwd)
			p, err := newLaunch(Options{}, f.binary)
			if err != nil {
				t.Fatal(err)
			}
			forwarded := make(map[string]bool)
			for _, entry := range p.Env {
				forwarded[strings.SplitN(entry, "=", 2)[0]] = true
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

// tau inside re-derives its state directory from $XDG_STATE_HOME and an
// ephemeral $HOME, so the launch has to name the resolved directory it mounted —
// and a forwarded name must not put the host's spelling back.
func TestStateDirEnvironmentMatchesMount(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root"})
	real := filepath.Join(f.base, "real state")
	link := filepath.Join(f.base, "linked state")
	putFile(t, filepath.Join(real, "tau", "keep"), "")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", link)
	t.Setenv("TAU_SANDBOX_ENV", "XDG_STATE_HOME")
	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if dst := filepath.Join(real, "tau"); bubbleMounts(t, p.argv())[dst].dst != dst {
		t.Fatalf("state not mounted at its resolved path %s", dst)
	}
	var got []string
	for _, entry := range p.Env {
		if strings.HasPrefix(entry, "XDG_STATE_HOME=") {
			got = append(got, entry)
		}
	}
	if want := "XDG_STATE_HOME=" + real; len(got) != 1 || got[0] != want {
		t.Fatalf("XDG_STATE_HOME entries = %q, want exactly %q", got, want)
	}
}

func TestArgumentsAfterImage(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root"})

	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "interactive"},
		{name: "headless", args: []string{"-p", "hi", "-model", "x"}, want: []string{"-p", "hi", "-model", "x"}},
		{name: "removed build flag", args: []string{"--build"}, want: []string{"--build"}},
		{name: "scratch flag", args: []string{"--tmp=elsewhere", "-p", "hi"}, want: []string{"-p", "hi"}},
		// Removed launcher flags are passed to tau like any unknown flag; tau
		// rejects them rather than the launcher turning them into a web server.
		{name: "removed serve flag", args: []string{"--serve"}, want: []string{"--serve"}},
		{name: "removed port argument", args: []string{"--serve", "9100"}, want: []string{"--serve", "9100"}},
		{name: "removed equals flag", args: []string{"--serve=9101"}, want: []string{"--serve=9101"}},
		{name: "removed subcommand", args: []string{"serve"}, want: []string{"serve"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(f.cwd)
			p, err := newLaunch(parsed(t, tc.args), f.binary)
			if err != nil {
				t.Fatal(err)
			}
			args := p.argv()
			for _, a := range args {
				// Only Podman's arguments matter; tau's -p is a prompt.
				if a == image {
					break
				}
				if a == "--publish" || a == "--publish-all" || a == "-P" || strings.HasPrefix(a, "--publish=") {
					t.Fatalf("unexpected port publishing: %q", args)
				}
			}
			if got := afterImage(t, args); strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("tau argv = %q, want %q", got, tc.want)
			}
		})
	}
}

// afterImage returns the arguments passed to tau: everything after the image.
func afterImage(t *testing.T, args []string) []string {
	t.Helper()
	for i, a := range args {
		if a == image {
			return args[i+1:]
		}
	}
	t.Fatalf("no image name in %q", args)

	return nil
}

func TestParseLauncherFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want Options
	}{
		{name: "none"},
		{name: "removed build", args: []string{"--build"}, want: Options{Args: []string{"--build"}}},
		{name: "scratch", args: []string{"--tmp", "/scratch", "-p"}, want: Options{Scratch: "/scratch", Args: []string{"-p"}}},
		{name: "scratch equals", args: []string{"--tmp=/scratch", "-p"}, want: Options{Scratch: "/scratch", Args: []string{"-p"}}},
		{name: "disabled", args: []string{"--no-sandbox"}, want: Options{Disable: true}},
		{name: "dry run", args: []string{"--dry-run"}, want: Options{DryRun: true}},
		// Only leading flags are launcher flags; the rest belong to tau.
		{name: "later flag", args: []string{"-p", "--build"}, want: Options{Args: []string{"-p", "--build"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parse(tc.args)
			if err != nil {
				t.Fatalf("parse(%q): %v", tc.args, err)
			}
			if strings.Join(got.Args, " ") != strings.Join(tc.want.Args, " ") ||
				got.Disable != tc.want.Disable ||
				got.DryRun != tc.want.DryRun || got.Scratch != tc.want.Scratch {
				t.Fatalf("parse(%q) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

// An empty --tmp must not fall back to the launch directory, which is exactly
// what keeping a workdir out of the container is meant to prevent.
func TestEmptyScratchRejected(t *testing.T) {
	for _, args := range [][]string{{"--tmp="}, {"--tmp", ""}, {"--tmp", "", "-p"}} {
		if _, err := parse(args); err == nil || !strings.Contains(err.Error(), "empty directory") {
			t.Errorf("parse(%q) = %v, want an error", args, err)
		}
	}
}

func TestBareScratchUsesDefaultDir(t *testing.T) {
	opts, err := parse([]string{"--tmp"})
	if want := filepath.Join(os.TempDir(), "tau-scratch"); err != nil || opts.Scratch != want {
		t.Fatalf("scratch = %q, %v; want %q", opts.Scratch, err, want)
	}
}

// parsed is parse for call sites that only use flags known to be valid.
func parsed(t *testing.T, args []string) Options {
	t.Helper()
	opts, err := parse(args)
	if err != nil {
		t.Fatalf("parse(%q): %v", args, err)
	}

	return opts
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"":                "''",
		"simple":          "simple",
		"path/with-dirs":  "path/with-dirs",
		"project with sp": "'project with sp'",
		"it's":            `'it'\''s'`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

// A value the launcher did not write still left the boundary off, so the session
// has to say something rather than nothing.
func TestNoticeNamesEveryReason(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{value: "", want: ""},
		{value: DisabledReason, want: "read and write anywhere"},
		{value: ForeignReason, want: "did not launch"},
		{value: "typo", want: "names no boundary"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(NoSandboxEnv, tc.value)
			if got := Notice(); !strings.Contains(got, tc.want) {
				t.Fatalf("Notice() = %q, want it to contain %q", got, tc.want)
			}
		})
	}
}

func TestMainRunsInProcessWhenUndesired(t *testing.T) {
	t.Cleanup(func() { _ = os.Unsetenv(NoSandboxEnv) })
	args := []string{"--no-sandbox", "-p", "hi"}
	code := mainOn(t, host{}, args, io.Discard, io.Discard, func(got []string) int {
		if strings.Join(got, " ") != "-p hi" {
			t.Errorf("inner args = %q, want the launcher flag stripped", got)
		}

		return 7
	})
	if code != 7 {
		t.Fatalf("Main = %d, want the inner exit code", code)
	}
	if got := os.Getenv(NoSandboxEnv); got != DisabledReason {
		t.Fatalf("%s = %q, want %q so the session can record leaving the boundary", NoSandboxEnv, got, DisabledReason)
	}

	// A flag that describes a launch cannot be honoured when nothing is
	// launched, and dropping it silently would make --dry-run print nothing.
	for _, arg := range []string{"--dry-run", "--tmp=/scratch"} {
		if code := mainOn(t, host{}, []string{"--no-sandbox", arg}, io.Discard, io.Discard, func([]string) int {
			t.Errorf("%s reached the inner tau", arg)

			return 0
		}); code != 2 {
			t.Fatalf("%s with --no-sandbox: Main = %d, want a usage error", arg, code)
		}
	}
}

// mainOn runs one launch request for the host the test names, which parse would
// otherwise read from the machine the suite runs on. A zero host means the test
// process is not in a container, wherever the suite runs.
func mainOn(t *testing.T, h host, args []string, stdout, stderr io.Writer, run func([]string) int) int {
	t.Helper()
	opts, err := parse(args)
	if err != nil {
		t.Fatalf("parse(%q): %v", args, err)
	}
	opts.host = h

	return execute(opts, stdout, stderr, run)
}

func TestMainInsideContainerRunsInProcess(t *testing.T) {
	t.Cleanup(func() { _ = os.Unsetenv(NoSandboxEnv) })
	t.Setenv(SandboxedEnv, "")
	marker := filepath.Join(t.TempDir(), ".containerenv")
	putFile(t, marker, "")
	h := host{markers: []string{marker}}

	called := false
	if code := mainOn(t, h, []string{"-p", "hi"}, io.Discard, io.Discard, func(got []string) int {
		called = true
		if strings.Join(got, " ") != "-p hi" {
			t.Errorf("inner args = %q", got)
		}

		return 0
	}); code != 0 || !called {
		t.Fatalf("Main = %d, called = %t", code, called)
	}

	// A launcher flag from inside is a mistake, not a second launch.
	var stderr bytes.Buffer
	if code := mainOn(t, h, []string{"--dry-run"}, io.Discard, &stderr, func([]string) int {
		t.Error("--dry-run reached the inner tau")

		return 0
	}); code != 2 || !strings.Contains(stderr.String(), "launches nothing") {
		t.Fatalf("Main = %d, stderr = %q", code, stderr.String())
	}

	// --no-sandbox asks for no launch, which inside a container is already true.
	if code := mainOn(t, h, []string{"--no-sandbox", "-p", "hi"}, io.Discard, io.Discard, func(got []string) int {
		if strings.Join(got, " ") != "-p hi" {
			t.Errorf("inner args = %q", got)
		}

		return 0
	}); code != 0 {
		t.Fatalf("Main = %d, want the run in process", code)
	}
}

// A container tau did not launch is not its boundary, and the session has to be
// able to say so rather than passing itself off as sandboxed.
func TestMainInsideForeignContainerSaysSo(t *testing.T) {
	marker := filepath.Join(t.TempDir(), ".containerenv")
	putFile(t, marker, "")
	h := host{markers: []string{marker}}
	t.Setenv(SandboxedEnv, "")
	t.Cleanup(func() { _ = os.Unsetenv(NoSandboxEnv) })

	if code := mainOn(t, h, []string{"-p", "hi"}, io.Discard, io.Discard, func([]string) int { return 0 }); code != 0 {
		t.Fatalf("Main = %d", code)
	}
	if got := os.Getenv(NoSandboxEnv); got != ForeignReason {
		t.Fatalf("%s = %q, want %q", NoSandboxEnv, got, ForeignReason)
	}

	// Its own launch marks the container, and that is not an escape.
	t.Setenv(NoSandboxEnv, "")
	t.Setenv(SandboxedEnv, "1")
	if code := mainOn(t, h, []string{"-p", "hi"}, io.Discard, io.Discard, func([]string) int { return 0 }); code != 0 {
		t.Fatalf("Main = %d", code)
	}
	if got := os.Getenv(NoSandboxEnv); got != "" {
		t.Fatalf("%s = %q in tau's own container, want it unset", NoSandboxEnv, got)
	}

	// In somebody else's container, an explicit --no-sandbox names its own
	// reason: the flag is what the user asked for, not something tau infers.
	t.Setenv(SandboxedEnv, "")
	t.Setenv(NoSandboxEnv, "")
	if code := mainOn(t, h, []string{"--no-sandbox", "-p", "hi"}, io.Discard, io.Discard, func([]string) int { return 0 }); code != 0 {
		t.Fatalf("Main = %d", code)
	}
	if got := os.Getenv(NoSandboxEnv); got != DisabledReason {
		t.Fatalf("%s = %q with --no-sandbox, want %q", NoSandboxEnv, got, DisabledReason)
	}
}

// Docker leaves its own marker; a tau started in one is not in tau's boundary
// either, so it must be recognised rather than launched from again.
func TestInsideRecognizesDocker(t *testing.T) {
	marker := filepath.Join(t.TempDir(), ".dockerenv")
	putFile(t, marker, "")
	h := host{markers: []string{filepath.Join(t.TempDir(), "absent"), marker}}
	if !h.inside() {
		t.Fatal("inside() = false with a Docker container marker present")
	}
}

func TestMainHelpDoesNotNeedPodman(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help"} {
		called := false
		if code := mainOn(t, host{}, []string{arg}, io.Discard, io.Discard, func(got []string) int {
			called = true

			return 0
		}); code != 0 || !called {
			t.Fatalf("%s: Main = %d, called = %t", arg, code, called)
		}
	}
}

func TestMainDryRun(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root"})
	t.Chdir(f.cwd)
	var stdout bytes.Buffer
	code := mainOn(t, host{}, []string{"--dry-run", "-p", "hi"}, &stdout, io.Discard, func([]string) int {
		t.Error("dry run reached the inner tau")

		return 1
	})
	if code != 0 {
		t.Fatalf("Main = %d, want 0", code)
	}
	if !strings.HasPrefix(stdout.String(), "podman run ") {
		t.Fatalf("stdout = %q, want the Podman command", stdout.String())
	}
}
