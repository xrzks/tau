package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/xrzks/tau/internal/fsutil"
)

// sandboxExec is named by absolute path, so a PATH entry cannot stand in for the
// one program that applies the profile. It is a variable only for tests.
var sandboxExec = "/usr/bin/sandbox-exec"

// noSandboxExec is the one wording for the one problem, wherever it is noticed.
const noSandboxExec = "the sandbox needs /usr/bin/sandbox-exec, which only macOS has; pass --no-sandbox to run without it"

// launch is one resolved sandboxed launch: the paths the profile lets tau
// write, the paths it keeps unwritable and the arguments tau receives. The
// sandbox only guards against accidental writes, so nothing is hidden from
// reading.
type launch struct {
	WorkDir string
	State   string
	// Binary is this very executable, which is what runs inside the profile.
	Binary string

	// Writable are the subpaths tau may change: the project, its own state, the
	// temporary directories and the caches it shares with the host.
	Writable []string
	// Creatable are directories tau may create but not otherwise change: the
	// parents of a shared cache that a fresh machine does not have yet, such as
	// ~/go above ~/go/pkg/mod. Moving or removing them stays refused.
	Creatable []string
	// ReadOnly are the subpaths that stay unwritable, even below a writable one.
	// They win over Writable.
	ReadOnly []string

	// Env are the NAME=value entries added to the environment tau inherits.
	Env []string
	// Extra are raw profile rules from TAU_SANDBOX_PROFILE, appended last.
	Extra string
	Args  []string
}

// newLaunch resolves everything the profile needs. It creates the state
// directory but runs neither Git's writers nor sandbox-exec.
func newLaunch(opts Options, binary string) (*launch, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("cannot resolve $HOME: %w", err)
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return nil, fmt.Errorf("cannot resolve $HOME: %w", err)
	}

	work := opts.Scratch
	if work == "" {
		if work, err = os.Getwd(); err != nil {
			return nil, err
		}
	} else if err := os.MkdirAll(work, 0o755); err != nil {
		return nil, fmt.Errorf("scratch directory: %w", err)
	}
	if work, err = filepath.Abs(work); err != nil {
		return nil, err
	}
	if work, err = filepath.EvalSymlinks(work); err != nil {
		return nil, err
	}
	if fsutil.Within(home, work) {
		return nil, errors.New("workdir contains $HOME, cd into a project")
	}

	state := fsutil.StateDir()
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, fmt.Errorf("state directory: %w", err)
	}
	if state, err = filepath.EvalSymlinks(state); err != nil {
		return nil, err
	}

	p := &launch{
		WorkDir: work,
		State:   state,
		Binary:  binary,
		Args:    opts.Args,
		Extra:   os.Getenv("TAU_SANDBOX_PROFILE"),
		Env: []string{
			// The index is read-only, so Git must not try to refresh it.
			"GIT_OPTIONAL_LOCKS=0",
			// The profile the launcher sets is the one boundary tau can vouch for.
			SandboxedEnv + "=1",
		},
	}

	g := gitRepo(work)
	// A bare repository has no working tree: the launch directory is its Git
	// directory, so it holds metadata only and must not be writable.
	bare := g.dir != "" && g.top == ""

	if !bare {
		p.allowWrite(work)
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

	// Git metadata is unwritable as a whole, which is what keeps the index, refs
	// and history out of accidental reach. A worktree's .git is a file, and a
	// nested launch inherits only metadata.
	switch {
	case g.dir != "":
		if g.top != "" {
			p.keepReadOnly(filepath.Join(g.top, ".git"))
		}
		p.keepReadOnly(g.common)
		if !fsutil.Within(g.dir, g.common) {
			p.keepReadOnly(g.dir)
		}
	case fsutil.Exists(filepath.Join(work, ".git")):
		// No usable host Git to resolve with; still never leave a writable .git.
		p.keepReadOnly(filepath.Join(work, ".git"))
	}

	// Environment files hold secrets that are easy to overwrite by accident.
	for _, f := range envFiles(work) {
		p.keepReadOnly(f)
	}

	return p, nil
}

// sharedDirs are the places tau writes that the host's own tools use too, so a
// module downloaded or a package built in one is not downloaded or built again
// in the other: the temporary directories and the tool caches. They are
// writable whether or not they exist yet. Only caches are here: ~/go/bin and the
// like, which hold programs, are not.
func sharedDirs(home string) []string {
	dirs := []string{
		"/private/tmp",
		"/private/var/tmp",
		// The user's temporary and cache folders, which TMPDIR and the system
		// frameworks resolve into.
		"/private/var/folders",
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
		dirs = append(dirs, vp)
	}
	if cache := os.Getenv("GOCACHE"); cache != "" {
		dirs = append(dirs, cache)
	}

	var out []string
	for _, dir := range dirs {
		out = append(out, resolved(dir))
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

// keepReadOnly makes a subpath unwritable even where a writable one contains it.
// A symlink is pinned at both ends, because either could otherwise be swapped.
func (p *launch) keepReadOnly(path string) {
	for _, each := range []string{path, resolved(path)} {
		p.ReadOnly = appendNew(p.ReadOnly, each)
	}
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

// envFiles lists the .env files directly in dir; examples carry no secret.
func envFiles(dir string) []string {
	var out []string
	for _, pattern := range []string{".env", ".env.*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			continue
		}
		for _, f := range matches {
			switch filepath.Ext(f) {
			case ".example", ".sample", ".template":
				continue
			}
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
				out = append(out, f)
			}
		}
	}

	return out
}

// gitInfo is the metadata discovery needs, resolved on the host.
type gitInfo struct {
	dir    string // --absolute-git-dir
	common string // --git-common-dir
	top    string // --show-toplevel
}

func gitRepo(work string) gitInfo {
	if _, err := exec.LookPath("git"); err != nil {
		return gitInfo{}
	}
	// Two calls: a bare repository has a Git directory but no worktree, so
	// --show-toplevel fails there while the metadata still needs protecting.
	dirs := strings.Split(strings.TrimRight(output("git", "-C", work, "rev-parse",
		"--absolute-git-dir", "--git-common-dir"), "\n"), "\n")
	if len(dirs) != 2 || dirs[0] == "" {
		return gitInfo{}
	}
	info := gitInfo{
		dir:    dirs[0],
		common: dirs[1],
		top:    strings.TrimRight(output("git", "-C", work, "rev-parse", "--show-toplevel"), "\n"),
	}
	if !filepath.IsAbs(info.common) {
		info.common = filepath.Join(work, info.common)
	}
	info.common = resolved(info.common)

	return info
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
