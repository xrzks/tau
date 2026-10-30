package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/xrzks/tau/internal/files"
)

// pickerRepository creates only the metadata needed for an empty repository;
// no commits, branches, hooks or user Git configuration are changed.
func pickerRepository(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	for _, dir := range []string{".git/objects", ".git/refs/heads"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writePickerFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	return root
}

func TestListFilesRespectsGitIgnores(t *testing.T) {
	root := pickerRepository(t)
	for path, content := range map[string]string{
		".gitignore":              "vendor/\ndist/*\n!dist/keep.txt\ntarget/\n*.log\n*.generated\n",
		".git/info/exclude":       "local-only.txt\n",
		"README.md":               "",
		"src/main.go":             "",
		"src/.gitignore":          "cache/\n",
		"src/cache/generated.go":  "",
		"vendor/pkg/code.go":      "",
		"dist/bundle.js":          "",
		"dist/keep.txt":           "",
		"target/debug/app":        "",
		"debug.log":               "",
		"untracked.generated":     "",
		"tracked.generated":       "",
		"deleted.go":              "",
		"local-only.txt":          "",
		"global-only.txt":         "",
		".hidden/tracked.go":      "",
		"node_modules/pkg/lib.js": "",
		"nested/.hidden/file.go":  "",
		".env.example":            "",
		"space name.txt":          "",
		"line\nbreak.txt":         "",
		"café.go":                 "",
	} {
		writePickerFile(t, root, path, content)
	}
	writePickerFile(t, os.Getenv("XDG_CONFIG_HOME"), "git/ignore", "global-only.txt\n")
	// Staging temp-fixture files verifies that tracked files remain visible
	// despite ignore rules, while missing and hidden tracked paths do not.
	cmd := exec.Command("git", "-C", root, "add", "-f", "--", "tracked.generated", "deleted.go", ".hidden/tracked.go", "node_modules/pkg/lib.js")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stage fixture: %v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(root, "deleted.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("README.md", filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("src", filepath.Join(root, "linked-dir")); err != nil {
		t.Fatal(err)
	}

	want := []string{".env.example", ".gitignore", "README.md", "café.go", "dist/keep.txt", "line\nbreak.txt", "space name.txt", "src/.gitignore", "src/main.go", "tracked.generated"}
	slices.Sort(want)
	if got := files.List(context.Background(), root); !slices.Equal(got, want) {
		t.Fatalf("listFiles = %q, want %q", got, want)
	}
}

func TestListFilesScopesGitPathsToWorkingDirectory(t *testing.T) {
	root := pickerRepository(t)
	writePickerFile(t, root, ".gitignore", "nested/vendor/\n")
	writePickerFile(t, root, "outside.go", "")
	writePickerFile(t, root, "nested/src/main.go", "")
	writePickerFile(t, root, "nested/new.go", "")
	writePickerFile(t, root, "nested/vendor/pkg.go", "")
	cmd := exec.Command("git", "-C", root, "add", "--", "outside.go", "nested/src/main.go")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stage fixture: %v\n%s", err, out)
	}
	want := []string{"new.go", "src/main.go"}
	if got := files.List(context.Background(), filepath.Join(root, "nested")); !slices.Equal(got, want) {
		t.Fatalf("nested listFiles = %q, want %q", got, want)
	}
}

func TestListFilesSupportsGitDirectoryPointer(t *testing.T) {
	root := pickerRepository(t)
	gitdir := filepath.Join(t.TempDir(), "metadata")
	if err := os.Rename(filepath.Join(root, ".git"), gitdir); err != nil {
		t.Fatal(err)
	}
	writePickerFile(t, root, ".git", "gitdir: "+gitdir+"\n")
	writePickerFile(t, root, ".gitignore", "target/\n")
	writePickerFile(t, root, "main.go", "")
	writePickerFile(t, root, "target/app", "")
	want := []string{".gitignore", "main.go"}
	if got := files.List(context.Background(), root); !slices.Equal(got, want) {
		t.Fatalf("pointer listFiles = %q, want %q", got, want)
	}
}

func TestListFilesDoesNotWalkAnEmptyGitListing(t *testing.T) {
	root := pickerRepository(t)
	writePickerFile(t, root, ".gitignore", "*\n")
	writePickerFile(t, root, "ignored.go", "")
	if got := files.List(context.Background(), root); len(got) != 0 {
		t.Fatalf("empty Git listing fell back to a walk: %q", got)
	}
}

func TestListFilesFallsBackWithoutGit(t *testing.T) {
	root := t.TempDir()
	writePickerFile(t, root, "main.go", "")
	writePickerFile(t, root, "vendor/pkg.go", "")
	writePickerFile(t, root, ".hidden/file.go", "")
	writePickerFile(t, root, "node_modules/pkg/lib.js", "")
	t.Setenv("PATH", t.TempDir())
	want := []string{"main.go", "vendor/pkg.go"}
	if got := files.List(context.Background(), root); !slices.Equal(got, want) {
		t.Fatalf("fallback listFiles = %q, want %q", got, want)
	}
}

func TestListFilesHonorsCancellation(t *testing.T) {
	root := t.TempDir()
	writePickerFile(t, root, "main.go", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := files.List(ctx, root); len(got) != 0 {
		t.Fatalf("canceled listFiles = %q", got)
	}
	if got := files.Walk(ctx, root); len(got) != 0 {
		t.Fatalf("canceled walkFiles = %q", got)
	}
}
