// Package fsutil holds the filesystem predicates and tau's state paths.
package fsutil

import (
	"os"
	"path/filepath"
	"strings"
)

// Within reports whether path is dir or below it.
func Within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)

	return err == nil && (rel == "." || !strings.HasPrefix(rel, ".."))
}

// Exists reports whether path exists.
func Exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

// IsDir reports whether path exists and is a directory.
func IsDir(path string) bool {
	fi, err := os.Stat(path)

	return err == nil && fi.IsDir()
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

// SessionDir holds the session transcripts.
func SessionDir() string {
	return filepath.Join(StateDir(), "sessions")
}

// ScratchRoot holds the per-session scratch directories.
func ScratchRoot() string {
	return filepath.Join(StateDir(), "scratch")
}

// ScratchDir is the one directory a session's tools write to, named after its
// transcript.
func ScratchDir(session string) string {
	return filepath.Join(ScratchRoot(), session)
}
