package tool

import (
	"os/exec"
	"sync/atomic"
)

// Mode is the session's write posture. Read-only withholds the tools that change
// the working tree and spawns every bash call inside a sandbox, so the tree
// cannot be changed from inside it. It is a session property shared by the tool
// set and the TUI: the run goroutine reads it when a call starts, the TUI flips
// it with /ro. Nothing is unwound when it flips, because tau has no persistent
// shell: the next spawn simply sees the new value. A nil Mode is writable.
type Mode struct {
	readOnly atomic.Bool
}

// ReadOnly reports whether the session is read-only.
func (m *Mode) ReadOnly() bool { return m != nil && m.readOnly.Load() }

// SetReadOnly switches the posture. A call that is already running keeps the
// sandbox it was spawned with.
func (m *Mode) SetReadOnly(on bool) { m.readOnly.Store(on) }

// SandboxAvailable reports whether read-only mode can be enforced here. The
// sandbox is bwrap, so without the binary there is no boundary to hold: tau then
// refuses /ro rather than advertising a guarantee it cannot keep.
func SandboxAvailable() bool {
	_, err := exec.LookPath("bwrap")

	return err == nil
}

// sandboxArgv is what a read-only bash call is spawned behind. The whole tree is
// bound read-only; /dev is replaced with bwrap's minimal device set so writes to
// /dev/null and friends keep working. /proc stays the read-only bind of the
// existing one: mounting a fresh procfs is refused in many containers, and
// reading it is unaffected.
var sandboxArgv = []string{"bwrap", "--ro-bind", "/", "/", "--dev", "/dev", "--die-with-parent"}
