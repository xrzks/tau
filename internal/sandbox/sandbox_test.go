package sandbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/testutil"
)

type fixture struct {
	base, cwd, home, state, binary string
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

// newFixture lays out an isolated home, state directory and launch directory,
// and moves into the launch directory.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		base:   base,
		cwd:    filepath.Join(base, "project with spaces"),
		home:   filepath.Join(base, "isolated home"),
		state:  filepath.Join(base, "isolated state", "tau"),
		binary: filepath.Join(base, "bin", "tau"),
	}
	for _, dir := range []string{f.cwd, f.home, f.state} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", f.home)
	t.Setenv("XDG_STATE_HOME", filepath.Dir(f.state))
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "C")
	t.Setenv("TERM", "dumb")

	// Planning needs only an executable path, never a source tree or Go.
	putFile(t, f.binary, "fixture binary\n")
	if err := os.Chmod(f.binary, 0o755); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(f.cwd, "notes.txt"), "project file\n")
	clearSandboxEnv(t)
	t.Chdir(f.cwd)

	return f
}

func TestPlan(t *testing.T) {
	got := make(map[string]planSnapshot)
	for _, c := range []struct {
		name string
		opts Options
	}{
		{name: "default"},
		{name: "no cwd", opts: Options{NoCwd: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.opts.Args = []string{"argument with spaces"}
			p, err := newLaunch(c.opts, f.binary)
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
	Dir     string   `json:"dir"`
}

func snapshot(f *fixture, p *launch) planSnapshot {
	// The socket directories carry this machine's uid; the plan does not.
	socket := "tmux-" + strconv.Itoa(os.Getuid())
	normal := func(s string) string {
		s = strings.ReplaceAll(s, f.base, "$BASE")

		return strings.ReplaceAll(s, socket, "tmux-$UID")
	}
	var s planSnapshot
	for i, arg := range p.argv() {
		// The profile has a snapshot of its own, a line at a time.
		if i == 2 {
			continue
		}
		s.Argv = append(s.Argv, normal(arg))
	}
	s.Profile = strings.Split(strings.TrimRight(normal(p.profile()), "\n"), "\n")
	for _, entry := range p.Env {
		s.Env = append(s.Env, normal(entry))
	}
	s.Dir = normal(p.Dir)

	return s
}

// clearSandboxEnv drops the variables that add to the planned paths, so the
// plan is the same on every machine.
func clearSandboxEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"TAU_SANDBOX_PROFILE", "TAU_SANDBOX_WRITE",
		"VP_HOME", "GOMODCACHE", "GOPATH", "GOCACHE",
		// The tmux socket directory follows these, which differ per machine.
		"TMUX_TMPDIR", "TMPDIR",
	} {
		// t.Setenv restores the variable afterwards; unsetting it is the point.
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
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

// A tmux server that outlived the shell it was started from runs outside the
// profile, and its panes are its children: reaching its socket is a write made
// past the fence. The socket is refused, wherever tmux would have put it.
func TestPlanRefusesTmuxSockets(t *testing.T) {
	uid := strconv.Itoa(os.Getuid())

	t.Run("tmux tmpdir", func(t *testing.T) {
		f := newFixture(t)
		dir := filepath.Join(f.base, "tmux tmp")
		t.Setenv("TMUX_TMPDIR", dir)

		p, err := newLaunch(Options{}, f.binary)
		if err != nil {
			t.Fatal(err)
		}
		want := subpaths([]string{resolved(filepath.Join(dir, "tmux-"+uid))})
		if !strings.Contains(p.profile(), "(deny network-outbound (remote unix-socket "+want+"))") {
			t.Fatalf("profile =\n%s\nwant a denial of %s", p.profile(), want)
		}
	})

	t.Run("default", func(t *testing.T) {
		f := newFixture(t)

		p, err := newLaunch(Options{}, f.binary)
		if err != nil {
			t.Fatal(err)
		}
		for _, dir := range []string{"/private/tmp", "/private/var/tmp"} {
			if !has(p.Sockets, filepath.Join(dir, "tmux-"+uid)) {
				t.Fatalf("sockets = %v, want %s blocked", p.Sockets, dir)
			}
		}
	})
}

// tau asks quick questions from anywhere, $HOME included, but a launch
// directory that holds $HOME stays read-only.
func TestPlanAcceptsAnyWorkdir(t *testing.T) {
	f := newFixture(t)
	t.Chdir(f.home)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if has(p.Writable, f.home) || p.Project != "" {
		t.Fatalf("writable = %v, want $HOME left read-only", p.Writable)
	}
}

func TestArgumentsAfterBinary(t *testing.T) {
	f := newFixture(t)

	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "interactive"},
		{name: "question", args: []string{"what", "is", "-model", "x"}, want: []string{"what", "is", "-model", "x"}},
		{name: "no cwd flag", args: []string{"--no-cwd", "hi"}, want: []string{"hi"}},
		// Removed launcher flags are passed to tau like any unknown flag; tau
		// rejects them rather than the launcher guessing at them.
		{name: "removed scratch flag", args: []string{"--tmp=elsewhere"}, want: []string{"--tmp=elsewhere"}},
		{name: "removed build flag", args: []string{"--build"}, want: []string{"--build"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
		{name: "no cwd", args: []string{"--no-cwd", "hi"}, want: Options{NoCwd: true, Args: []string{"hi"}}},
		{name: "disabled", args: []string{"--no-sandbox"}, want: Options{Disable: true}},
		{name: "dry run", args: []string{"--dry-run"}, want: Options{DryRun: true}},
		// Only leading flags are launcher flags; the rest belong to tau.
		{name: "later flag", args: []string{"hi", "--no-cwd"}, want: Options{Args: []string{"hi", "--no-cwd"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := parse(tc.args)
			if strings.Join(got.Args, " ") != strings.Join(tc.want.Args, " ") ||
				got.Disable != tc.want.Disable ||
				got.DryRun != tc.want.DryRun || got.NoCwd != tc.want.NoCwd {
				t.Fatalf("parse(%q) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

// parsed is parse for call sites that only use flags known to be valid.
func parsed(t *testing.T, args []string) Options {
	t.Helper()
	opts := parse(args)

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
	// The code under test sets it; t.Setenv restores it afterwards.
	t.Setenv(NoSandboxEnv, "")
	_ = os.Unsetenv(NoSandboxEnv)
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
	for _, arg := range []string{"--dry-run", "--no-cwd"} {
		if code := mainOn(t, host{}, []string{"--no-sandbox", arg}, io.Discard, io.Discard, func([]string) int {
			t.Errorf("%s reached the inner tau", arg)

			return 0
		}); code != 1 {
			t.Fatalf("%s with --no-sandbox: Main = %d, want a usage error", arg, code)
		}
	}
}

// mainOn runs one launch request for the host the test names, which parse would
// otherwise read from the machine the suite runs on. A zero host means the test
// process is in no boundary, wherever the suite runs.
func mainOn(t *testing.T, h host, args []string, stdout, stderr io.Writer, run func([]string) int) int {
	t.Helper()
	opts := parse(args)
	opts.host = h

	// Report a launcher error as main does.
	code, err := execute(opts, nil, stdout, stderr, run)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	return code
}

func TestMainInsideContainerRunsInProcess(t *testing.T) {
	// The code under test sets it; t.Setenv restores it afterwards.
	t.Setenv(NoSandboxEnv, "")
	_ = os.Unsetenv(NoSandboxEnv)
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
	}); code != 1 || !strings.Contains(stderr.String(), "launches none") {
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
	// The code under test sets it; t.Setenv restores it afterwards.
	t.Setenv(NoSandboxEnv, "")
	_ = os.Unsetenv(NoSandboxEnv)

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

func TestMainHelpAndVersionDoNotNeedSandboxExec(t *testing.T) {
	for _, arg := range []string{"-h", "--help", "help", "-v", "--version"} {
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
	newFixture(t)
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
	// The code under test sets it; t.Setenv restores it afterwards.
	t.Setenv(NoSandboxEnv, "")
	_ = os.Unsetenv(NoSandboxEnv)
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
	newFixture(t)
	t.Setenv(NoSandboxEnv, "")
	t.Setenv(SandboxedEnv, "1")
	var stdout bytes.Buffer
	if code := mainOn(t, free, []string{"--dry-run"}, &stdout, io.Discard, func([]string) int {
		t.Error("a stale variable skipped the launch")

		return 1
	}); code != 0 || !strings.HasPrefix(stdout.String(), "env ") {
		t.Fatalf("stale variable: Main = %d, stdout = %q", code, stdout.String())
	}
}

// /tmp is always writable, and so is every directory the host's tools keep
// their caches in: what one downloads or builds the other finds. Programs, which
// live next to some of them, are not.
func TestPlanSharesTempAndCachesWithTheHost(t *testing.T) {
	f := newFixture(t)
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

// $HOME spelled in another case is still $HOME on a case-insensitive volume,
// and the profile matches it all the same, so it stays read-only.
func TestPlanKeepsHomeReadOnlyInAnyCase(t *testing.T) {
	f := newFixture(t)
	other := filepath.Join(f.base, strings.ToUpper(filepath.Base(f.home)))
	if _, err := os.Stat(other); err != nil {
		t.Skip("this volume is case-sensitive")
	}
	t.Chdir(other)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if p.Project != "" || has(p.Writable, other) {
		t.Fatalf("writable = %v, project = %q, want $HOME left read-only", p.Writable, p.Project)
	}
}

// A cache that resolves to $HOME, such as one a session replaced with a link
// before the profile kept it in place, or a variable naming the root, does not
// open the home directory.
func TestPlanRefusesACacheThatHoldsHome(t *testing.T) {
	f := newFixture(t)
	if err := os.Symlink(f.home, filepath.Join(f.home, ".npm")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOCACHE", "/")
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{f.home, "/"} {
		if has(p.Writable, path) {
			t.Errorf("writable = %v, want %s left out", p.Writable, path)
		}
	}
}

// The next launch resolves the writable roots again, so the profile keeps them
// from being removed or replaced by links, and lets a missing parent be made as
// a directory only.
func TestPlanKeepsWritableRootsInPlace(t *testing.T) {
	f := newFixture(t)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	roots, parents := literals(p.Writable), literals(p.Creatable)
	profile := p.profile()
	for _, want := range []string{
		"(deny file-write-unlink " + roots + ")",
		"(deny file-write-create (require-all (vnode-type SYMLINK) (require-any " + roots + ")))",
		"(allow file-write-create (require-all (vnode-type DIRECTORY) (require-any " + parents + ")))",
	} {
		if !strings.Contains(profile, want+"\n") {
			t.Errorf("profile lacks %s:\n%s", want, profile)
		}
	}
	if strings.Contains(profile, "(allow file-write-create (literal") {
		t.Errorf("profile lets a parent be created as anything:\n%s", profile)
	}
}

func TestPlanFollowsGoCacheSettings(t *testing.T) {
	f := newFixture(t)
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

// The launch directory is writable unless the session is read-only; the
// scratch directories live in the state directory, which always is.
func TestPlanIsAWriteFence(t *testing.T) {
	f := newFixture(t)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if !has(p.Writable, f.state) {
		t.Errorf("writable = %v, want %s", p.Writable, f.state)
	}
	if !has(p.Writable, f.cwd) || p.Project != f.cwd {
		t.Errorf("writable = %v, project = %q, want the launch directory", p.Writable, p.Project)
	}
	ro, err := newLaunch(Options{ReadOnly: true}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if has(ro.Writable, f.cwd) || ro.Project != "" {
		t.Errorf("read-only writable = %v, want the launch directory left out", ro.Writable)
	}
	if p.Dir != f.cwd {
		t.Errorf("dir = %s, want tau to start in %s", p.Dir, f.cwd)
	}
	profile := p.profile()
	for _, rule := range []string{"file-read", "signal", "process-info"} {
		if strings.Contains(profile, rule) {
			t.Errorf("profile restricts %q without --no-cwd:\n%s", rule, profile)
		}
	}
	// The network is the host's too, but for the socket a process outside the
	// profile listens on: that is the one rule a tmux server needs.
	for _, line := range strings.Split(profile, "\n") {
		if strings.Contains(line, "network") && !strings.Contains(line, "(remote unix-socket") {
			t.Errorf("profile restricts the network beyond the tmux sockets: %s", line)
		}
	}
}

// --no-cwd hides the launch directory's contents, starts tau in its state
// directory and tells it so.
func TestPlanNoCwdHidesTheLaunchDirectory(t *testing.T) {
	f := newFixture(t)
	p, err := newLaunch(Options{NoCwd: true}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if !has(p.Hidden, f.cwd) {
		t.Errorf("hidden = %v, want %s", p.Hidden, f.cwd)
	}
	if p.Dir != f.state {
		t.Errorf("dir = %s, want %s", p.Dir, f.state)
	}
	if !has(p.Env, NoCwdEnv+"="+f.cwd) {
		t.Errorf("env = %v, want %s naming %s", p.Env, NoCwdEnv, f.cwd)
	}
	if len(p.Readable) > 0 {
		t.Errorf("readable = %v, want nothing re-allowed outside the hidden directory", p.Readable)
	}
}

// A launch from $HOME with --no-cwd hides the home directory, but tau's state,
// the caches and the programs on PATH under it stay readable, or nothing would
// run.
func TestPlanNoCwdFromHomeKeepsWhatTauNeeds(t *testing.T) {
	f := newFixture(t)
	bin := filepath.Join(f.home, ".cargo", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin")
	t.Setenv("XDG_STATE_HOME", filepath.Join(f.home, ".local", "state"))
	t.Chdir(f.home)
	p, err := newLaunch(Options{NoCwd: true}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{bin, filepath.Join(f.home, ".local", "state", "tau"), filepath.Join(f.home, ".cache")} {
		if !has(p.Readable, path) {
			t.Errorf("readable = %v, want %s", p.Readable, path)
		}
	}
	if has(p.Readable, "/usr/bin") {
		t.Errorf("readable = %v, want only paths inside the hidden directory", p.Readable)
	}
}

func TestPlanNoCwdRefusesRoot(t *testing.T) {
	f := newFixture(t)
	t.Chdir("/")
	if _, err := newLaunch(Options{NoCwd: true}, f.binary); err == nil || !strings.Contains(err.Error(), "whole filesystem") {
		t.Fatalf("newLaunch = %v, want a refusal", err)
	}
}

// The environment is the host's: the sandbox adds two entries and takes nothing
// away, so tools find the same caches, credentials and settings they do outside.
func TestPlanAddsToTheEnvironmentOnly(t *testing.T) {
	f := newFixture(t)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Env, " "); got != "GIT_OPTIONAL_LOCKS=0 "+SandboxedEnv+"=1" {
		t.Fatalf("added environment = %q", got)
	}
}
