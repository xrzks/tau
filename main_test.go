package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestStartPairsTheSandboxWithRun(t *testing.T) {
	// Help asks for the command line without consulting the sandbox, so this
	// exercises the sandbox-to-run wiring on any machine.
	var stdout, stderr bytes.Buffer
	code := start([]string{"-h"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "ask DeepSeek a quick question") {
		t.Fatalf("stderr = %q, want the usage text", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

func TestRunForwardsHelpToTheCommandLine(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-h"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "ask DeepSeek a quick question") {
		t.Fatalf("stderr = %q, want the usage text", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty", stdout.String())
	}
}

func TestRunReturnsTheUsageExitCode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"--nope"}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "flag provided but not defined") {
		t.Fatalf("stderr = %q, want the flag error", stderr.String())
	}
	if !strings.Contains(stderr.String(), "(see tau --help)") {
		t.Fatalf("stderr = %q, want a pointer to the help", stderr.String())
	}
}

func TestStartPrintsTheVersion(t *testing.T) {
	version = "v1.2.3"
	t.Cleanup(func() { version = "" })
	for _, arg := range []string{"-v", "--version"} {
		var stdout, stderr bytes.Buffer
		code := start([]string{arg}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("%s: exit = %d, want 0; stderr = %q", arg, code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "v1.2.3") {
			t.Fatalf("%s: stderr = %q, want the version", arg, stderr.String())
		}
	}
}
