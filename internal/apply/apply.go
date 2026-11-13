// Package apply makes the file changes the user approved. Inside tau's sandbox
// the launch directory is read-only to tau and to everything it runs, so the
// launcher, which stays outside the profile, makes them on tau's behalf over a
// socket that only tau's own process holds: a command tau runs never inherits
// it.
package apply

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

// Kind is one sort of change.
type Kind string

const (
	// Write replaces a file's content, creating it and its parent directories
	// when they do not exist.
	Write Kind = "write"
	// Remove deletes a file.
	Remove Kind = "remove"
	// Rename moves a file to a path that does not exist yet.
	Rename Kind = "rename"
)

// Op is one change to one file. Paths are absolute.
type Op struct {
	Kind Kind   `json:"kind"`
	Path string `json:"path"`
	// To is the destination of a rename.
	To string `json:"to,omitempty"`
	// Data is the content of a write.
	Data []byte `json:"data,omitempty"`
}

// Applier makes changes.
type Applier interface {
	Apply(op Op) error
}

// FDEnv names the descriptor of the launcher's socket in a sandboxed tau.
const FDEnv = "TAU_APPLY_FD"

// FromEnv returns the applier this process uses: the launcher's socket when the
// launcher passed one, or this process itself when nothing confines it. The
// descriptor is marked close-on-exec before anything else runs, so no command
// tau starts can reach the launcher.
func FromEnv() Applier {
	value := os.Getenv(FDEnv)
	if value == "" {
		return Local{}
	}
	_ = os.Unsetenv(FDEnv)
	fd, err := strconv.Atoi(value)
	if err != nil || fd < 3 {
		return failed{fmt.Errorf("%s=%q is not a descriptor", FDEnv, value)}
	}
	syscall.CloseOnExec(fd)

	return NewRemote(os.NewFile(uintptr(fd), "tau-apply"))
}

// failed refuses every change for one reason.
type failed struct{ err error }

func (f failed) Apply(Op) error { return f.err }

// Local makes changes in this process.
type Local struct{}

// Apply implements Applier.
func (Local) Apply(op Op) error {
	if !filepath.IsAbs(op.Path) || (op.Kind == Rename && !filepath.IsAbs(op.To)) {
		return fmt.Errorf("%s: path is not absolute", op.Path)
	}
	switch op.Kind {
	case Write:
		return writeFile(op.Path, op.Data)
	case Remove:
		return removeFile(op.Path)
	case Rename:
		return renameFile(op.Path, op.To)
	}

	return fmt.Errorf("%s: unknown change %q", op.Path, op.Kind)
}

// writeFile replaces a file through a temporary sibling, so a reader never sees
// it half written. A symlink is written through, and an existing file keeps its
// permissions.
func writeFile(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tau-*")
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	done = true

	return nil
}

// removeFile deletes a file or a symlink, never a directory.
func removeFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}

	return os.Remove(path)
}

// renameFile moves a file, refusing to replace whatever is at the destination.
func renameFile(from, to string) error {
	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", to)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}

	return os.Rename(from, to)
}

// response answers one request.
type response struct {
	Err string `json:"err,omitempty"`
}

// Remote asks the launcher to make changes.
type Remote struct {
	mu  sync.Mutex
	enc *json.Encoder
	dec *json.Decoder
}

// NewRemote returns an applier that sends its changes over conn.
func NewRemote(conn io.ReadWriter) *Remote {
	return &Remote{enc: json.NewEncoder(conn), dec: json.NewDecoder(bufio.NewReader(conn))}
}

// Apply implements Applier.
func (r *Remote) Apply(op Op) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.enc.Encode(op); err != nil {
		return fmt.Errorf("launcher: %w", err)
	}
	var resp response
	if err := r.dec.Decode(&resp); err != nil {
		return fmt.Errorf("launcher: %w", err)
	}
	if resp.Err != "" {
		return errors.New(resp.Err)
	}

	return nil
}

// Serve makes the changes requested on conn with a until conn closes.
func Serve(conn io.ReadWriter, a Applier) {
	dec := json.NewDecoder(bufio.NewReader(conn))
	enc := json.NewEncoder(conn)
	for {
		var op Op
		if err := dec.Decode(&op); err != nil {
			return
		}
		var resp response
		if err := a.Apply(op); err != nil {
			resp.Err = err.Error()
		}
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}
