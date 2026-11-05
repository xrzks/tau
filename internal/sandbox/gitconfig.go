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

// protectGitPaths pins the effective core.hooksPath and every include target
// that lives in a writable mount. Both are read by the host's Git outside the
// metadata mount, so leaving a target writable would let a hook or an included
// config be planted from inside the sandbox.
func (p *launch) protectGitPaths(work string, g gitInfo) error {
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}

	// A relative hooksPath is relative to where the hooks run: the worktree
	// root, or the Git directory in a bare repository.
	base := gitBase(work, g)

	if hooks := strings.TrimRight(output("git", "-C", work, "config", "-z", "--path", "--get", "core.hooksPath"), "\x00"); hooks != "" {
		if err := p.protectGitTarget("core.hooksPath", hooks, base); err != nil {
			return err
		}
	}

	// With -z a pair is the origin, then "key\nvalue". --includes follows the
	// chain, so a target named inside an included file is found too, and the
	// regexp reaches an includeIf target, which the host's Git reads just like a
	// plain include while a lookup of include.path never reports it. A relative
	// value is relative to the file that names it, which --show-origin identifies
	// relative to base.
	fields := strings.Split(output("git", "-C", work, "config", "-z", "--includes",
		"--show-origin", "--path", "--get-regexp", `^include(if\..*)?\.path$`), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		origin, pair := fields[i], fields[i+1]
		_, target, ok := strings.Cut(pair, "\n")
		if !ok || target == "" {
			continue
		}
		if !filepath.IsAbs(target) {
			origin = strings.TrimPrefix(origin, "file:")
			if !filepath.IsAbs(origin) {
				origin = filepath.Join(base, origin)
			}
			target = filepath.Join(filepath.Dir(origin), target)
		}
		if err := p.protectGitTarget("include.path", target, base); err != nil {
			return err
		}
	}

	return nil
}

// gitBase is the directory Git resolves the relative paths it prints against:
// the worktree root, or the Git directory in a bare repository.
func gitBase(work string, g gitInfo) string {
	switch {
	case g.top != "":
		return g.top
	case g.dir != "":
		return g.dir
	}

	return work
}

// protectGitTarget makes one resolved path read-only, or refuses the launch when
// the writable copy cannot be pinned. A path outside every writable mount needs
// no protection: it is either another read-only mount or invisible inside.
func (p *launch) protectGitTarget(name, target, base string) error {
	if target == "" {
		return nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(base, target)
	}
	target = filepath.Clean(target)
	resolved, followed := canonicalPath(target)

	// The mount that would hide a path from writes may sit at the path Git
	// names or at the real path behind a symlink.
	if p.readOnly(target) || p.readOnly(resolved) {
		return nil
	}

	where := p.writableRoot(resolved)
	if where == "" {
		// A symlink that is itself writable can be retargeted at a writable
		// path even when it currently points somewhere safe.
		if followed {
			if lexical := p.writableRoot(target); lexical != "" {
				return fmt.Errorf("%s target %s is a symlink inside the writable %s; point it at a real path or move it outside", name, target, lexical)
			}
		}

		return nil
	}
	if followed && p.writableRoot(target) != "" {
		return fmt.Errorf("%s target %s is a symlink inside the writable %s; point it at a real path or move it outside", name, target, p.writableRoot(target))
	}

	if _, err := os.Lstat(resolved); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s target %s is inside the writable %s and does not exist; create it before launching or move it outside", name, resolved, where)
		}

		return fmt.Errorf("%s target %s is inside the writable %s and cannot be inspected (%v); cannot mount it read-only", name, resolved, where, err)
	}
	if err := p.addMount(resolved, resolved, true); err != nil {
		return fmt.Errorf("%s target %s is inside the writable %s and cannot be mounted read-only: %w", name, resolved, where, err)
	}

	return nil
}

// writableRoot names the writable mount that contains path, or returns the
// empty string when no writable mount does.
func (p *launch) writableRoot(path string) string {
	switch {
	case fsutil.Within(path, p.WorkDir):
		return "workdir " + p.WorkDir
	case fsutil.Within(path, p.State):
		return "state directory " + p.State
	}

	return ""
}

// readOnly reports whether an existing read-only mount already covers path.
func (p *launch) readOnly(path string) bool {
	for _, m := range p.Mounts {
		if m.ro && fsutil.Within(path, m.dst) {
			return true
		}
	}

	return false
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
