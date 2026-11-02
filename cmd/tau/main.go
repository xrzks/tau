package main

import (
	"io"
	"os"

	"github.com/xrzks/tau/internal/cli"
	"github.com/xrzks/tau/internal/sandbox"
)

func main() {
	os.Exit(start(os.Args[1:], os.Stdout, os.Stderr))
}

func start(args []string, stdout, stderr io.Writer) int {
	return sandbox.Main(args, stdout, stderr, run)
}

func run(args []string) int {
	return cli.Main(args, os.Stdout, os.Stderr)
}
