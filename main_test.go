package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	// start exercises the sandbox-to-run wiring: help is answered without
	// consulting the sandbox, so it works on any machine.
	for name, fn := range map[string]func([]string, *bytes.Buffer, *bytes.Buffer) int{
		"start": func(a []string, o, e *bytes.Buffer) int { return start(a, o, e) },
		"run":   func(a []string, o, e *bytes.Buffer) int { return run(a, o, e) },
	} {
		for _, flag := range []string{"-h", "--help"} {
			t.Run(name+" "+flag, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				if code := fn([]string{flag}, &stdout, &stderr); code != 0 {
					t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
				}
				if !strings.Contains(stdout.String(), "ask DeepSeek a quick question") {
					t.Fatalf("stdout = %q, want the usage text", stdout.String())
				}
				if stderr.Len() != 0 {
					t.Fatalf("stderr = %q, want empty", stderr.String())
				}
			})
		}
	}
}

func TestVersion(t *testing.T) {
	version = "v1.2.3"
	t.Cleanup(func() { version = "" })
	for _, arg := range []string{"-v", "--version"} {
		t.Run(arg, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := start([]string{arg}, &stdout, &stderr); code != 0 {
				t.Fatalf("exit = %d, want 0; stderr = %q", code, stderr.String())
			}
			if !strings.Contains(stdout.String(), "v1.2.3") {
				t.Fatalf("stdout = %q, want the version", stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
		})
	}
}

// A usage error is one line on stderr, printed by main, and exits 1.
func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"--nope"}, {"-r", "hi"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(args, &stdout, &stderr); code != 1 {
				t.Fatalf("exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			got := stderr.String()
			if !strings.HasPrefix(got, "error: flag provided but not defined") || !strings.HasSuffix(got, "(see tau --help)\n") || strings.Count(got, "\n") != 1 {
				t.Fatalf("stderr = %q, want one usage error line", got)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}
