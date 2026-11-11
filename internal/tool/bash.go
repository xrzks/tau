package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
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

// outputText joins the buffered ends, noting the bytes the cap left out.
func outputText(buf *text.Buffer) string {
	cut, dropped := buf.Cut()
	out := cut.Head + cut.Tail
	if dropped > 0 {
		out = cut.Block(fmt.Sprintf("[tau: %d bytes elided]", dropped))
	}
	if out != "" && !strings.HasSuffix(out, "\n") {
		out += "\n"
	}

	return out
}

// Name implements Tool.
func (Bash) Name() string { return "bash" }

// Schema implements Tool.
func (r Bash) Schema() openai.Schema {
	return openai.Schema{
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

	return Meta{Offered: true, Summary: text.OneLine(a.Command), Timeout: timeoutOverride(a.TimeoutMS)}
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
func (b Bash) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[bashArgs]("bash", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Command == "" {
		return openai.ToolOutput{}, required("bash", "command")
	}

	argv := b.argv(a.Command)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = childEnv(os.Environ())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// A background child that inherits stdout must not delay the call.
	cmd.WaitDelay = backgroundGrace

	buf := text.NewBuffer(bashHeadBytes, bashTailBytes)
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("bash: %w", err)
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
			return openai.ToolOutput{Text: outputText(buf) + "[tau: command exited; background children still hold the output]\n"}, nil
		}
		if err == nil {
			return openai.ToolOutput{Text: outputText(buf)}, nil
		}
		code := -1
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		}
		return openai.ToolOutput{Text: outputText(buf)}, &ExitError{Code: code}

	case <-ctx.Done():
		// Kill the whole process group so background children die too.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		// The killed process's status is moot; wait only to reap it.
		<-done

		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// The agent renders the timeout message; the tool reports what the
			// command managed to print before the deadline.
			return openai.ToolOutput{Text: outputText(buf)}, ctx.Err()
		}

		// Interrupted: partial output is discarded.
		return openai.ToolOutput{}, ctx.Err()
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
