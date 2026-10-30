package tui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func writePickerFile(t *testing.T, root, path, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileListResult executes a returned command (including a batch with textarea
// commands) without delivering its result. Tests control when Update sees it.
func fileListResult(t *testing.T, cmd tea.Cmd) filesListedMsg {
	t.Helper()
	var find func(tea.Cmd) (filesListedMsg, bool)
	find = func(cmd tea.Cmd) (filesListedMsg, bool) {
		if cmd == nil {
			return filesListedMsg{}, false
		}
		switch msg := cmd().(type) {
		case filesListedMsg:
			return msg, true
		case tea.BatchMsg:
			for _, child := range msg {
				if result, ok := find(child); ok {
					return result, true
				}
			}
		}
		return filesListedMsg{}, false
	}
	if msg, ok := find(cmd); ok {
		return msg
	}
	t.Fatal("command did not return a file list")
	return filesListedMsg{}
}

func TestFilePickerLoadsOutsideUpdateAndView(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writePickerFile(t, root, "alpha.go", "")
	m := newModel(context.Background(), "test")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 15})

	_, cmd := m.Update(keyPress('@'))
	t.Cleanup(m.composer.cancelFiles)
	if cmd == nil || m.composer.filesPhase != filesLoading || len(m.composer.files) != 0 {
		t.Fatalf("picker did not defer loading: phase=%v files=%q", m.composer.filesPhase, m.composer.files)
	}
	if got := m.completions(); len(got) != 0 {
		t.Fatalf("loading completions = %+v, want no selectable rows", got)
	}
	lines := m.completionLines(80)
	if len(lines) != 1 || !strings.Contains(ansi.Strip(lines[0]), "Loading files...") {
		t.Fatalf("loading menu = %q", lines)
	}
	m.View()
	if m.composer.filesPhase != filesLoading || len(m.composer.files) != 0 {
		t.Fatal("rendering changed the discovery phase or file list")
	}

	// Creation after Update/View but before the command executes proves that
	// discovery is deferred, not merely delivery of a synchronous scan.
	writePickerFile(t, root, "later.go", "")
	msg := fileListResult(t, cmd)
	if m.composer.filesPhase != filesLoading || len(m.composer.files) != 0 {
		t.Fatal("background command mutated the model")
	}
	m.Update(msg)
	if m.composer.filesPhase != filesLoaded || !slices.Equal(m.composer.files, []string{"alpha.go", "later.go"}) {
		t.Fatalf("loaded files = %q, phase=%v", m.composer.files, m.composer.filesPhase)
	}
}

func TestFilePickerKeepsTypingWhileLoading(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writePickerFile(t, root, "alpha.go", "")
	writePickerFile(t, root, "beta.go", "")
	m := newModel(context.Background(), "test")
	_, cmd := m.Update(tea.PasteMsg{Content: "explain @"})
	t.Cleanup(m.composer.cancelFiles)
	request := m.composer.filesRequest

	m.Update(tea.KeyPressMsg(tab()))
	if m.busy() || m.composer.input.Value() != "explain @" {
		t.Fatalf("Tab changed/submitted loading prompt: %q, busy=%v", m.composer.input.Value(), m.busy())
	}
	m.Update(keyPress('a'))
	m.Update(keyPress('l'))
	if m.composer.input.Value() != "explain @al" || m.composer.filesRequest != request {
		t.Fatalf("query edit restarted loading: input=%q request=%d, want %d", m.composer.input.Value(), m.composer.filesRequest, request)
	}
	m.composer.comp = 99
	m.Update(fileListResult(t, cmd))
	matches := m.completions()
	if len(matches) != 1 || matches[0].name != "alpha.go" || m.composer.comp != 0 {
		t.Fatalf("loaded query matches = %+v, selection=%d", matches, m.composer.comp)
	}
	m.Update(tea.KeyPressMsg(tab()))
	if m.composer.input.Value() != "explain @alpha.go " {
		t.Fatalf("completed input = %q", m.composer.input.Value())
	}
}

func TestEnterSubmitsWhileFilePickerLoads(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.PasteMsg{Content: "explain @rend"})
	t.Cleanup(m.composer.cancelFiles)
	if m.composer.filesPhase != filesLoading {
		t.Fatal("expected file discovery to be loading")
	}
	stale := filesListedMsg{request: m.composer.filesRequest, files: []string{"render.go"}}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.busy() || m.composer.input.Value() != "" {
		t.Fatalf("busy=%v, input=%q; want the prompt submitted", m.busy(), m.composer.input.Value())
	}
	if len(m.transcript.blocks) != 1 || m.transcript.blocks[0].kind != blockUserText || m.transcript.blocks[0].text != "explain @rend" {
		t.Fatalf("blocks = %+v, want the typed mention without completion", m.transcript.blocks)
	}
	if m.composer.filesPhase != filesUnloaded || m.composer.filesCancel != nil {
		t.Fatal("submission did not cancel file discovery")
	}
	m.Update(stale)
	if m.composer.filesPhase != filesUnloaded || len(m.composer.files) != 0 {
		t.Fatal("submitted prompt accepted a stale file list")
	}
}

func TestFilePickerRejectsClosedAndSupersededResults(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.PasteMsg{Content: "@"})
	t.Cleanup(m.composer.cancelFiles)
	old := filesListedMsg{request: m.composer.filesRequest, files: []string{"old.go"}}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.composer.filesPhase != filesUnloaded || m.composer.filesCancel != nil || len(m.completionLines(80)) != 0 {
		t.Fatal("closing the picker did not cancel loading")
	}
	m.Update(old)
	if m.composer.filesPhase != filesUnloaded || len(m.composer.files) != 0 {
		t.Fatal("closed picker accepted an old result")
	}

	m.Update(tea.PasteMsg{Content: "@new"})
	current := filesListedMsg{request: m.composer.filesRequest, files: []string{"new.go"}}
	m.Update(old)
	if m.composer.filesPhase != filesLoading {
		t.Fatal("superseded request ended the current loading state")
	}
	m.Update(current)
	m.Update(old)
	if !slices.Equal(m.composer.files, current.files) || m.composer.filesPhase != filesLoaded {
		t.Fatalf("old result replaced the current list: %q", m.composer.files)
	}
}

func TestFilePickerRefreshesOnReopenAndBareAt(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writePickerFile(t, root, "alpha.go", "")
	m := newModel(context.Background(), "test")
	_, cmd := m.Update(tea.PasteMsg{Content: "@al"})
	t.Cleanup(m.composer.cancelFiles)
	m.Update(fileListResult(t, cmd))
	request := m.composer.filesRequest
	m.Update(keyPress('p'))
	if m.composer.filesRequest != request || m.composer.filesPhase != filesLoaded {
		t.Fatal("editing a loaded query restarted discovery")
	}

	// Returning to a bare @ refreshes even without leaving the token.
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.composer.filesPhase != filesLoading || m.composer.filesRequest == request {
		t.Fatal("bare @ did not refresh the snapshot")
	}
	writePickerFile(t, root, "beta.go", "")
	m.Update(fileListResult(t, cmd))
	if !slices.Contains(m.composer.files, "beta.go") {
		t.Fatalf("refreshed files = %q", m.composer.files)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	writePickerFile(t, root, "gamma.go", "")
	_, cmd = m.Update(tea.PasteMsg{Content: "@gam"})
	if m.composer.filesPhase != filesLoading {
		t.Fatal("reopening with a nonempty query did not refresh")
	}
	m.Update(fileListResult(t, cmd))
	matches := m.completions()
	if len(matches) != 1 || matches[0].name != "gamma.go" {
		t.Fatalf("reopened matches = %+v", matches)
	}
}

func TestFilePickerStartsWhenCursorEntersMention(t *testing.T) {
	m := newModel(context.Background(), "test")
	setInputCursor(t, m, "@alpha", 0)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	t.Cleanup(m.composer.cancelFiles)
	if cmd == nil || m.composer.filesPhase != filesLoading {
		t.Fatal("moving into a mention did not schedule discovery")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.composer.filesPhase != filesUnloaded || m.composer.filesCancel != nil {
		t.Fatal("moving out of a mention did not cancel discovery")
	}
}
