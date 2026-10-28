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
	t.Cleanup(m.cancelFileList)
	if cmd == nil || m.filesPhase != filesLoading || len(m.files) != 0 {
		t.Fatalf("picker did not defer loading: phase=%v files=%q", m.filesPhase, m.files)
	}
	if got := m.completions(); len(got) != 0 {
		t.Fatalf("loading completions = %+v, want no selectable rows", got)
	}
	lines := m.completionLines(80)
	if len(lines) != 1 || !strings.Contains(ansi.Strip(lines[0]), "Loading files...") {
		t.Fatalf("loading menu = %q", lines)
	}
	m.View()
	if m.filesPhase != filesLoading || len(m.files) != 0 {
		t.Fatal("rendering changed the discovery phase or file list")
	}

	// Creation after Update/View but before the command executes proves that
	// discovery is deferred, not merely delivery of a synchronous scan.
	writePickerFile(t, root, "later.go", "")
	msg := fileListResult(t, cmd)
	if m.filesPhase != filesLoading || len(m.files) != 0 {
		t.Fatal("background command mutated the model")
	}
	m.Update(msg)
	if m.filesPhase != filesLoaded || !slices.Equal(m.files, []string{"alpha.go", "later.go"}) {
		t.Fatalf("loaded files = %q, phase=%v", m.files, m.filesPhase)
	}
}

func TestFilePickerKeepsTypingAndDoesNotSubmitWhileLoading(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writePickerFile(t, root, "alpha.go", "")
	writePickerFile(t, root, "beta.go", "")
	m := newModel(context.Background(), "test")
	_, cmd := m.Update(tea.PasteMsg{Content: "explain @"})
	t.Cleanup(m.cancelFileList)
	request := m.filesRequest

	m.Update(tea.KeyPressMsg(tab()))
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.busy() || m.input.Value() != "explain @" {
		t.Fatalf("loading keys changed/submitted prompt: %q, busy=%v", m.input.Value(), m.busy())
	}
	m.Update(keyPress('a'))
	m.Update(keyPress('l'))
	if m.input.Value() != "explain @al" || m.filesRequest != request {
		t.Fatalf("query edit restarted loading: input=%q request=%d, want %d", m.input.Value(), m.filesRequest, request)
	}
	m.comp = 99
	m.Update(fileListResult(t, cmd))
	matches := m.completions()
	if len(matches) != 1 || matches[0].name != "alpha.go" || m.comp != 0 {
		t.Fatalf("loaded query matches = %+v, selection=%d", matches, m.comp)
	}
	m.Update(tea.KeyPressMsg(tab()))
	if m.input.Value() != "explain @alpha.go " {
		t.Fatalf("completed input = %q", m.input.Value())
	}
}

func TestFilePickerRejectsClosedAndSupersededResults(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.Update(tea.PasteMsg{Content: "@"})
	t.Cleanup(m.cancelFileList)
	old := filesListedMsg{request: m.filesRequest, files: []string{"old.go"}}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.filesPhase != filesUnloaded || m.filesCancel != nil || len(m.completionLines(80)) != 0 {
		t.Fatal("closing the picker did not cancel loading")
	}
	m.Update(old)
	if m.filesPhase != filesUnloaded || len(m.files) != 0 {
		t.Fatal("closed picker accepted an old result")
	}

	m.Update(tea.PasteMsg{Content: "@new"})
	current := filesListedMsg{request: m.filesRequest, files: []string{"new.go"}}
	m.Update(old)
	if m.filesPhase != filesLoading {
		t.Fatal("superseded request ended the current loading state")
	}
	m.Update(current)
	m.Update(old)
	if !slices.Equal(m.files, current.files) || m.filesPhase != filesLoaded {
		t.Fatalf("old result replaced the current list: %q", m.files)
	}
}

func TestFilePickerRefreshesOnReopenAndBareAt(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writePickerFile(t, root, "alpha.go", "")
	m := newModel(context.Background(), "test")
	_, cmd := m.Update(tea.PasteMsg{Content: "@al"})
	t.Cleanup(m.cancelFileList)
	m.Update(fileListResult(t, cmd))
	request := m.filesRequest
	m.Update(keyPress('p'))
	if m.filesRequest != request || m.filesPhase != filesLoaded {
		t.Fatal("editing a loaded query restarted discovery")
	}

	// Returning to a bare @ refreshes even without leaving the token.
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.filesPhase != filesLoading || m.filesRequest == request {
		t.Fatal("bare @ did not refresh the snapshot")
	}
	writePickerFile(t, root, "beta.go", "")
	m.Update(fileListResult(t, cmd))
	if !slices.Contains(m.files, "beta.go") {
		t.Fatalf("refreshed files = %q", m.files)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	writePickerFile(t, root, "gamma.go", "")
	_, cmd = m.Update(tea.PasteMsg{Content: "@gam"})
	if m.filesPhase != filesLoading {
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
	t.Cleanup(m.cancelFileList)
	if cmd == nil || m.filesPhase != filesLoading {
		t.Fatal("moving into a mention did not schedule discovery")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.filesPhase != filesUnloaded || m.filesCancel != nil {
		t.Fatal("moving out of a mention did not cancel discovery")
	}
}
