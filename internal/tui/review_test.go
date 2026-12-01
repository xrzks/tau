package tui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/change"
)

// editModel is a sized model after a turn that rewrote a.txt and created b.txt
// under a fresh root.
func editModel(t *testing.T) (*model, string) {
	t.Helper()
	root := t.TempDir()
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := change.New(root, filepath.Join(t.TempDir(), "snap"))
	if err := set.Begin(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, data string }{{"a.txt", "new\n"}, {"b.txt", "fresh\n"}} {
		if err := os.WriteFile(filepath.Join(root, c.name), []byte(c.data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := set.End(); err != nil {
		t.Fatal(err)
	}
	m := newModel(t.Context(), Options{Changes: set})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	return m, root
}

func viewText(m *model) string { return ansi.Strip(m.View().Content) }

func TestChangesWaitForReview(t *testing.T) {
	m, _ := editModel(t)
	if got := viewText(m); !strings.Contains(got, "2 changed files · /changes to keep or revert") {
		t.Fatalf("view = %q, want the reminder under the prompt", got)
	}

	m.submit("/changes")
	if !m.review.open {
		t.Fatal("/changes did not open the panel")
	}
	got := viewText(m)
	for _, want := range []string{"changed files · 2 files", "> M a.txt", "A b.txt", "-old", "+new"} {
		if !strings.Contains(got, want) {
			t.Fatalf("panel =\n%s\nwant it to contain %q", got, want)
		}
	}
}

func TestPanelKeepsRevertsAndReports(t *testing.T) {
	m, root := editModel(t)
	m.submit("/changes")

	m.handleKey(typeKey("j"))
	if got := viewText(m); !strings.Contains(got, "> A b.txt") || !strings.Contains(got, "+fresh") {
		t.Fatalf("panel =\n%s\nwant b.txt selected with its diff", got)
	}
	m.handleKey(typeKey("n"))
	m.handleKey(typeKey("y"))

	if m.review.open {
		t.Fatal("the panel stayed open with nothing left to decide")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "new\n" {
		t.Fatalf("a.txt = %q, want it kept", data)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("b.txt exists (%v), want it reverted", err)
	}
	if m.opts.Changes.Len() != 0 || strings.Contains(viewText(m), "changed") {
		t.Fatal("the reminder outlived the changes")
	}
	scroll := strings.Join(printed(m), "\n")
	if !strings.Contains(scroll, "reverted b.txt") || !strings.Contains(scroll, "kept a.txt") || strings.Contains(scroll, "+new") {
		t.Fatalf("scrollback =\n%s\nwant the verdicts and no diff", scroll)
	}
	if !strings.Contains(m.report, "- b.txt: reverted") || !strings.Contains(m.report, "- a.txt: kept") {
		t.Fatalf("report = %q", m.report)
	}
}

func TestPanelCloseLeavesTheRestPending(t *testing.T) {
	m, root := editModel(t)
	m.submit("/changes")
	m.handleKey(typeKey("esc"))

	if m.review.open || m.opts.Changes.Len() != 2 || m.report != "" {
		t.Fatalf("open %v, pending %d, report %q: closing untouched should change nothing", m.review.open, m.opts.Changes.Len(), m.report)
	}
	m.submit("/changes")
	m.handleKey(typeKey("a"))
	if m.opts.Changes.Len() != 0 {
		t.Fatalf("%d still pending after keep all", m.opts.Changes.Len())
	}
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "fresh\n" {
		t.Fatalf("b.txt = %q, want it kept", data)
	}
}

func TestRevertRefusedForALaterEdit(t *testing.T) {
	m, root := editModel(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.submit("/changes")
	m.handleKey(typeKey("n"))

	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "mine\n" {
		t.Fatalf("a.txt = %q; a revert must not undo the user's own edit", data)
	}
	if scroll := strings.Join(printed(m), "\n"); !strings.Contains(scroll, "not reverted a.txt") {
		t.Fatalf("scrollback =\n%s\nwant the refusal", scroll)
	}
}

func TestChangesWithNothingPending(t *testing.T) {
	m := newModel(t.Context(), Options{Changes: change.New(t.TempDir(), filepath.Join(t.TempDir(), "snap"))})
	m.submit("/changes")
	if m.review.open || !strings.Contains(strings.Join(printed(m), "\n"), "no changes to review") {
		t.Fatal("/changes with nothing pending should say so and stay closed")
	}
}
