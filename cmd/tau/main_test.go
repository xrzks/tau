package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// capture runs fn with the process streams redirected to files, so it can see
// what run writes through the globals it hands to the command line.
func capture(t *testing.T, fn func() int) (code int, stdout, stderr string) {
	t.Helper()

	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	errOut, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer errOut.Close()

	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = out, errOut
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()

	code = fn()

	data, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	errData, err := os.ReadFile(errOut.Name())
	if err != nil {
		t.Fatal(err)
	}

	return code, string(data), string(errData)
}

func TestStartPairsTheSandboxWithRun(t *testing.T) {
	// Help asks for the command line without consulting the container, so this
	// exercises the sandbox-to-run wiring on any machine. run hands the process
	// streams on, so capture redirects those rather than passing buffers in.
	code, stdout, stderr := capture(t, func() int {
		return start([]string{"-h"}, os.Stdout, os.Stderr)
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "DeepSeek coding agent") {
		t.Fatalf("stderr = %q, want the usage text", stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

func TestRunForwardsHelpToTheCommandLine(t *testing.T) {
	code, stdout, stderr := capture(t, func() int { return run([]string{"-h"}) })
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "DeepSeek coding agent") {
		t.Fatalf("stderr = %q, want the usage text", stderr)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
}

func TestRunReturnsTheUsageExitCode(t *testing.T) {
	code, _, stderr := capture(t, func() int { return run([]string{"--nope"}) })
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "flag provided but not defined") {
		t.Fatalf("stderr = %q, want the flag error", stderr)
	}
}
