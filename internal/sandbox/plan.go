package sandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	image = "localhost/tau:latest"
	// noPodman is the one wording for the one problem, wherever it is noticed.
	noPodman = "the sandbox needs podman on PATH; pass --no-sandbox to run without it"
)

// raycastClipboard is the macOS Raycast clipboard directory, below the resolved
// $HOME. It is the only Raycast path the sandbox exposes.
var raycastClipboard = filepath.Join("Library", "Application Support", "com.raycast.macos", "clipboard")

// hostOS is the host the launch is planned for. It is a variable so tests on any
// CI OS can plan the macOS mount without pretending to be macOS.
var hostOS = runtime.GOOS

type mount struct {
	src, dst string
	ro       bool
}

func (m mount) spec() string {
	spec := "type=bind,src=" + m.src + ",dst=" + m.dst
	if m.ro {
		return spec + ",ro"
	}

	return spec
}

// launch is one resolved container launch: the paths it mounts, the environment
// it forwards and the arguments tau receives inside.
type launch struct {
	WorkDir string
	Home    string
	State   string
	// Binary is the prebuilt Linux companion, always mounted as the entrypoint.
	Binary string
	Mounts []mount
	// Warnings are planning problems that skip an optional mount without
	// stopping the launch.
	Warnings []string
	Env      []string
	Extra    []string // TAU_SANDBOX_ARGS, raw Podman options
	Args     []string

	tty     bool
	mounted map[string]bool
}

// newLaunch resolves everything the container needs. It creates the directories it
// will mount but runs neither Go nor Podman.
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
	if within(home, work) {
		return nil, errors.New("workdir contains $HOME, cd into a project")
	}

	state := StateDir()
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, fmt.Errorf("state directory: %w", err)
	}
	if state, err = filepath.EvalSymlinks(state); err != nil {
		return nil, err
	}

	p := &launch{
		WorkDir: work,
		Home:    home,
		State:   state,
		Args:    opts.Args,
		Binary:  binary,
		tty:     tty(),
		mounted: make(map[string]bool),
	}
	p.Extra = strings.Fields(os.Getenv("TAU_SANDBOX_ARGS"))

	g := gitRepo(work)
	// A bare repository has no working tree: the launch directory is its Git
	// directory, so it holds metadata only and must not be mounted writable.
	bare := g.dir != "" && g.top == ""

	if err := p.addMount(work, work, bare); err != nil {
		return nil, err
	}
	if err := p.addMount(state, state, false); err != nil {
		return nil, err
	}

	// The .env files are masked individually, on top of the workdir mount. The
	// engine sorts mounts parent-first, so the mask is what hides the contents,
	// not the order they are listed in.
	for _, f := range envFiles(work) {
		if err := p.addMount("/dev/null", f, true); err != nil {
			return nil, err
		}
	}

	// Git metadata is read-only as a whole, which is what keeps hooks, config
	// and the index out of reach. A worktree's .git is a file, and a nested
	// launch inherits only metadata.
	switch {
	case g.dir != "":
		if g.top != "" {
			if err := p.addMount(filepath.Join(g.top, ".git"), filepath.Join(g.top, ".git"), true); err != nil {
				return nil, err
			}
		}
		if err := p.addMount(g.common, g.common, true); err != nil {
			return nil, err
		}
		if !within(g.dir, g.common) {
			if err := p.addMount(g.dir, g.dir, true); err != nil {
				return nil, err
			}
		}
	case exists(filepath.Join(work, ".git")):
		// No usable host Git to resolve with; still never expose a writable .git.
		if err := p.addMount(filepath.Join(work, ".git"), filepath.Join(work, ".git"), true); err != nil {
			return nil, err
		}
	}

	// Project guidance loads from the project root down to the working
	// directory, so a nested launch needs the ancestor files too.
	if err := p.addInstructionMounts(work, g.top); err != nil {
		return nil, err
	}

	if gitconfig := filepath.Join(home, ".gitconfig"); exists(gitconfig) {
		if err := p.addMount(gitconfig, gitconfig, true); err != nil {
			return nil, err
		}
	}
	if skills := filepath.Join(home, ".agents", "skills"); isDir(skills) {
		if err := p.addMount(skills, skills, true); err != nil {
			return nil, err
		}
	}
	if err := p.addMount(p.Binary, "/usr/local/bin/tau", true); err != nil {
		return nil, err
	}

	if err := p.addRaycastClipboard(home); err != nil {
		return nil, err
	}

	// Git reads hooks and included config from paths that may sit outside the
	// metadata mount, including inside the writable workdir.
	if err := p.protectGitPaths(work, g); err != nil {
		return nil, err
	}

	p.Env = environment(home, state)

	return p, nil
}

// addMount records one mount. A later read-only request is never dropped in
// favor of an existing writable mount, and a writable request never replaces a
// read-only one: either would weaken the boundary while the plan still claimed
// otherwise.
func (p *launch) addMount(src, dst string, ro bool) error {
	if existing, ok := p.mounted[dst]; ok {
		if ro && !existing {
			return fmt.Errorf("cannot mount %s read-only: it is already mounted writable", dst)
		}

		return nil
	}
	p.mounted[dst] = ro
	p.Mounts = append(p.Mounts, mount{src: src, dst: dst, ro: ro})

	return nil
}

// instructionName matches the one file name the agent reads as project
// guidance.
const instructionName = "AGENTS.md"

// addInstructionMounts mounts the AGENTS.md files between the project root and
// the working directory read-only. Guidance loads from the root down to the
// working directory, but a nested launch mounts only that directory, so without
// these the ancestor files would be silently skipped. These files are the only
// ancestor working files the launch reveals.
func (p *launch) addInstructionMounts(work, root string) error {
	if root == "" {
		return nil
	}
	// The climb starts above the working directory, whose own file is already
	// inside the writable workdir mount, and stops at the project root.
	for dir := filepath.Dir(work); within(dir, root); dir = filepath.Dir(dir) {
		path := filepath.Join(dir, instructionName)
		switch fi, err := os.Lstat(path); {
		case err == nil && fi.Mode()&os.ModeSymlink != 0:
			// Following it could reveal a file from anywhere on the host.
			p.warn(fmt.Sprintf("project guidance %s is a symlink; not mounting it", path))
		case err == nil && fi.Mode().IsRegular():
			if err := p.addMount(path, path, true); err != nil {
				return err
			}
		}
		if dir == root {
			break
		}
	}

	return nil
}

// addRaycastClipboard mounts the macOS Raycast clipboard directory read-only at
// its real path, so a path copied from Raycast works without rewriting it. The
// directory is optional: absence is silent, and anything unusable is skipped
// with a warning instead of stopping the launch.
func (p *launch) addRaycastClipboard(home string) error {
	if hostOS != "darwin" {
		return nil
	}

	dir := filepath.Join(home, raycastClipboard)
	// Never follow a symlink below home: it could point at a directory far
	// broader than the clipboard.
	rel, err := filepath.Rel(home, dir)
	if err != nil {
		p.warn(fmt.Sprintf("raycast clipboard %s is outside $HOME; not mounting it", dir))

		return nil
	}
	cur := home
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			p.warn(fmt.Sprintf("raycast clipboard %s is not readable (%v); not mounting it", dir, err))

			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			p.warn(fmt.Sprintf("raycast clipboard %s has a symlinked path component; not mounting it", dir))

			return nil
		}
		if !fi.IsDir() && i < len(parts)-1 {
			p.warn(fmt.Sprintf("raycast clipboard %s has a non-directory path component; not mounting it", dir))

			return nil
		}
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		if err == nil {
			p.warn(fmt.Sprintf("raycast clipboard %s is not a directory; not mounting it", dir))
		} else if !errors.Is(err, os.ErrNotExist) {
			p.warn(fmt.Sprintf("raycast clipboard %s is not accessible (%v); not mounting it", dir, err))
		}

		return nil
	}

	// Writability at or below the clipboard would defeat the read-only mount.
	if within(p.WorkDir, dir) {
		return fmt.Errorf("workdir %s is inside the Raycast clipboard directory %s; cd into a project outside it", p.WorkDir, dir)
	}
	if within(p.State, dir) {
		return fmt.Errorf("state directory %s is inside the Raycast clipboard directory %s; move XDG_STATE_HOME outside it", p.State, dir)
	}

	if err := p.addMount(dir, dir, true); err != nil {
		return err
	}
	return nil
}

// warn records a problem that skipped an optional mount.
func (p *launch) warn(msg string) {
	p.Warnings = append(p.Warnings, msg)
}

// argv is the Podman command line, with this process's tau arguments at the end.
func (p *launch) argv() []string {
	argv := []string{"podman", "run", "--rm", "--init", "--pull=never"}
	if p.tty {
		argv = append(argv, "-it")
	} else {
		argv = append(argv, "-i")
	}
	argv = append(argv,
		// The TUI owns ctrl-p; Podman's detach sequence would steal it.
		"--detach-keys=",
		"--userns=keep-id", "--cap-drop=all",
		"--security-opt", "no-new-privileges",
		"--security-opt", "label=disable",
		"--read-only",
		"--tmpfs=/tmp:rw,exec,mode=1777",
		"--mount", "type=tmpfs,dst="+p.Home+",tmpfs-mode=0755,exec,U=true",
		// Named volumes survive --rm.
		"--mount", "type=volume,src=tau-go-mod,dst=/tmp/go/pkg/mod",
		"--mount", "type=volume,src=tau-go-build,dst=/tmp/go-cache",
		"-w", p.WorkDir,
	)
	for _, e := range p.Env {
		argv = append(argv, "-e", e)
	}
	for _, m := range p.Mounts {
		argv = append(argv, "--mount", m.spec())
	}
	argv = append(argv, p.Extra...)
	argv = append(argv, image)
	argv = append(argv, p.Args...)

	return argv
}

// environment is a short allowlist, not a copy of the host's.
func environment(home, state string) []string {
	term := os.Getenv("TERM")
	// The pty is Podman's and the image carries Debian's minimal terminfo, which
	// has no entry for kitty, ghostty, wezterm or tmux-256color. Advertising a
	// base the image knows lets COLORTERM carry the truecolor bit.
	if term == "" || term == "dumb" {
		term = "dumb"
	} else {
		term = "xterm-256color"
	}

	env := []string{
		"HOME=" + home,
		"GOPATH=/tmp/go",
		"GOCACHE=/tmp/go-cache",
		"GIT_DISCOVERY_ACROSS_FILESYSTEM=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=safe.directory",
		"GIT_CONFIG_VALUE_0=*",
		"TERM=" + term,
		// The state directory's resolved path, not the host's spelling of it:
		// inside, StateDir re-derives it from this and the ephemeral $HOME, and
		// a symlinked parent on the host would otherwise name a different path.
		"XDG_STATE_HOME=" + filepath.Dir(state),
		// The container it launches is the one boundary tau can vouch for.
		SandboxedEnv + "=1",
	}
	// A forwarded name cannot override a value set here: TAU_SANDBOX_ENV naming
	// HOME or XDG_STATE_HOME would otherwise disagree with the mounts.
	fixed := make(map[string]bool, len(env))
	for _, entry := range env {
		fixed[strings.SplitN(entry, "=", 2)[0]] = true
	}
	for _, name := range forwarded() {
		if !fixed[name] {
			env = append(env, name)
		}
	}

	return env
}

// forwarded names the variables the container inherits from the host. Each is
// passed by name, so Podman reads its value from this process.
func forwarded() []string {
	names := []string{
		"COLORTERM", "NO_COLOR", "LANG", "LC_ALL", "TZ",
		"TAU_MODEL", "TAU_BASE_URL", "TAU_REASONING_EFFORT", "TAU_SYSTEM_PROMPT_FILE",
		"DEEPSEEK_API_KEY", "GH_TOKEN", "GITHUB_TOKEN",
	}
	names = append(names, strings.Fields(os.Getenv("TAU_SANDBOX_ENV"))...)

	var out []string
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if _, ok := os.LookupEnv(name); ok {
			out = append(out, name)
		}
	}

	return out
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
	// --show-toplevel fails there while the metadata still needs mounting.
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
	if resolved, err := filepath.EvalSymlinks(info.common); err == nil {
		info.common = resolved
	}

	return info
}

// within reports whether path is dir or below it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)

	return err == nil && (rel == "." || !strings.HasPrefix(rel, ".."))
}

func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)

	return err == nil && fi.IsDir()
}
