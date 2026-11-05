package sandbox

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// linuxBinary resolves the companion next to the actual executable, not the
// working directory or a symlink used to invoke tau. Startup never builds it.
func linuxBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot locate tau: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("cannot resolve tau executable: %w", err)
	}

	return filepath.Join(filepath.Dir(exe), "tau-linux"), nil
}

// prepare only checks prerequisites. Building binaries and images is explicit.
func (p *launch) prepare() error {
	fi, err := os.Stat(p.Binary)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("linux companion %s is missing or not executable; run: just build (install tau and tau-linux together)", p.Binary)
	}
	if _, err := exec.LookPath("podman"); err != nil {
		return fmt.Errorf("%s", noPodman)
	}
	if err := exec.Command("podman", "image", "exists", image).Run(); err != nil {
		return fmt.Errorf("cannot find sandbox image %s; check Podman is running and run: just sandbox-image", image)
	}

	return nil
}

// StateDir is tau's state directory: the one the CLI writes to and the one the
// launch mounts writable. Defined once so the two cannot drift.
func StateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "tau")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}

	return filepath.Join(home, ".local", "state", "tau")
}

// tty reports whether Podman should allocate a pty for the run.
func tty() bool {
	return isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()

	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// reportWarnings prints the planning problems that skipped optional mounts, so
// --dry-run exposes them too.
func (p *launch) reportWarnings(w io.Writer) {
	for _, warning := range p.Warnings {
		_, _ = fmt.Fprintf(w, "tau: %s\n", warning)
	}
}

// command renders the plan as a reusable shell command line for --dry-run.
func (p *launch) command() string {
	quoted := make([]string, 0, len(p.argv()))
	for _, arg := range p.argv() {
		quoted = append(quoted, shellQuote(arg))
	}

	return strings.Join(quoted, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	if !strings.ContainsFunc(s, func(r rune) bool {
		return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_/.=:,@%+", r)
	}) {
		return s
	}

	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// output runs a command and returns its stdout, or the empty string on failure.
func output(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}

	return string(out)
}
