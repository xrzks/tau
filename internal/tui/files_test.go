package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// withFiles gives the model a fixed project file list instead of discovering
// paths in the package directory.
func withFiles(m *model, files ...string) {
	m.files = files
	m.filesPhase = filesLoaded
}

func setInputCursor(t *testing.T, m *model, value string, col int) {
	t.Helper()

	m.input.SetValue(value)
	m.input.CursorStart()
	m.input.SetCursorColumn(col)
}

func TestMentionFindsTheTokenAtTheCursor(t *testing.T) {
	m := newModel(context.Background(), "test")

	setInputCursor(t, m, "look at @tui", len("look at @tui"))
	got, ok := m.mention()
	if !ok || got != (mention{line: 0, start: 8, end: 12, query: "tui"}) {
		t.Fatalf("mention = %+v, %v; want the @tui token", got, ok)
	}

	// The cursor may sit inside the token while it is edited.
	setInputCursor(t, m, "look at @internal now", len("look at @intern"))
	got, ok = m.mention()
	if !ok || got.query != "intern" || got.end != len("look at @internal") {
		t.Fatalf("mention = %+v, %v; want the @internal token", got, ok)
	}

	// A bare @ opens the picker with every file.
	setInputCursor(t, m, "@", 1)
	if got, ok := m.mention(); !ok || got.query != "" {
		t.Fatalf("mention = %+v, %v; want an empty query", got, ok)
	}
}

func TestMentionIgnoresAddressesAndPlainText(t *testing.T) {
	m := newModel(context.Background(), "test")

	for _, input := range []string{"hello", "mail a@b", "a@b c", ""} {
		setInputCursor(t, m, input, len(input))
		if got, ok := m.mention(); ok {
			t.Errorf("%q: mention = %+v, want none", input, got)
		}
	}

	// The cursor before the @ is not inside the token.
	setInputCursor(t, m, "@tui", 0)
	if got, ok := m.mention(); ok {
		t.Errorf("cursor before @: mention = %+v, want none", got)
	}
}

func TestMatchFilesRanksFuzzyMatches(t *testing.T) {
	files := []string{
		"internal/tui/tui.go",
		"internal/tui/markdown.go",
		"cmd/tau/main.go",
		"README.md",
	}

	got := matchFiles("main", files)
	if len(got) != 1 || got[0] != "cmd/tau/main.go" {
		t.Fatalf("matchFiles(main) = %q, want the main.go path", got)
	}
	if got := matchFiles("tuigo", files); len(got) == 0 || got[0] != "internal/tui/tui.go" {
		t.Fatalf("matchFiles(tuigo) = %q, want tui.go first", got)
	}
	if got := matchFiles("zzz", files); len(got) != 0 {
		t.Fatalf("matchFiles(zzz) = %q, want no matches", got)
	}

	// An empty query lists everything, in path order.
	got = matchFiles("", files)
	if len(got) != len(files) || got[0] != "README.md" {
		t.Fatalf("matchFiles(\"\") = %q, want every file sorted", got)
	}
}

func TestFuzzyScoreRejectsOutOfOrderLetters(t *testing.T) {
	if _, ok := fuzzyScore("iut", "internal/tui/tui.go"); !ok {
		t.Fatal("fuzzyScore(iut) rejected, want a subsequence match")
	}
	if _, ok := fuzzyScore("gt", "tui.go"); ok {
		t.Fatal("fuzzyScore(gt) matched, want ordered letters only")
	}
}

func TestCompletionMenuOffersFilesAfterAt(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	withFiles(m, "README.md", "internal/tui/render.go", "internal/tui/tui.go")

	setInputCursor(t, m, "explain @rend", len("explain @rend"))
	got := m.completions()
	if len(got) != 1 || got[0].name != "internal/tui/render.go" || got[0].kind != completionFile {
		t.Fatalf("completions = %+v, want the render.go path", got)
	}

	lines := m.completionLines(80)
	if len(lines) != 1 || !strings.Contains(ansi.Strip(lines[0]), "internal/tui/render.go") {
		t.Fatalf("menu = %q, want one file row", lines)
	}
	if strings.Contains(ansi.Strip(lines[0]), "/internal") {
		t.Fatalf("menu = %q, want no command slash on a path", lines[0])
	}
}

func TestTabInsertsThePickedFile(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	withFiles(m, "README.md", "internal/tui/render.go", "internal/tui/tui.go")

	setInputCursor(t, m, "explain @rend", len("explain @rend"))
	m.Update(tea.KeyPressMsg(tab()))

	if got, want := m.input.Value(), "explain @internal/tui/render.go "; got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
	if m.input.Line() != 0 || m.input.Column() != len("explain @internal/tui/render.go ") {
		t.Fatalf("cursor = %d:%d, want the end of the inserted path", m.input.Line(), m.input.Column())
	}
	if got := m.completions(); len(got) != 0 {
		t.Fatalf("completions = %+v, want the menu closed", got)
	}
}

func TestEnterPicksAFileInsteadOfSending(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	withFiles(m, "internal/tui/render.go")

	setInputCursor(t, m, "explain @rend", len("explain @rend"))
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.busy() {
		t.Fatal("busy after picking a file, want the prompt to stay open")
	}
	if got, want := m.input.Value(), "explain @internal/tui/render.go "; got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
}

func TestCompletionMenuIsBounded(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	files := make([]string, 20)
	for i := range files {
		files[i] = "file" + string(rune('a'+i)) + ".go"
	}
	withFiles(m, files...)

	setInputCursor(t, m, "@", 1)
	if got := len(m.completionLines(80)); got != maxCompletionRows {
		t.Fatalf("menu rows = %d, want %d", got, maxCompletionRows)
	}

	// The window follows the highlight to the end of the list.
	m.comp = len(files) - 1
	lines := m.completionLines(80)
	if len(lines) != maxCompletionRows || !strings.Contains(ansi.Strip(lines[len(lines)-1]), files[len(files)-1]) {
		t.Fatalf("menu = %q, want the last file in the window", lines)
	}
}

func TestListFilesSkipsHiddenDirectories(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"b.go", "dir/a.txt", "README.md", ".git/config", ".hidden/x.go", "node_modules/pkg/index.js"} {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := listFiles(context.Background(), root)
	want := []string{"README.md", "b.go", "dir/a.txt"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("listFiles = %q, want %q", got, want)
	}
}
