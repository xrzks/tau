package sandbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// run starts tau under the profile as a child instead of replacing this
// process. tmux names a pane after the foreground process group leader, and
// sandbox-exec would otherwise show up under its own name. The terminal, signals
// and exit code are still the child's: it inherits our terminal and process
// group, so the kernel delivers ctrl-c and resizes to it directly, and its
// status becomes ours.
func (p *launch) run(stdout, stderr io.Writer) int {
	argv := p.argv()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), p.Env...)
	cmd.Dir = p.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr

	// Keep the shell's prompt from overtaking the child's cleanup: an interrupt
	// arrives at the child through the terminal, and a termination signal is
	// ours to pass on.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer func() {
		signal.Stop(signals)
		close(signals)
	}()

	// Start before anything reads cmd.Process: the handler is armed first so no
	// signal falls through to the default disposition, and a signal that arrives
	// before the child exists waits in the buffer for the forwarder below.
	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(stderr, "tau: cannot start %s: %v\n", argv[0], err)

		return 1
	}
	go func() {
		for sig := range signals {
			if sig == os.Interrupt {
				continue
			}
			_ = cmd.Process.Signal(sig)
		}
	}()

	err := cmd.Wait()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}

		return exit.ExitCode()
	}
	_, _ = fmt.Fprintf(stderr, "tau: %s: %v\n", argv[0], err)

	return 1
}
