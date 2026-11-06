package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// executable resolves this very program, not a symlink used to invoke it or the
// working directory. The sandboxed copy is the same file, so there is nothing
// beside it to build or install.
func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot locate tau: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", fmt.Errorf("cannot resolve tau executable: %w", err)
	}

	return exe, nil
}

// prepare checks the prerequisites. Nothing is built or installed.
func (p *launch) prepare() error {
	if fi, err := os.Stat(sandboxExec); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s", noSandboxExec)
	}
	fi, err := os.Stat(p.Binary)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("tau executable %s is missing or not executable", p.Binary)
	}

	return nil
}

// seatbeltConfined reports whether this process already runs under a Seatbelt
// profile. A profile cannot be applied inside another, and sandbox-exec says so
// by name, which tells that refusal from every other way it can fail.
func seatbeltConfined() bool {
	out, _ := exec.Command(sandboxExec, "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput()

	return strings.Contains(string(out), "sandbox_apply: Operation not permitted")
}

// command renders the plan as a reusable shell command line for --dry-run. The
// environment is inherited, so only what the launch adds is spelled out; the
// output holds no credential.
func (p *launch) command() string {
	words := []string{"env"}
	for _, entry := range p.Env {
		words = append(words, shellQuote(entry))
	}
	for _, arg := range p.argv() {
		words = append(words, shellQuote(arg))
	}

	return strings.Join(words, " ")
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
