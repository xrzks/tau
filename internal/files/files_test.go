package files

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// writeTree creates one file under root, with its parents.
func writeTree(t *testing.T, root, path string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// git runs one command against an isolated configuration, so a developer's
// global ignore file cannot change what the test sees.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"HOME="+t.TempDir(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_AUTHOR_NAME=tau", "GIT_AUTHOR_EMAIL=tau@example.com",
		"GIT_COMMITTER_NAME=tau", "GIT_COMMITTER_EMAIL=tau@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
}

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()

	return context.WithCancel(context.Background())
}

func TestAtFindsTheTokenAtTheCursor(t *testing.T) {
	cases := []struct {
		name  string
		value string
		line  int
		col   int
		want  Mention
		ok    bool
	}{
		{
			name: "end of line", value: "look at @tui", line: 0, col: 12,
			want: Mention{Line: 0, Start: 8, End: 12, Query: "tui"}, ok: true,
		},
		{
			name: "mid token", value: "look at @internal now", line: 0, col: 15,
			want: Mention{Line: 0, Start: 8, End: 17, Query: "intern"}, ok: true,
		},
		{
			name: "bare at", value: "@", line: 0, col: 1,
			want: Mention{Line: 0, Start: 0, End: 1}, ok: true,
		},
		{
			name: "second line", value: "one\n@x", line: 1, col: 2,
			want: Mention{Line: 1, Start: 0, End: 2, Query: "x"}, ok: true,
		},
		{name: "plain text", value: "hello", line: 0, col: 5},
		{name: "address", value: "mail a@b", line: 0, col: 8},
		{name: "before the at", value: "@tui", line: 0, col: 0},
		{name: "empty", value: "", line: 0, col: 0},
		{name: "line out of range", value: "x", line: 4, col: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := At(tc.value, tc.line, tc.col)
			if ok != tc.ok || (ok && got != tc.want) {
				t.Fatalf("At(%q, %d, %d) = %+v, %v; want %+v, %v",
					tc.value, tc.line, tc.col, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestReplaceAddsASpaceOnlyAtTheEndOfALine(t *testing.T) {
	value := "explain @rend"

	mt, ok := At(value, 0, len(value))
	if !ok {
		t.Fatal("no mention")
	}
	got, line, col := Replace(value, mt, "@render.go")
	if want := "explain @render.go "; got != want {
		t.Fatalf("Replace = %q, want %q", got, want)
	}
	if line != 0 || col != len([]rune(got)) {
		t.Fatalf("cursor = %d:%d, want the end of the inserted path", line, col)
	}

	// Text after the token keeps its own spacing.
	value = "explain @rend please"
	mt, ok = At(value, 0, len("explain @rend"))
	if !ok {
		t.Fatal("no mention")
	}
	got, _, _ = Replace(value, mt, "@render.go")
	if want := "explain @render.go please"; got != want {
		t.Fatalf("Replace = %q, want %q", got, want)
	}

	// A stale mention is a no-op rather than corruption.
	if got, _, _ := Replace("x", Mention{Line: 3}, "y"); got != "x" {
		t.Fatalf("Replace with a stale mention = %q, want the value unchanged", got)
	}
}

func TestMatchRanksFuzzyMatches(t *testing.T) {
	// Sorted, as List and Walk return them.
	paths := []string{
		"README.md",
		"cmd/tau/main.go",
		"internal/tui/markdown.go",
		"internal/tui/tui.go",
	}

	if got := Match("main", paths); len(got) != 1 || got[0] != "cmd/tau/main.go" {
		t.Fatalf("Match(main) = %q, want the main.go path", got)
	}
	if got := Match("tuigo", paths); len(got) == 0 || got[0] != "internal/tui/tui.go" {
		t.Fatalf("Match(tuigo) = %q, want tui.go first", got)
	}
	if got := Match("zzz", paths); len(got) != 0 {
		t.Fatalf("Match(zzz) = %q, want no matches", got)
	}
	if got := Match("", paths); len(got) != len(paths) || got[0] != "README.md" {
		t.Fatalf(`Match("") = %q, want every file in order`, got)
	}
}

func TestScoreRequiresOrderedLetters(t *testing.T) {
	if _, ok := scoreRunes([]rune("iut"), "internal/tui/tui.go"); !ok {
		t.Fatal("Score(iut) rejected, want a subsequence match")
	}
	if _, ok := scoreRunes([]rune("gt"), "tui.go"); ok {
		t.Fatal("Score(gt) matched, want ordered letters only")
	}
}

func TestListSkipsHiddenDirectoriesAndIsSorted(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"b.go", "dir/a.txt", "README.md", ".hidden/x.go", "node_modules/pkg/index.js"} {
		writeTree(t, root, path)
	}

	got := List(t.Context(), root)
	want := []string{"README.md", "b.go", "dir/", "dir/a.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("List = %q, want %q", got, want)
	}

	if got := Walk(t.Context(), root); !slices.Equal(got, want) {
		t.Fatalf("Walk = %q, want %q", got, want)
	}

	canceled, cancel := contextWithCancel(t)
	cancel()
	if got := List(canceled, root); len(got) != 0 {
		t.Fatalf("canceled List = %q, want nothing", got)
	}
	if got := Walk(canceled, root); len(got) != 0 {
		t.Fatalf("canceled Walk = %q, want nothing", got)
	}
}

func TestListOffersDirectoriesAndSymlinks(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "src/sub/a.go")
	for link, target := range map[string]string{"linkdir": "src", "linkfile": "src/sub/a.go", "dangling": "gone"} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"dangling", "linkdir/", "linkfile", "src/", "src/sub/", "src/sub/a.go"}

	if got := Walk(t.Context(), root); !slices.Equal(got, want) {
		t.Fatalf("Walk = %q, want %q", got, want)
	}
	git(t, root, "init", "-q")
	if got := List(t.Context(), root); !slices.Equal(got, want) {
		t.Fatalf("List (untracked) = %q, want %q", got, want)
	}
	git(t, root, "add", "-A")
	if got := List(t.Context(), root); !slices.Equal(got, want) {
		t.Fatalf("List (tracked) = %q, want %q", got, want)
	}

	if got := Match("sub", want); len(got) == 0 || got[0] != "src/sub/" {
		t.Fatalf("Match(sub) = %q, want the directory first", got)
	}
}

func TestListRespectsGitIgnores(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, "kept.go")
	writeTree(t, root, "ignored.go")
	writeTree(t, root, ".gitignore")
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored.go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")

	got := List(t.Context(), root)
	if !slices.Equal(got, []string{".gitignore", "kept.go"}) {
		t.Fatalf("List = %q, want the ignored file left out", got)
	}
	if strings.Contains(strings.Join(got, ","), "ignored.go") {
		t.Fatalf("List = %q, want the ignored file left out", got)
	}
}

func TestReplaceKeepsADirectoryOpen(t *testing.T) {
	mt, ok := At("edit @~/.con", 0, 12)
	if !ok {
		t.Fatal("no mention")
	}
	value, _, col := Replace("edit @~/.con", mt, "@~/.config/")
	if value != "edit @~/.config/" || col != len([]rune(value)) {
		t.Fatalf("Replace = %q at %d, want the directory without a space", value, col)
	}
}

func TestBrowseListsADirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{".config", "code"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "Cargo.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if got := Browse("~/c"); !reflect.DeepEqual(got, []string{"~/Cargo.toml", "~/code/"}) {
		t.Fatalf("Browse(~/c) = %q", got)
	}
	if got := Browse("~/.c"); !reflect.DeepEqual(got, []string{"~/.config/"}) {
		t.Fatalf("Browse(~/.c) = %q, want the hidden directory once asked for", got)
	}
	if got := Browse(home + "/co"); !reflect.DeepEqual(got, []string{home + "/code/"}) {
		t.Fatalf("Browse(abs) = %q", got)
	}
	if !Walks("~/x") || !Walks("/etc") || !Walks("../x") || Walks("src/x") {
		t.Fatal("Walks misclassifies a query")
	}
}
