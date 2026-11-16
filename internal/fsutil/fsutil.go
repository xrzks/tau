// Package fsutil holds the filesystem predicates and tau's state paths.
package fsutil

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Within reports whether path is dir or below it.
func Within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)

	return err == nil && (rel == "." || !strings.HasPrefix(rel, ".."))
}

// Editable reports whether a launch directory may be made writable: not the
// root, and not $HOME or a directory above it, which would open the whole home
// directory to writes. The sandbox and the editing tools ask the same question.
func Editable(dir string) bool {
	if filepath.Clean(dir) == "/" {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}

	return !Within(home, dir) && !Holds(dir, home)
}

// Holds reports whether dir is path or one of its ancestors, compared by the
// file each names rather than by spelling. On a case-insensitive volume
// /users/me is $HOME as much as /Users/me is, and so is a firmlinked
// spelling under /System/Volumes/Data; the shell keeps whichever was typed in
// $PWD, and the sandbox profile matches it all the same.
func Holds(dir, path string) bool {
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(want, info) {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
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

// SnapshotRoot holds the per-session repositories that record the launch
// directory before and after each turn.
func SnapshotRoot() string {
	return filepath.Join(StateDir(), "snapshots")
}

// SnapshotDir is one session's snapshot repository, named after its transcript.
func SnapshotDir(session string) string {
	return filepath.Join(SnapshotRoot(), session)
}

// MaxFileBytes bounds the bytes one file operation may touch, so a huge file
// cannot exhaust memory and a huge write cannot fill the disk.
const MaxFileBytes = 8 << 20

// sniffBytes bounds the prefix inspected when deciding whether a file is
// binary.
const sniffBytes = 8000

// ReadFileBounded reads a regular file, refusing anything over MaxFileBytes.
func ReadFileBounded(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > MaxFileBytes {
		return nil, fmt.Errorf("%s is %d bytes; the limit is %d bytes", path, info.Size(), MaxFileBytes)
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("%s exceeds the %d byte limit", path, MaxFileBytes)
	}

	return data, nil
}

// IsBinary reports whether data looks like something other than text: a NUL
// byte in its first few kilobytes.
func IsBinary(data []byte) bool {
	if len(data) > sniffBytes {
		data = data[:sniffBytes]
	}

	return bytes.IndexByte(data, 0) >= 0
}
