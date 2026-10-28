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

// maxBashBytes bounds the memory one bash call spends buffering output. The
// agent truncates to tool_budget_bytes afterwards; this cap exists so a
// runaway command cannot exhaust memory before the call returns.
const maxBashBytes = 4 << 20

// backgroundGrace is how long a command may leave its output pipes open after
// the shell itself exits. Without it a call like `npm run dev &` blocks until
// the background child dies or the call times out.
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

// outputBuffer keeps the head of a command's output and counts the bytes it
// drops, so a runaway command cannot exhaust memory. stdout and stderr share
// it, so writes are serialized. The output budget is applied later, by
// Truncate.
type outputBuffer struct {
	mu   sync.Mutex
	head []byte
	drop int
}

// Write implements io.Writer. It never fails and never blocks, so a command
// cannot be stalled by the buffer.
func (b *outputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	take := max(0, min(len(p), maxBashBytes-len(b.head)))
	b.head = append(b.head, p[:take]...)
	b.drop += len(p) - take

	return len(p), nil
}

// text returns the head, ending at a line boundary so a note the caller appends
// starts on a line of its own. Truncate applies the output budget to it, but the
// budget cannot know about bytes the cap already refused, so they get one note
// of their own.
func (b *outputBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	out := string(b.head)
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	if b.drop == 0 {
		return out
	}

	return out + fmt.Sprintf("[tau: %d more bytes of output dropped]\n", b.drop)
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

// Timeout returns the call's timeout_ms override, clamped, or 0 for the
// default.
func (Bash) Timeout(args json.RawMessage) time.Duration {
	a, err := decode[bashArgs]("bash", args)
	if err != nil || a.TimeoutMS <= 0 {
		return 0
	}

	d := time.Duration(a.TimeoutMS) * time.Millisecond
	if d < time.Second {
		return time.Second
	}
	if d > 10*time.Minute {
		return 10 * time.Minute
	}

	return d
}

// Run implements Tool.
func (b Bash) Run(ctx context.Context, args json.RawMessage) (string, error) {
	a, err := decode[bashArgs]("bash", args)
	if err != nil {
		return "", err
	}
	if a.Command == "" {
		return "", required("bash", "command")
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
		return "", fmt.Errorf("bash: %w", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if errors.Is(err, exec.ErrWaitDelay) {
			// The shell exited cleanly, but a background child still held the
			// output pipes, so WaitDelay closed them.
			return buf.text() + "[tau: command exited; background children still hold the output]\n", nil
		}
		if err == nil {
			return buf.text(), nil
		}
		code := -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		return buf.text(), &ExitError{Code: code}

	case <-ctx.Done():
		// D13: kill the whole process group so background children die too.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done

		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// The agent renders the timeout message; the tool reports what the
			// command managed to print before the deadline.
			return buf.text(), ctx.Err()
		}

		// Interrupted: partial output is discarded (D6).
		return "", ctx.Err()
	}
}

// ExitError reports a command that ran and exited nonzero. The output is
// returned alongside it; the code travels as a field so no caller has to parse
// it back out of the text.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string { return fmt.Sprintf("exit code %d", e.Code) }

// Shell resolves the shell used for bash calls (D13).
func Shell() string {
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash"
	}

	return "sh"
}
