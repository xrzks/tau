package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/apply"
	"github.com/xrzks/tau/internal/change"
)

// editModel is a sized model with two staged changes under a fresh root: a.txt
// rewritten and b.txt created.
func editModel(t *testing.T) (*model, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := change.NewSet(root, t.TempDir())
	// The panel lists changes in staging order, so stage them in a fixed one.
	for _, c := range []struct{ name, data string }{{"a.txt", "new\n"}, {"b.txt", "fresh\n"}} {
		path, err := set.Resolve(c.name)
		if err != nil {
			t.Fatal(err)
		}
		if err := set.Stage(path, []byte(c.data)); err != nil {
			t.Fatal(err)
		}
	}
	m := newModel(t.Context(), Options{Changes: set, Applier: apply.Local{}})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	return m, root
}

func viewText(m *model) string { return ansi.Strip(m.View().Content) }

func TestStagedChangesWaitForApply(t *testing.T) {
	m, _ := editModel(t)
	if got := viewText(m); !strings.Contains(got, "2 staged changes · /apply to review") {
		t.Fatalf("view = %q, want the staged reminder under the prompt", got)
	}
	if m.endOfTurn() != nil || m.review.open {
		t.Fatal("the end of a turn opened a review; it should wait for /apply")
	}

	m.submit("/apply")
	if !m.review.open {
		t.Fatal("/apply did not open the panel")
	}
	got := viewText(m)
	for _, want := range []string{"staged changes · 2 files", "› M a.txt", "A b.txt", "-old", "+new"} {
		if !strings.Contains(got, want) {
			t.Fatalf("panel =\n%s\nwant it to contain %q", got, want)
		}
	}
}

func TestPanelAppliesDropsAndReports(t *testing.T) {
	m, root := editModel(t)
	m.submit("/apply")

	m.handleKey(typeKey("j"))
	if got := viewText(m); !strings.Contains(got, "› A b.txt") || !strings.Contains(got, "+fresh") {
		t.Fatalf("panel =\n%s\nwant b.txt selected with its diff", got)
	}
	m.handleKey(typeKey("n"))
	m.handleKey(typeKey("y"))

	if m.review.open {
		t.Fatal("the panel stayed open with nothing left to decide")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "new\n" {
		t.Fatalf("a.txt = %q, want it applied", data)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("b.txt exists (%v), want it dropped", err)
	}
	if m.opts.Changes.Len() != 0 || strings.Contains(viewText(m), "staged") {
		t.Fatal("the reminder outlived the changes")
	}
	scroll := strings.Join(printed(m), "\n")
	if !strings.Contains(scroll, "dropped b.txt") || !strings.Contains(scroll, "applied a.txt") || strings.Contains(scroll, "+new") {
		t.Fatalf("scrollback =\n%s\nwant the verdicts and no diff", scroll)
	}
	if !strings.Contains(m.report, "- b.txt: rejected") || !strings.Contains(m.report, "- a.txt: applied") {
		t.Fatalf("report = %q", m.report)
	}
}

func TestPanelCloseKeepsTheRestStaged(t *testing.T) {
	m, root := editModel(t)
	m.submit("/apply")
	m.handleKey(typeKey("esc"))

	if m.review.open || m.opts.Changes.Len() != 2 || m.report != "" {
		t.Fatalf("open %v, staged %d, report %q: closing untouched should change nothing", m.review.open, m.opts.Changes.Len(), m.report)
	}
	m.submit("/apply")
	m.handleKey(typeKey("a"))
	if m.opts.Changes.Len() != 0 {
		t.Fatalf("%d still staged after apply all", m.opts.Changes.Len())
	}
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "fresh\n" {
		t.Fatalf("b.txt = %q, want it created", data)
	}
}

func TestApplyWithNothingStaged(t *testing.T) {
	m := newModel(t.Context(), Options{Changes: change.NewSet(t.TempDir(), t.TempDir())})
	m.submit("/apply")
	if m.review.open || !strings.Contains(strings.Join(printed(m), "\n"), "nothing staged") {
		t.Fatal("/apply with nothing staged should say so and stay closed")
	}
}
