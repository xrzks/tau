package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xrzks/tau/internal/core"
)

// maxBashBytes bounds the memory one bash call spends buffering output.
const maxBashBytes = 4 << 20

// The cap splits between the start and the end of the output, because the
// failure is in the last lines: a command that floods stdout and then errors
// would otherwise hand the model the flood and nothing else.
const (
	bashHeadBytes = maxBashBytes / 2
	bashTailBytes = maxBashBytes - bashHeadBytes
)

// backgroundGrace is how long a command may leave its output pipes open after the
// shell itself exits.
const backgroundGrace = time.Second

// Bash runs one non-interactive shell command.
type Bash struct {
	// mode, when it reports read-only, spawns each command inside a sandbox.
	mode *Mode
}

// argv is how the shell is spawned: bare when the session is writable, and
// behind the sandbox when it is not.
func (b Bash) argv(command string) []string {
	argv := make([]string, 0, len(sandboxArgv)+3)
	if b.mode.ReadOnly() {
		argv = append(argv, sandboxArgv...)
	}

	return append(argv, Shell(), "-c", command)
}

// outputBuffer keeps the start and the end of a command's output, and counts the
// bytes in between so a runaway command cannot exhaust memory.
type outputBuffer struct {
	mu   sync.Mutex
	head []byte
	// tail holds the newest bytes past the head, wrapping once it is full.
	tail  []byte
	pos   int
	total int
}

// Write implements io.Writer.
func (b *outputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	n := len(p)
	b.total += n

	if take := min(n, bashHeadBytes-len(b.head)); take > 0 {
		b.head = append(b.head, p[:take]...)
		p = p[take:]
	}
	// The tail fills before it wraps, so the ring costs one copy per byte
	// written and no shifting.
	if room := bashTailBytes - len(b.tail); room > 0 {
		take := min(room, len(p))
		b.tail = append(b.tail, p[:take]...)
		p = p[take:]
	}
	for len(p) > 0 {
		copied := copy(b.tail[b.pos:], p)
		b.pos = (b.pos + copied) % bashTailBytes
		p = p[copied:]
	}

	return n, nil
}

// text returns the head and the tail, with the bytes the cap refused replaced by
// one note.
func (b *outputBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	tail := b.tail
	if len(tail) == bashTailBytes && b.pos > 0 {
		// Reassemble the ring in write order: the newest bytes wrap to the
		// front.
		ordered := make([]byte, 0, len(tail))
		tail = append(append(ordered, tail[b.pos:]...), tail[:b.pos]...)
	}

	out := string(b.head) + string(tail)
	if b.total > len(out) {
		head, rest := out[:len(b.head)], out[len(b.head):]
		// Cut to line boundaries so the note stands on a line of its own.
		if i := strings.LastIndexByte(head, '\n'); i >= 0 {
			head = head[:i+1]
		} else if head != "" {
			head += "\n"
		}
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			rest = rest[i+1:]
		}
		out = head + fmt.Sprintf("[tau: %d bytes elided]\n\n", b.total-len(head)-len(rest)) + rest
	}
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}

	return out
}

// Name implements Tool.
func (Bash) Name() string { return "bash" }

// Schema implements Tool.
func (r Bash) Schema() core.Schema {
	return core.Schema{
		Name:        r.Name(),
		Description: "Run one shell command. Non-interactive, no rc files, stdin is /dev/null. Returns stdout and stderr.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "command": {"type": "string", "description": "Command line passed to sh -c or bash -c."},
    "timeout_ms": {"type": "integer", "description": "Optional timeout for this call, clamped to 1000..600000."}
  },
  "required": ["command"]
}`),
	}
}

type bashArgs struct {
	Command   string `json:"command"`
	TimeoutMS int    `json:"timeout_ms"`
}

// Meta implements Tool: bash accepts a per-call timeout override.
func (Bash) Meta(args json.RawMessage) Meta {
	a, err := decode[bashArgs]("bash", args)
	if err != nil {
		return Meta{Offered: true}
	}

	return Meta{Offered: true, Summary: oneLine(a.Command), Timeout: timeoutOverride(a.TimeoutMS)}
}

// timeoutOverride turns the call's timeout_ms into a duration, clamped, or 0 for
// the default.
func timeoutOverride(ms int) time.Duration {
	if ms <= 0 {
		return 0
	}

	d := time.Duration(ms) * time.Millisecond
	if d < time.Second {
		return time.Second
	}
	if d > 10*time.Minute {
		return 10 * time.Minute
	}

	return d
}

// Run implements Tool.
func (b Bash) Run(ctx context.Context, args json.RawMessage) (core.ToolOutput, error) {
	a, err := decode[bashArgs]("bash", args)
	if err != nil {
		return core.ToolOutput{}, err
	}
	if a.Command == "" {
		return core.ToolOutput{}, required("bash", "command")
	}

	argv := b.argv(a.Command)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A background child that inherits stdout must not delay the call.
	cmd.WaitDelay = backgroundGrace

	buf := &outputBuffer{}
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {
		return core.ToolOutput{}, fmt.Errorf("bash: %w", err)
	}

	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()

	select {
	case <-done:
		err := waitErr
		if errors.Is(err, exec.ErrWaitDelay) {
			// The shell exited cleanly, but a background child still held the
			// output pipes, so WaitDelay closed them.
			return core.ToolOutput{Text: buf.text() + "[tau: command exited; background children still hold the output]\n"}, nil
		}
		if err == nil {
			return core.ToolOutput{Text: buf.text()}, nil
		}
		code := -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		return core.ToolOutput{Text: buf.text()}, &ExitError{Code: code}

	case <-ctx.Done():
		// Kill the whole process group so background children die too.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		// The killed process's status is moot; wait only to reap it.
		<-done

		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// The agent renders the timeout message; the tool reports what the
			// command managed to print before the deadline.
			return core.ToolOutput{Text: buf.text()}, ctx.Err()
		}

		// Interrupted: partial output is discarded.
		return core.ToolOutput{}, ctx.Err()
	}
}

// ExitError reports a command that ran and exited nonzero.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string { return fmt.Sprintf("exit code %d", e.Code) }

// Shell resolves the shell used for bash calls.
func Shell() string {
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash"
	}

	return "sh"
}
