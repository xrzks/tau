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

// runPodman runs Podman as a child instead of replacing this process. tmux
// names a pane after the foreground process group leader, and Podman re-executes
// itself during rootless setup, so an exec would leave the pane called podman or
// podman-remote; staying alive keeps it tau. The pty, signals and exit code are
// still Podman's: it inherits our terminal and process group, so the kernel
// delivers ctrl-c and resizes to it directly, and its status becomes ours.
func runPodman(argv []string, stdout, stderr io.Writer) int {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "tau: "+noPodman)

		return 2
	}

	cmd := exec.Command(path)
	cmd.Args = argv
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr

	// Keep the shell's prompt from overtaking Podman's cleanup: an interrupt
	// arrives at the child through the pty, and a termination signal is ours to
	// pass on.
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
		_, _ = fmt.Fprintf(stderr, "tau: cannot start podman: %v\n", err)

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

	err = cmd.Wait()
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
	_, _ = fmt.Fprintf(stderr, "tau: podman: %v\n", err)

	return 1
}
