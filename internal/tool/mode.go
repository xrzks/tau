package tool

import (
	"os/exec"
	"sync/atomic"
)

// Mode is the session's write posture.
type Mode struct {
	readOnly atomic.Bool
	// available reports whether a sandbox can enforce read-only mode here.
	available bool
}

// NewMode returns the session's write posture; available says whether a sandbox
// can enforce read-only mode here.
func NewMode(available bool) *Mode {
	return &Mode{available: available}
}

// Available reports whether read-only mode can be enforced here.
func (m *Mode) Available() bool { return m != nil && m.available }

// ReadOnly reports whether the session is read-only.
func (m *Mode) ReadOnly() bool { return m != nil && m.readOnly.Load() }

// SetReadOnly switches the posture.
func (m *Mode) SetReadOnly(on bool) {
	if m == nil {
		return
	}

	m.readOnly.Store(on)
}

// SandboxAvailable reports whether read-only mode can be enforced here.
func SandboxAvailable() bool {
	_, err := exec.LookPath("bwrap")

	return err == nil
}

// sandboxArgv is what a read-only bash call is spawned behind.
var sandboxArgv = []string{"bwrap", "--ro-bind", "/", "/", "--dev", "/dev", "--die-with-parent"}
