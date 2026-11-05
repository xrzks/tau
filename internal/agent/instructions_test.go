package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// writeInstructions creates dir/AGENTS.md and any missing parent.
func writeInstructions(t *testing.T, dir, text string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, instructionName)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	return path
}

func instructionNames(files []InstructionFile) []string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Name
	}

	return names
}

func TestLoadInstructionsFromRootToCwd(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	writeInstructions(t, root, "root rules\n")
	writeInstructions(t, filepath.Join(root, "a"), "a rules\n")
	cwd := filepath.Join(root, "a", "b")
	writeInstructions(t, cwd, "b rules\n")

	i := LoadInstructions(cwd)
	if got, want := instructionNames(i.files), []string{"AGENTS.md", "a/AGENTS.md", "a/b/AGENTS.md"}; !equalStrings(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if i.rootCount != 3 {
		t.Fatalf("rootCount = %d, want 3", i.rootCount)
	}

	if got, want := i.Notices(), []string{"project instructions: AGENTS.md", "project instructions: a/AGENTS.md", "project instructions: a/b/AGENTS.md"}; !equalStrings(got, want) {
		t.Fatalf("notices = %v, want %v", got, want)
	}
	i.Access("a/b/file.go")
	if got := i.Notices(); len(got) != 3 {
		t.Fatalf("notices after an access = %v, want the up-front files only", got)
	}

	got := i.section()
	for _, want := range []string{
		"# Project instructions",
		"never override the user's request",
		"## AGENTS.md\n\nroot rules",
		"## a/AGENTS.md\n\na rules",
		"## a/b/AGENTS.md\n\nb rules",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("section missing %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "root rules") > strings.Index(got, "a rules") {
		t.Fatal("section is not ordered from the project root down")
	}
}

func TestLoadInstructionsWithoutGitStopsAtCwd(t *testing.T) {
	parent := t.TempDir()
	writeInstructions(t, parent, "parent rules\n")
	cwd := filepath.Join(parent, "child")
	writeInstructions(t, cwd, "child rules\n")

	i := LoadInstructions(cwd)
	if got, want := instructionNames(i.files), []string{"AGENTS.md"}; !equalStrings(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if strings.Contains(i.section(), "parent rules") {
		t.Fatal("guidance above a non-repository working directory was loaded")
	}
}

func TestLoadInstructionsWithNoFiles(t *testing.T) {
	i := LoadInstructions(t.TempDir())
	if got := i.section(); got != "" {
		t.Fatalf("section = %q, want empty", got)
	}

	var none *Instructions
	if got := none.section(); got != "" {
		t.Fatalf("nil section = %q, want empty", got)
	}
	if !none.Access("a.go").empty() {
		t.Fatal("nil instructions loaded a file")
	}
}

func TestInstructionsAccessLoadsScopedFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	writeInstructions(t, root, "root rules\n")
	writeInstructions(t, filepath.Join(root, "a"), "a rules\n")
	writeInstructions(t, filepath.Join(root, "a", "b"), "b rules\n")
	i := LoadInstructions(root)

	load := i.Access(filepath.Join("a", "b", "file.go"))
	if got, want := instructionNames(load.Files), []string{"a/AGENTS.md", "a/b/AGENTS.md"}; !equalStrings(got, want) {
		t.Fatalf("access files = %v, want %v", got, want)
	}
	if !strings.Contains(load.note(), "A tool touched a file in these directories") {
		t.Fatalf("note lost its framing:\n%s", load.note())
	}
	if strings.Contains(i.section(), "a rules") {
		t.Fatal("scoped guidance was folded into the system prompt")
	}

	if load := i.Access("a/b/file.go"); !load.empty() {
		t.Fatalf("second access loaded %v again", instructionNames(load.Files))
	}
	if load := i.Access("a"); !load.empty() {
		t.Fatalf("accessing a directory loaded %v again", instructionNames(load.Files))
	}
}

func TestInstructionsAccessIgnoresPathsOutsideCwd(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "work")
	writeInstructions(t, cwd, "work rules\n")
	outside := writeInstructions(t, filepath.Join(root, "other"), "other rules\n")
	i := LoadInstructions(cwd)

	for _, path := range []string{"../other/file.go", filepath.Join(root, "other", "file.go"), outside} {
		if load := i.Access(path); !load.empty() {
			t.Fatalf("access %q loaded %v", path, instructionNames(load.Files))
		}
	}
}

func TestInstructionsTruncateOneFile(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, dir, strings.Repeat("x\n", maxInstructionBytes))

	i := LoadInstructions(dir)
	if len(i.files) != 1 || !i.files[0].Truncated {
		t.Fatalf("files = %+v, want one truncated file", i.files)
	}
	if len(i.files[0].Text) > maxInstructionBytes {
		t.Fatalf("text = %d bytes, want at most %d", len(i.files[0].Text), maxInstructionBytes)
	}
	if got := i.section(); !strings.Contains(got, "truncated to") {
		t.Fatalf("section does not report the truncation:\n%s", got)
	}
}

func TestInstructionsRespectTheTotalBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	body := strings.Repeat("x\n", maxInstructionBytes/2)
	writeInstructions(t, root, body)
	writeInstructions(t, filepath.Join(root, "a"), body)
	cwd := filepath.Join(root, "a", "b")
	writeInstructions(t, cwd, body)

	i := LoadInstructions(cwd)
	if got, want := instructionNames(i.files), []string{"AGENTS.md", "a/AGENTS.md"}; !equalStrings(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if got := i.section(); !strings.Contains(got, "## a/b/AGENTS.md\n\n[tau: not loaded") {
		t.Fatalf("section does not report the omitted file:\n%s", got)
	}
}

func TestInstructionsSkipEmptyFiles(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, dir, " \n\t\n")

	if i := LoadInstructions(dir); len(i.files) != 0 || i.section() != "" {
		t.Fatalf("files = %+v, want none", i.files)
	}
}

func TestProjectRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if got := projectRoot(deep); got != root {
		t.Fatalf("projectRoot = %q, want %q", got, root)
	}
	if got := projectRoot(root); got != root {
		t.Fatalf("projectRoot of the root = %q, want %q", got, root)
	}
}

// pathTool reports a path argument without touching the filesystem.
type pathTool struct{}

func (pathTool) Name() string { return "touch" }

func (pathTool) Schema() openai.Schema {
	return openai.Schema{Name: "touch", Description: "test tool", Params: json.RawMessage(`{"type":"object"}`)}
}

func (pathTool) Run(context.Context, json.RawMessage) (openai.ToolOutput, error) {
	return openai.ToolOutput{Text: "ok"}, nil
}

func (pathTool) Meta(json.RawMessage) tool.Meta { return tool.Meta{Offered: true} }

func TestRunAddsScopedInstructionsAfterTheResults(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, filepath.Join(dir, "a"), "a rules\n")
	target := filepath.Join(dir, "a", "file.go")
	args := `{"path":` + quoteJSON(t, target) + `}`

	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "touch", args)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	var notices []string
	a := New(Config{
		Provider:     p,
		Tools:        tool.Tools{pathTool{}},
		Model:        "test",
		System:       "system",
		Instructions: LoadInstructions(dir),
		Events: func(e Event) {
			if e.Kind == EventNotice {
				notices = append(notices, e.Notice.Text)
			}
		},
	})
	tune(a, agentOpts{toolBudget: 4096})

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	msgs := p.reqs[1].Messages
	if len(msgs) != 4 {
		t.Fatalf("messages = %+v, want a user turn, a call, a result and a note", msgs)
	}
	if msgs[2].Role != openai.RoleTool {
		t.Fatalf("message 3 = %q, want the tool result first", msgs[2].Role)
	}
	note := msgs[3]
	if note.Role != openai.RoleSystem || !strings.Contains(note.Text, "## a/AGENTS.md\n\na rules") {
		t.Fatalf("note = %+v, want the scoped instructions", note)
	}
	if got := notices; len(got) != 1 || got[0] != "project instructions: a/AGENTS.md" {
		t.Fatalf("notices = %v, want one naming the file", got)
	}
}

func TestRunDoesNotRepeatInstructionsAcrossTurns(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, filepath.Join(dir, "a"), "a rules\n")
	args := `{"path":` + quoteJSON(t, filepath.Join(dir, "a", "file.go")) + `}`
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "touch", args)}}},
		{chunks: []openai.Chunk{{Text: "one"}}},
		{chunks: []openai.Chunk{{Call: call("c2", "touch", args)}}},
		{chunks: []openai.Chunk{{Text: "two"}}},
	}}
	a := New(Config{
		Provider:     p,
		Tools:        tool.Tools{pathTool{}},
		Model:        "test",
		System:       "system",
		Instructions: LoadInstructions(dir),
	})

	if err := a.Run(context.Background(), "first"); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if err := a.Run(context.Background(), "second"); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	notes := 0
	for _, m := range p.reqs[3].Messages {
		if m.Role == openai.RoleSystem && strings.Contains(m.Text, "a rules") {
			notes++
		}
	}
	if notes != 1 {
		t.Fatalf("scoped note appears %d times, want 1", notes)
	}
}

func TestRunSystemPromptCarriesInstructions(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, dir, "root rules\n")
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "ok"}}}}}
	a := New(Config{Provider: p, Model: "test", System: "system", Instructions: LoadInstructions(dir)})

	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if system := p.reqs[0].System; !strings.Contains(system, "# Project instructions") || !strings.Contains(system, "## AGENTS.md\n\nroot rules") {
		t.Fatalf("system prompt = %q, want the project instructions", system)
	}
}

// /new keeps the process, so a root AGENTS.md edited during the session has to
// be read again for the next turn, and announced again because the transcript it
// was announced into is gone.
func TestResetReloadsProjectInstructions(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, dir, "old rules\n")
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "ok"}}},
		{chunks: []openai.Chunk{{Text: "ok"}}},
	}}
	var notices []string
	a := New(Config{Provider: p, Model: "test", System: "system", Instructions: LoadInstructions(dir),
		Events: func(e Event) {
			if e.Kind == EventNotice {
				notices = append(notices, e.Notice.Text)
			}
		}})

	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	writeInstructions(t, dir, "new rules\n")
	a.Reset()
	if len(notices) != 1 || notices[0] != "project instructions: AGENTS.md" {
		t.Fatalf("notices after reset = %v, want one naming the file", notices)
	}
	if err := a.Run(context.Background(), "again"); err != nil {
		t.Fatalf("Run after reset: %v", err)
	}
	if system := p.reqs[1].System; !strings.Contains(system, "new rules") || strings.Contains(system, "old rules") {
		t.Fatalf("system prompt after reset = %q, want the guidance as it is on disk now", system)
	}
}

func TestInstructionsResetReloadsTheUpFrontFiles(t *testing.T) {
	dir := t.TempDir()
	writeInstructions(t, dir, "root rules\n")
	writeInstructions(t, filepath.Join(dir, "a"), "a rules\n")
	i := LoadInstructions(dir)

	if load := i.Access("a/file.go"); len(load.Files) != 1 {
		t.Fatalf("first access = %v, want a/AGENTS.md", instructionNames(load.Files))
	}
	writeInstructions(t, dir, "new root rules\n")
	i.reset()
	if got := i.section(); strings.Contains(got, "a rules") || !strings.Contains(got, "new root rules") || strings.Contains(got, "\n\nroot rules") {
		t.Fatalf("section after reset = %q, want only the root file as it is now", got)
	}
	if load := i.Access("a/file.go"); len(load.Files) != 1 {
		t.Fatalf("access after reset = %v, want a/AGENTS.md again", instructionNames(load.Files))
	}
}

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return string(data)
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
