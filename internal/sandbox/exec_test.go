package sandbox

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The launcher has to stay the process the terminal sees, so tau runs as a child
// of sandbox-exec and its status is passed through rather than taken over. The
// child gets the host's environment plus what the launch adds.
func TestRunStaysAsParent(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "sandbox-exec.log")
	fake := filepath.Join(dir, "sandbox-exec")
	putExecutable(t, fake, "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$LOG\"\nprintf '%s\\n' \"$HOSTVAR $ADDED\" >> \"$LOG\"\nexit 3\n")
	t.Setenv("LOG", log)
	t.Setenv("HOSTVAR", "host value")
	old := sandboxExec
	sandboxExec = fake
	t.Cleanup(func() { sandboxExec = old })

	p := &launch{Binary: "/bin/tau", Args: []string{"-p", "hi"}, Env: []string{"ADDED=launch value"}}
	var stdout, stderr bytes.Buffer
	if code := p.run(&stdout, &stderr); code != 3 {
		t.Fatalf("run = %d, want the child's exit code 3; stderr = %q", code, stderr.String())
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(got), "\n"), "\n")
	if want := "-p " + p.profile() + " /bin/tau -p hi"; strings.Join(lines[:len(lines)-1], "\n") != want {
		t.Fatalf("sandbox-exec arguments = %q, want %q", lines, want)
	}
	if last := lines[len(lines)-1]; last != "host value launch value" {
		t.Fatalf("environment seen = %q, want the host's plus the launch's", last)
	}
}

func TestRunWithoutSandboxExec(t *testing.T) {
	old := sandboxExec
	sandboxExec = filepath.Join(t.TempDir(), "missing")
	t.Cleanup(func() { sandboxExec = old })

	p := &launch{Binary: "/bin/tau"}
	var stdout, stderr bytes.Buffer
	if code := p.run(&stdout, &stderr); code != 1 {
		t.Fatalf("run = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "cannot start") {
		t.Fatalf("stderr = %q, want the start failure", stderr.String())
	}
}
