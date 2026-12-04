package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xrzks/tau/internal/fsutil"
)

// sandboxExec is named by absolute path, so a PATH entry cannot stand in for the
// one program that applies the profile. It is a variable only for tests.
var sandboxExec = "/usr/bin/sandbox-exec"

// noSandboxExec is the one wording for the one problem, wherever it is noticed.
const noSandboxExec = "the sandbox needs /usr/bin/sandbox-exec, which only macOS has; pass --no-sandbox to run without it"

// launch is one resolved sandboxed launch: the paths the profile lets tau
// write, the paths it hides from reading and the arguments tau receives.
type launch struct {
	WorkDir string
	State   string
	// Binary is this very executable, which is what runs inside the profile.
	Binary string
	// Dir is the working directory tau starts in: the launch directory, or the
	// state directory when the launch directory is hidden.
	Dir string

	// Writable are the subpaths tau may change: its own state, which holds the
	// scratch directories, the temporary directories, the caches it shares with
	// the host, and the launch directory when it is editable.
	Writable []string
	// Project is the launch directory when it is writable, whose .env files
	// and git config and hooks stay protected; empty otherwise.
	Project string
	// Creatable are directories tau may create but not otherwise change: the
	// parents of a shared cache that a fresh machine does not have yet, such as
	// ~/go above ~/go/pkg/mod. They can be made as directories only, never as
	// links, and moving or removing them stays refused.
	Creatable []string
	// Hidden are the subpaths whose contents cannot be read: the launch
	// directory under --no-cwd. Names and metadata stay visible, so a tool that
	// stats its way up the tree still works.
	Hidden []string
	// Readable are the subpaths inside a hidden one that stay readable: tau's
	// state, the caches, the programs on PATH and tau itself.
	Readable []string
	// Sockets are the directories tmux puts its server sockets in, which the
	// profile refuses to connect to. A server started before the sandbox runs
	// outside it, so asking it for a new window or a run-shell would be a write
	// made past the fence by a process the profile never covered.
	Sockets []string

	// Env are the NAME=value entries added to the environment tau inherits.
	Env []string
	// Extra are raw profile rules from TAU_SANDBOX_PROFILE, appended last.
	Extra string
	Args  []string
}

// newLaunch resolves everything the profile needs. It creates the state
// directory but does not run sandbox-exec.
func newLaunch(opts Options, binary string) (*launch, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to resolve $HOME: %w", err)
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, fmt.Errorf("failed to resolve $HOME: %w", err)
	}

	work, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if work, err = filepath.EvalSymlinks(work); err != nil {
		return nil, err
	}

	state := fsutil.StateDir()
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, fmt.Errorf("failed to resolve state directory: %w", err)
	}
	if state, err = filepath.EvalSymlinks(state); err != nil {
		return nil, err
	}

	p := &launch{
		WorkDir: work,
		State:   state,
		Binary:  binary,
		Dir:     work,
		Args:    opts.Args,
		Extra:   os.Getenv("TAU_SANDBOX_PROFILE"),
		Env: []string{
			// A read such as git status must not take the index lock, which
			// would race the user's own git.
			"GIT_OPTIONAL_LOCKS=0",
			// The profile the launcher sets is the one boundary tau can vouch for.
			SandboxedEnv + "=1",
		},
	}

	p.allowWrite(state)
	for _, path := range sharedDirs(home) {
		p.allowWrite(path)
		for dir := filepath.Dir(path); fsutil.Within(dir, home) && dir != home; dir = filepath.Dir(dir) {
			p.Creatable = appendNew(p.Creatable, dir)
		}
	}
	for _, path := range extraPaths("TAU_SANDBOX_WRITE") {
		p.allowWrite(path)
	}
	p.Sockets = socketDirs()

	switch {
	case opts.NoCwd:
		if err := p.hideWorkDir(); err != nil {
			return nil, err
		}
	case !opts.ReadOnly && fsutil.Editable(work):
		p.Project = work
		p.allowWrite(work)
	}

	return p, nil
}

// hideWorkDir keeps the launch directory's contents from being read. What tau
// needs to run stays readable even when the launch directory contains it, as it
// does for a launch from $HOME, and tau starts in its state directory, which is
// never hidden.
func (p *launch) hideWorkDir() error {
	if p.WorkDir == "/" {
		return errors.New("--no-cwd from / would hide the whole filesystem")
	}
	p.Hidden = []string{p.WorkDir}
	inside := func(path string) {
		if fsutil.Within(path, p.WorkDir) {
			p.Readable = appendNew(p.Readable, path)
		}
	}
	for _, path := range p.Writable {
		inside(path)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(dir) {
			inside(resolved(dir))
		}
	}
	inside(p.Binary)
	p.Dir = p.State
	p.Env = append(p.Env, NoCwdEnv+"="+p.WorkDir)

	return nil
}

// sharedDirs are the places tau writes that the host's own tools use too, so a
// module downloaded or a package built in one is not downloaded or built again
// in the other: the temporary directories and the tool caches. They are
// writable whether or not they exist yet. Only caches are here: ~/go/bin and the
// like, which hold programs, are not.
func sharedDirs(home string) []string {
	caches := []string{
		filepath.Join(home, "Library", "Caches"),
		filepath.Join(home, ".cache"),
		filepath.Join(home, ".npm"),
		filepath.Join(home, ".cargo", "registry"),
		filepath.Join(home, ".cargo", "git"),
		filepath.Join(home, "Library", "pnpm"),
		filepath.Join(home, ".local", "share", "pnpm"),
		// Vite+ installs the Node.js versions and package managers it resolves
		// into these.
		filepath.Join(home, ".local", "share", "vite-plus"),
		filepath.Join(home, ".local", "state", "vite-plus"),
		goModCache(home),
	}
	if vp := os.Getenv("VP_HOME"); vp != "" {
		caches = append(caches, vp)
	}
	if cache := os.Getenv("GOCACHE"); cache != "" {
		caches = append(caches, cache)
	}

	out := []string{
		"/private/tmp",
		"/private/var/tmp",
		// The user's temporary and cache folders, which TMPDIR and the system
		// frameworks resolve into.
		"/private/var/folders",
	}
	for _, dir := range caches {
		// A cache that resolves to $HOME or above it, through a link or a
		// variable set wrong, would open what the launch directory is refused
		// for.
		if real := resolved(dir); !fsutil.Holds(real, home) {
			out = append(out, real)
		}
	}

	return out
}

// socketDirs are the directories tmux keeps its server sockets in, by tmux's own
// rules: $TMUX_TMPDIR, else $TMPDIR, else the temporary directories, each with
// tmux-<uid> beneath. A server that outlived the shell it was started from runs
// outside every profile tau applies, so a command that can reach its socket has
// work done by a process the sandbox never covered. The profile refuses the
// connection; TAU_SANDBOX_PROFILE can grant it back.
func socketDirs() []string {
	bases := []string{os.Getenv("TMUX_TMPDIR")}
	if bases[0] == "" {
		bases = []string{os.Getenv("TMPDIR"), "/tmp", "/var/tmp"}
	}
	uid := "tmux-" + strconv.Itoa(os.Getuid())

	var out []string
	for _, base := range bases {
		if base != "" {
			out = appendNew(out, resolved(filepath.Join(base, uid)))
		}
	}

	return out
}

// goModCache is where Go keeps downloaded modules, by the same rules as go env.
func goModCache(home string) string {
	if dir := os.Getenv("GOMODCACHE"); dir != "" {
		return dir
	}
	gopath := filepath.Join(home, "go")
	if list := filepath.SplitList(os.Getenv("GOPATH")); len(list) > 0 && list[0] != "" {
		gopath = list[0]
	}

	return filepath.Join(gopath, "pkg", "mod")
}

// resolved is the real path the profile has to match, as far as it exists.
func resolved(path string) string {
	real, _ := canonicalPath(path)

	return real
}

// extraPaths reads a whitespace-separated list of absolute paths from an
// environment variable.
func extraPaths(name string) []string {
	var out []string
	for _, path := range strings.Fields(os.Getenv(name)) {
		if filepath.IsAbs(path) {
			out = append(out, resolved(path))
		}
	}

	return out
}

// allowWrite opens a subpath for writing.
func (p *launch) allowWrite(path string) {
	p.Writable = appendNew(p.Writable, path)
}

// appendNew keeps each path in a list once, so the profile does not repeat a
// rule.
func appendNew(list []string, path string) []string {
	for _, have := range list {
		if have == path {
			return list
		}
	}

	return append(list, path)
}

// argv is the sandbox-exec command line, with this process's tau arguments at
// the end.
func (p *launch) argv() []string {
	argv := []string{sandboxExec, "-p", p.profile(), p.Binary}

	return append(argv, p.Args...)
}

// canonicalPath resolves symlinks as far as the path exists and reports whether
// resolution changed the path.
func canonicalPath(path string) (string, bool) {
	clean := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved, resolved != clean
	}
	for dir := filepath.Dir(clean); ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			rel, err := filepath.Rel(dir, clean)
			if err == nil {
				resolved = filepath.Join(resolved, rel)

				return resolved, resolved != clean
			}

			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}

	return clean, false
}
