package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editFile writes content and returns its path.
func editFile(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func runEdit(t *testing.T, path, edits string) (string, error) {
	t.Helper()

	res, err := (Edit{}).Run(context.Background(), []byte(fmt.Sprintf(`{"path":%q,"edits":%s}`, path, edits)))

	return res.Text, err
}

func fileString(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// One call must apply several replacements, matched against the original file
// and in whatever order the model listed them.
func TestEditAppliesEveryReplacement(t *testing.T) {
	path := editFile(t, "one\ntwo\nthree\n")

	out, err := runEdit(t, path, `[
		{"old":"three","new":"3"},
		{"old":"one","new":"1"},
		{"old":"two","new":"2"}
	]`)
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if want := "1\n2\n3\n"; fileString(t, path) != want {
		t.Fatalf("file = %q, want %q", fileString(t, path), want)
	}
	if want := fmt.Sprintf("replaced 3 occurrences in %s", path); out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

// A replacement that fails validation must leave the file exactly as it was,
// even when the replacements before it were valid.
func TestEditIsAllOrNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits string
		want  string
	}{
		{"not found", `[{"old":"one","new":"1"},{"old":"missing","new":"x"}]`, "not found"},
		{"ambiguous", `[{"old":"one","new":"1"},{"old":"o","new":"0"}]`, "matched"},
		{"empty old", `[{"old":"one","new":"1"},{"old":"","new":"x"}]`, "must not be empty"},
		{"missing new", `[{"old":"one","new":"1"},{"old":"two"}]`, "new is required"},
		{"overlap", `[{"old":"one","new":"1"},{"old":"one\ntwo","new":"x"}]`, "overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const original = "one\ntwo\nthree\n"
			path := editFile(t, original)

			_, err := runEdit(t, path, tc.edits)
			if err == nil {
				t.Fatal("edit succeeded, want a validation error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
			if got := fileString(t, path); got != original {
				t.Fatalf("file = %q, want it untouched", got)
			}
		})
	}
}

// Replacements matched against the original file can claim the same bytes; the
// batch is rejected rather than applied twice.
func TestEditRejectsOverlappingReplacements(t *testing.T) {
	path := editFile(t, "alpha beta\n")

	_, err := runEdit(t, path, `[{"old":"alpha beta","new":"x"},{"old":"beta","new":"y"}]`)
	if err == nil {
		t.Fatal("edit accepted overlapping replacements")
	}
	for _, want := range []string{"replacements 1 and 2 overlap", "line 1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want it to contain %q", err, want)
		}
	}
	if got := fileString(t, path); got != "alpha beta\n" {
		t.Fatalf("file = %q, want it untouched", got)
	}
}

// The same replacement listed twice claims the same bytes twice, so it is an
// overlap rather than two replacements.
func TestEditRejectsRepeatedReplacement(t *testing.T) {
	path := editFile(t, "alpha\n")

	if _, err := runEdit(t, path, `[{"old":"alpha","new":"a"},{"old":"alpha","new":"b"}]`); err == nil {
		t.Fatal("edit applied the same replacement twice")
	}
	if got := fileString(t, path); got != "alpha\n" {
		t.Fatalf("file = %q, want it untouched", got)
	}
}

// A failing replacement is named by its position so the model can find it.
func TestEditNamesTheFailingReplacement(t *testing.T) {
	path := editFile(t, "one\ntwo\n")

	_, err := runEdit(t, path, `[{"old":"one","new":"1"},{"old":"missing","new":"2"},{"old":"two","new":"2"}]`)
	if err == nil {
		t.Fatal("edit succeeded, want a validation error")
	}
	if !strings.Contains(err.Error(), "replacement 2 of 3") {
		t.Fatalf("error = %v, want it to name replacement 2 of 3", err)
	}
}

func TestEditRequiresEdits(t *testing.T) {
	path := editFile(t, "one\n")

	for _, edits := range []string{`null`, `[]`} {
		if _, err := runEdit(t, path, edits); err == nil {
			t.Fatalf("edit with edits=%s succeeded, want an error", edits)
		}
	}
	if got := fileString(t, path); got != "one\n" {
		t.Fatalf("file = %q, want it untouched", got)
	}
}

// A CRLF checkout must be editable with the LF text read handed back.
func TestEditMatchesCRLF(t *testing.T) {
	path := editFile(t, "a\r\nb\r\nc\r\n")

	out, err := runEdit(t, path, `[{"old":"a\nb","new":"x\ny"},{"old":"c","new":"z"}]`)
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if want := "x\r\ny\r\nz\r\n"; fileString(t, path) != want {
		t.Fatalf("file = %q, want %q", fileString(t, path), want)
	}
	if want := fmt.Sprintf("replaced 2 occurrences in %s", path); out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

// An old that needs no CRLF form to match still gets its new text normalised, so
// a single-line replacement cannot leave the file with mixed line endings.
func TestEditWritesCRLFForALFMatch(t *testing.T) {
	path := editFile(t, "one\r\ntwo\r\nthree\r\n")

	if _, err := runEdit(t, path, `[{"old":"one","new":"first\ninserted"},{"old":"three","new":"x\r\ny"}]`); err != nil {
		t.Fatalf("edit: %v", err)
	}
	if want := "first\r\ninserted\r\ntwo\r\nx\r\ny\r\n"; fileString(t, path) != want {
		t.Fatalf("file = %q, want %q", fileString(t, path), want)
	}
}

// A one-character old matches every line of a large file; the diagnostic names a
// bounded number of lines instead of all of them.
func TestEditAmbiguousMatchIsBounded(t *testing.T) {
	path := editFile(t, strings.Repeat("a\n", 200000))

	_, err := runEdit(t, path, `[{"old":"a","new":"b"}]`)
	if err == nil {
		t.Fatal("edit accepted an ambiguous old")
	}
	if want := "matched 200000 times at lines 1, 2, 3, 4, 5, 6, 7, 8, 9, 10 and 199990 more"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

// A miss that only differs in whitespace names the line and quotes the file's
// real text, without applying the loose match.
func TestEditMissHintsAtWhitespace(t *testing.T) {
	content := "package x\n\nfunc f() {\n\tif ok {\n\t\treturn  \n\t}\n}\n"
	path := editFile(t, content)

	_, err := runEdit(t, path, `[{"old":"    if ok {\n        return\n    }","new":"x"}]`)
	if err == nil {
		t.Fatal("edit applied a loose match")
	}
	msg := err.Error()
	for _, want := range []string{"old text not found", "matches line 4 if whitespace", "4\t\tif ok {\n5\t\t\treturn  \n6\t\t}\n"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error = %q, want it to contain %q", msg, want)
		}
	}
	if fileString(t, path) != content {
		t.Fatal("file changed")
	}
}

// A loose match in several places lists them instead of quoting one.
func TestEditMissHintListsLooseMatches(t *testing.T) {
	path := editFile(t, "\ta = 1\n\ta = 1\n")

	_, err := runEdit(t, path, `[{"old":"a  = 1","new":"x"}]`)
	if err == nil || !strings.Contains(err.Error(), "match 2 places, at lines 1, 2") {
		t.Fatalf("error = %v, want both loose matches listed", err)
	}
}

// Text that is not in the file even loosely gets the plain message.
func TestEditMissWithoutLooseMatch(t *testing.T) {
	path := editFile(t, "one\ntwo\n")

	_, err := runEdit(t, path, `[{"old":"three","new":"x"}]`)
	if err == nil || err.Error() != fmt.Sprintf("edit: old text not found in %s", path) {
		t.Fatalf("error = %v, want the plain miss", err)
	}
}
