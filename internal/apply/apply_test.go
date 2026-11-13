package apply

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalWriteCreatesParentsAndKeepsMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a", "b", "new.txt")
	if err := (Local{}).Apply(Op{Kind: Write, Path: path, Data: []byte("hi\n")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "hi\n" {
		t.Fatalf("content = %q", got)
	}

	script := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(script, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (Local{}).Apply(Op{Kind: Write, Path: script, Data: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode = %v, want the original 0755", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tau-") {
			t.Fatalf("temporary file %s left behind", e.Name())
		}
	}
}

func TestLocalWriteThroughSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if err := (Local{}).Apply(Op{Kind: Write, Path: link, Data: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced")
	}
	if got, _ := os.ReadFile(target); string(got) != "new" {
		t.Fatalf("target = %q", got)
	}
}

func TestLocalRenameRefusesExistingDestination(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	for _, p := range []string{from, to} {
		if err := os.WriteFile(p, []byte(p), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Local{}).Apply(Op{Kind: Rename, Path: from, To: to}); err == nil {
		t.Fatal("rename replaced an existing file")
	}
	moved := filepath.Join(dir, "sub", "moved")
	if err := (Local{}).Apply(Op{Kind: Rename, Path: from, To: moved}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(moved); err != nil {
		t.Fatal(err)
	}
}

func TestLocalRemoveRefusesDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := (Local{}).Apply(Op{Kind: Remove, Path: dir}); err == nil {
		t.Fatal("remove deleted a directory")
	}
}

func TestLocalRefusesRelativePath(t *testing.T) {
	if err := (Local{}).Apply(Op{Kind: Write, Path: "rel.txt"}); err == nil {
		t.Fatal("a relative path was accepted")
	}
}

func TestRemoteRoundTrip(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	go Serve(server, Local{})

	r := NewRemote(client)
	dir := t.TempDir()
	path := filepath.Join(dir, "f.txt")
	if err := r.Apply(Op{Kind: Write, Path: path, Data: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "x" {
		t.Fatalf("content = %q", got)
	}
	err := r.Apply(Op{Kind: Remove, Path: filepath.Join(dir, "missing")})
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("err = %v, want the launcher's error passed back", err)
	}
}
