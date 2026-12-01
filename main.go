package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/xrzks/tau/internal/cli"
	"github.com/xrzks/tau/internal/sandbox"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version string

func main() {
	os.Exit(start(os.Args[1:], os.Stdout, os.Stderr))
}

// start runs tau inside its sandbox: the launcher either runs it in this
// process or launches a sandboxed copy of tau and passes on its exit status.
func start(args []string, stdout, stderr io.Writer) int {
	code, err := sandbox.Main(args, os.Stdin, stdout, stderr, func(args []string) int {
		return run(args, stdout, stderr)
	}, cli.ReadOnly)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return code
}

// run is tau in this process, returning its exit status.
func run(args []string, stdout, stderr io.Writer) int {
	// Besides an interrupt and a termination, tau stops when its terminal goes
	// away, so a hang-up also lets the run in flight wind down.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	cmd := cli.New(buildVersion())
	cmd.Writer, cmd.ErrWriter = stdout, stderr
	err := cmd.Run(ctx, append([]string{"tau"}, args...))
	switch {
	case err == nil:
		return 0
	case ctx.Err() != nil:
		// Interrupted: the user already knows, so exit quietly with 128+SIGINT.
		return 130
	default:
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
}

// buildVersion prefers the version stamped by -ldflags, then the module or VCS
// version the Go toolchain records in the binary.
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
