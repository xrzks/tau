package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// searchTools is how grep and glob appear in a list of offered tool names,
// joined by sep: absent on a machine without ripgrep.
func searchTools(sep string) string {
	if rgPath() == "" {
		return ""
	}

	return "grep" + sep + "glob" + sep
}

// rgTree writes files under a fresh directory, chdirs into it, and skips the
// test when ripgrep is missing.
func rgTree(t *testing.T, files map[string]string) {
	t.Helper()
	if rgPath() == "" {
		t.Skip("rg is not installed")
	}
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
}

func runJSON(t *testing.T, tl Tool, args any) (string, error) {
	t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, err := tl.Run(context.Background(), data)

	return out.Text, err
}

func TestGrepReportsPathLineAndColumn(t *testing.T) {
	rgTree(t, map[string]string{
		"a.go":     "package a\n\nfunc Needle() {}\n",
		"b/b.go":   "package b\n// héllo Needle\n",
		"c.txt":    "Needle\n",
		".hidden":  "Needle\n",
		"skip.log": "Needle\n",
	})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "Needle", "glob": "*.go"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := "a.go:3:6: func Needle() {}\nb/b.go:2:10: // héllo Needle\n"
	if got != want {
		t.Fatalf("grep = %q, want %q", got, want)
	}
}

func TestGrepLimitStopsTheSearch(t *testing.T) {
	rgTree(t, map[string]string{"a.txt": strings.Repeat("x\n", 50)})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "x", "limit": 3, "literal": true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := strings.Count(got, "a.txt:"); n != 3 {
		t.Fatalf("grep returned %d rows, want 3:\n%s", n, got)
	}
	if !strings.Contains(got, "[tau: stopped at 3 matches") {
		t.Fatalf("grep = %q, want the limit noted", got)
	}
}

func TestGrepNoMatchIsNotAnError(t *testing.T) {
	rgTree(t, map[string]string{"a.txt": "hay\n"})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "needle"})
	if err != nil || got != "[tau: no matches]\n" {
		t.Fatalf("grep = %q, %v; want no matches", got, err)
	}
}

func TestGrepBadPatternIsAnError(t *testing.T) {
	rgTree(t, map[string]string{"a.txt": "hay\n"})

	if _, err := runJSON(t, Grep{}, map[string]any{"pattern": "("}); err == nil {
		t.Fatal("grep accepted an unbalanced pattern")
	}
}

func TestGrepPatternMayStartWithADash(t *testing.T) {
	rgTree(t, map[string]string{"a.txt": "a --flag\n"})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "--flag", "path": "a.txt"})
	if err != nil || got != "a.txt:1:3: a --flag\n" {
		t.Fatalf("grep = %q, %v", got, err)
	}
}

func TestGrepClipsLongLines(t *testing.T) {
	rgTree(t, map[string]string{"min.js": strings.Repeat("x", 5000) + "needle\n"})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "needle"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) > grepLineChars+100 || !strings.HasPrefix(got, "min.js:1:5001: ") {
		t.Fatalf("grep returned %d bytes: %.120q", len(got), got)
	}
}

func TestGlobListsMatchingFiles(t *testing.T) {
	rgTree(t, map[string]string{
		"a.go":       "",
		"b/c.go":     "",
		"b/c_test.x": "",
		"d.md":       "",
	})

	got, err := runJSON(t, Glob{}, map[string]any{"pattern": "*.go"})
	if err != nil || got != "a.go\nb/c.go\n" {
		t.Fatalf("glob = %q, %v", got, err)
	}

	got, err = runJSON(t, Glob{}, map[string]any{"pattern": "*.md", "path": "b"})
	if err != nil || got != "[tau: no files match]\n" {
		t.Fatalf("glob = %q, %v", got, err)
	}
}

func TestGrepAtExactlyTheLimitIsComplete(t *testing.T) {
	rgTree(t, map[string]string{"a.txt": "x\nx\nx\n"})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "x", "limit": 3, "literal": true})
	if err != nil || strings.Contains(got, "stopped") || strings.Count(got, "a.txt:") != 3 {
		t.Fatalf("grep = %q, %v; want all three rows and no limit note", got, err)
	}
}

func TestGlobWithASlashIsRelativeToPath(t *testing.T) {
	rgTree(t, map[string]string{"proj/src/a.ts": "a\n", "proj/src/b.go": "b\n", "proj/lib/c.ts": "c\n"})
	abs, err := filepath.Abs("proj")
	if err != nil {
		t.Fatal(err)
	}

	got, err := runJSON(t, Glob{}, map[string]any{"pattern": "src/**/*.ts", "path": abs})
	if want := filepath.Join(abs, "src", "a.ts") + "\n"; err != nil || got != want {
		t.Fatalf("glob = %q, %v; want %q", got, err, want)
	}
	got, err = runJSON(t, Grep{}, map[string]any{"pattern": "^", "glob": "src/*.ts", "path": "proj"})
	if err != nil || got != "proj/src/a.ts:1:1: a\n" {
		t.Fatalf("grep = %q, %v", got, err)
	}
}

func TestGrepColumnCountsInvalidBytes(t *testing.T) {
	rgTree(t, map[string]string{"latin1.txt": "caf\xe9 needle\n"})

	got, err := runJSON(t, Grep{}, map[string]any{"pattern": "needle", "path": "latin1.txt"})
	if err != nil || !strings.HasPrefix(got, "latin1.txt:1:6: ") {
		t.Fatalf("grep = %q, %v; want column 6", got, err)
	}
}
