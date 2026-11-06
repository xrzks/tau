package sandbox

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/testutil"
)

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
	base, root, cwd, common, gitdir, home, state, binary string
	secret, parent                                       string
	protected                                            map[string][]byte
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
	f.binary = filepath.Join(base, "bin", "tau")
	for _, dir := range []string{f.cwd, f.home, f.state} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_STATE_HOME", filepath.Dir(f.state))
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "C")
	t.Setenv("TERM", "dumb")

	// Planning needs only an executable path, never a source tree or Go.
	putFile(t, f.binary, "fixture binary\n")
	if err := os.Chmod(f.binary, 0o755); err != nil {
		t.Fatal(err)
	}
	// Host files the launch must not reveal: a sibling of the launch directory
	// and, for a nested launch, the ancestor working tree.
	f.secret = filepath.Join(base, "unrelated sibling", "secret")
	f.parent = filepath.Join(f.root, "parent-working-secret")
	putFile(t, f.secret, "not available in the sandbox\n")
	putFile(t, f.parent, "parent working file\n")
	// Guidance sits at the project root: inside the workdir for a root launch,
	// above it for a nested one.
	putFile(t, filepath.Join(f.root, "AGENTS.md"), "fixture project guidance\n")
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
	got := make(map[string]planSnapshot)
	for _, c := range bubbleCases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c)
			clearSandboxEnv(t)
			t.Chdir(f.cwd)
			p, err := newLaunch(Options{Args: []string{"argument with spaces"}}, f.binary)
			if err != nil {
				t.Fatal(err)
			}
			got[c.name] = snapshot(f, p)
		})
	}
	data, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	testutil.Golden(t, filepath.Join("testdata", "plan.json"), data)
}

// planSnapshot is the part of a launch that TestPlan compares. Fixture paths
// become $BASE, so the fixture is stable across runs.
type planSnapshot struct {
	Argv    []string `json:"argv"`
	Profile []string `json:"profile"`
	Env     []string `json:"env"`
}

func snapshot(f *fixture, p *launch) planSnapshot {
	normal := func(s string) string { return strings.ReplaceAll(s, f.base, "$BASE") }
	var s planSnapshot
	for i, arg := range p.argv() {
		// The profile has a snapshot of its own, a line at a time.
		if i == 2 {
			continue
		}
		s.Argv = append(s.Argv, normal(arg))
	}
	s.Profile = strings.Split(strings.TrimRight(normal(p.profile()), "\n"), "\n")
	s.Env = p.Env

	return s
}

// clearSandboxEnv drops the variables that add to the planned paths, so the
// plan is the same on every machine.
func clearSandboxEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"TAU_SANDBOX_PROFILE", "TAU_SANDBOX_WRITE",
		"VP_HOME", "GOMODCACHE", "GOPATH", "GOCACHE",
	} {
		if value, ok := os.LookupEnv(name); ok {
			t.Cleanup(func() { _ = os.Setenv(name, value) })
			_ = os.Unsetenv(name)
		}
	}
}

// has reports whether path is in list.
func has(list []string, path string) bool {
	for _, have := range list {
		if have == path {
			return true
		}
	}

	return false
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
		if _, err := newLaunch(Options{}, "/bin/tau"); err == nil || !strings.Contains(err.Error(), "workdir contains $HOME") {
			t.Errorf("%s: plan error = %v, want a refusal", cwd, err)
		}
	}
}

func TestArgumentsAfterBinary(t *testing.T) {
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
			// sandbox-exec, the profile flag and the profile, then the program.
			if len(args) < 4 || args[0] != sandboxExec || args[1] != "-p" || args[3] != f.binary {
				t.Fatalf("argv = %q, want %s -p PROFILE %s ...", args, sandboxExec, f.binary)
			}
			if got := args[4:]; strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("tau argv = %q, want %q", got, tc.want)
			}
		})
	}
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
// what keeping a workdir out of the sandbox is meant to prevent.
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
// process is in no boundary, wherever the suite runs.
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

func TestMainHelpDoesNotNeedSandboxExec(t *testing.T) {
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
	if !strings.HasPrefix(stdout.String(), "env ") || !strings.Contains(stdout.String(), sandboxExec+" -p ") {
		t.Fatalf("stdout = %q, want the sandbox-exec command", stdout.String())
	}
}

// Seatbelt cannot be applied twice, so a process already under a profile is
// inside somebody's boundary. tau's own is told from a foreign one by the
// variable the launcher sets, and a variable left exported is not believed
// without the profile to go with it.
func TestMainInsideSeatbelt(t *testing.T) {
	t.Cleanup(func() { _ = os.Unsetenv(NoSandboxEnv) })
	confined := host{confined: func() bool { return true }}
	free := host{confined: func() bool { return false }}
	run := func(h host, args ...string) (code int, called bool) {
		code = mainOn(t, h, args, io.Discard, io.Discard, func([]string) int {
			called = true

			return 0
		})

		return code, called
	}

	t.Setenv(SandboxedEnv, "1")
	t.Setenv(NoSandboxEnv, "")
	if code, called := run(confined, "-p", "hi"); code != 0 || !called {
		t.Fatalf("own sandbox: Main = %d, called = %t", code, called)
	}
	if got := os.Getenv(NoSandboxEnv); got != "" {
		t.Fatalf("%s = %q in tau's own sandbox, want it unset", NoSandboxEnv, got)
	}

	// Somebody else's profile is not tau's boundary, and the session says so.
	t.Setenv(SandboxedEnv, "")
	if code, called := run(confined, "-p", "hi"); code != 0 || !called {
		t.Fatalf("foreign sandbox: Main = %d, called = %t", code, called)
	}
	if got := os.Getenv(NoSandboxEnv); got != ForeignReason {
		t.Fatalf("%s = %q in a foreign sandbox, want %q", NoSandboxEnv, got, ForeignReason)
	}

	// A stale variable with no profile behind it launches, rather than trusting it.
	t.Setenv(NoSandboxEnv, "")
	t.Setenv(SandboxedEnv, "1")
	f := newFixture(t, bubbleCase{name: "ordinary root"})
	t.Chdir(f.cwd)
	var stdout bytes.Buffer
	if code := mainOn(t, free, []string{"--dry-run"}, &stdout, io.Discard, func([]string) int {
		t.Error("a stale variable skipped the launch")

		return 1
	}); code != 0 || !strings.HasPrefix(stdout.String(), "env ") {
		t.Fatalf("stale variable: Main = %d, stdout = %q", code, stdout.String())
	}
}

// The sandbox guards against accidental writes and nothing else, so the plan is
// a list of what may be written and what stays unwritable, and no read is
// restricted.
func TestPlanIsAWriteFence(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root", git: true})
	clearSandboxEnv(t)
	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{f.cwd, f.state} {
		if !has(p.Writable, path) {
			t.Errorf("writable = %v, want %s", p.Writable, path)
		}
	}
	for _, path := range []string{f.common, filepath.Join(f.cwd, ".env"), filepath.Join(f.cwd, ".env.local")} {
		if !has(p.ReadOnly, path) {
			t.Errorf("read-only = %v, want %s", p.ReadOnly, path)
		}
	}
	for _, path := range []string{filepath.Join(f.cwd, ".env.example"), f.home} {
		if has(p.ReadOnly, path) || has(p.Writable, path) {
			t.Errorf("%s has a rule, want it left to the default", path)
		}
	}
	profile := p.profile()
	for _, rule := range []string{"file-read", "network", "signal", "process-info"} {
		if strings.Contains(profile, rule) {
			t.Errorf("profile restricts %q, but the sandbox only guards writes:\n%s", rule, profile)
		}
	}
}

// /tmp is always writable, and so is every directory the host's tools keep
// their caches in: what one downloads or builds the other finds. Programs, which
// live next to some of them, are not.
func TestPlanSharesTempAndCachesWithTheHost(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "non git"})
	clearSandboxEnv(t)
	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/private/tmp", "/private/var/folders",
		filepath.Join(f.home, "Library", "Caches"),
		filepath.Join(f.home, ".cache"),
		filepath.Join(f.home, ".npm"),
		filepath.Join(f.home, "go", "pkg", "mod"),
	} {
		if !has(p.Writable, path) {
			t.Errorf("writable = %v, want the shared %s", p.Writable, path)
		}
	}
	for _, path := range []string{f.home, filepath.Join(f.home, "go"), filepath.Join(f.home, "go", "bin"), filepath.Join(f.home, ".cargo", "bin")} {
		if has(p.Writable, path) {
			t.Errorf("%s is writable, but it holds programs or the user's own files", path)
		}
	}
	// A fresh machine has no ~/go yet, and creating the module cache means
	// creating its parents, which may be made but not otherwise changed.
	for _, path := range []string{filepath.Join(f.home, "go"), filepath.Join(f.home, "go", "pkg"), filepath.Join(f.home, ".local", "share"), filepath.Join(f.home, "Library")} {
		if !has(p.Creatable, path) {
			t.Errorf("creatable = %v, want %s", p.Creatable, path)
		}
	}
	if has(p.Creatable, f.home) {
		t.Errorf("creatable = %v, want the home directory itself left out", p.Creatable)
	}
}

func TestPlanFollowsGoCacheSettings(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "non git"})
	clearSandboxEnv(t)
	t.Chdir(f.cwd)
	mod := filepath.Join(f.base, "mod cache")
	build := filepath.Join(f.base, "build cache")
	t.Setenv("GOMODCACHE", mod)
	t.Setenv("GOCACHE", build)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{mod, build} {
		if !has(p.Writable, path) {
			t.Errorf("writable = %v, want %s", p.Writable, path)
		}
	}

	t.Setenv("GOMODCACHE", "")
	t.Setenv("GOPATH", filepath.Join(f.base, "first")+string(os.PathListSeparator)+filepath.Join(f.base, "second"))
	if p, err = newLaunch(Options{}, f.binary); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(f.base, "first", "pkg", "mod"); !has(p.Writable, want) {
		t.Errorf("writable = %v, want the first GOPATH entry's module cache %s", p.Writable, want)
	}
}

// The environment is the host's: the sandbox adds two entries and takes nothing
// away, so tools find the same caches, credentials and settings they do outside.
func TestPlanAddsToTheEnvironmentOnly(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "non git"})
	clearSandboxEnv(t)
	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Env, " "); got != "GIT_OPTIONAL_LOCKS=0 "+SandboxedEnv+"=1" {
		t.Fatalf("added environment = %q", got)
	}
}

// A nested launch writes in its own directory only; the project above it, where
// the rest of the working tree and its guidance live, is read but not changed.
func TestPlanNestedLaunchLeavesTheProjectUnwritable(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary nested", nested: true, git: true})
	clearSandboxEnv(t)
	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if !has(p.Writable, f.cwd) || has(p.Writable, f.root) {
		t.Fatalf("writable = %v, want %s and not %s", p.Writable, f.cwd, f.root)
	}
}

// A bare repository has no working tree, so the launch directory is its Git
// directory: making it writable would expose hooks, refs and config.
func TestPlanKeepsABareRepositoryReadOnly(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root"})
	clearSandboxEnv(t)
	bare := filepath.Join(f.root, "bare.git")
	runGit(t, f.root, "init", "--bare", "-q", bare)
	t.Chdir(bare)

	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}
	if has(p.Writable, bare) || !has(p.ReadOnly, bare) {
		t.Fatalf("writable %v, read-only %v; want the Git directory read-only", p.Writable, p.ReadOnly)
	}
}
