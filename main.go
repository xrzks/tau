package main

import (
	"io"
	"os"
	"runtime/debug"

	"github.com/xrzks/tau/internal/cli"
	"github.com/xrzks/tau/internal/sandbox"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version string

func main() {
	os.Exit(start(os.Args[1:], os.Stdout, os.Stderr))
}

func start(args []string, stdout, stderr io.Writer) int {
	return sandbox.Main(args, stdout, stderr, func(args []string) int {
		return run(args, stdout, stderr)
	}, cli.ReadOnly)
}

func run(args []string, stdout, stderr io.Writer) int {
	return cli.Main(buildVersion(), args, os.Stdin, stdout, stderr)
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
