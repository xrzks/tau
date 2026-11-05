package sandbox

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The launcher has to stay the process the terminal sees, so Podman runs as a
// child and its status is passed through rather than taken over.
func TestRunPodmanStaysAsParent(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "podman.log")
	executable(t, filepath.Join(dir, "podman"), "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$PODMAN_LOG\"\nexit 3\n")
	t.Setenv("PATH", dir)
	t.Setenv("PODMAN_LOG", log)

	var stdout, stderr bytes.Buffer
	code := runPodman([]string{"podman", "run", "--rm", image}, &stdout, &stderr)
	if code != 3 {
		t.Fatalf("runPodman = %d, want Podman's exit code 3", code)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want nothing", stderr.String())
	}
	got, err := os.ReadFile(log)
	if want := "run --rm " + image + "\n"; err != nil || string(got) != want {
		t.Fatalf("Podman arguments = %q, %v; want %q", got, err, want)
	}
}

func TestRunPodmanWithoutPodman(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var stdout, stderr bytes.Buffer
	if code := runPodman([]string{"podman", "run", image}, &stdout, &stderr); code != 2 {
		t.Fatalf("runPodman = %d, want 2", code)
	}
	if !bytes.Contains(stderr.Bytes(), []byte(noPodman)) {
		t.Fatalf("stderr = %q, want %q", stderr.String(), noPodman)
	}
}
