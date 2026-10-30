package main

import (
	"os"

	"github.com/xrzks/tau/internal/cli"
	"github.com/xrzks/tau/internal/sandbox"
)

func main() {
	code := sandbox.Main(os.Args[1:], os.Stdout, os.Stderr, run)
	os.Exit(code)
}

func run(args []string) int {
	return cli.Main(args, os.Stdout, os.Stderr)
}
