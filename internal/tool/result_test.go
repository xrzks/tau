package tool

import (
	"slices"
	"strings"
	"testing"
)

// Output is drawn, not parsed: escapes, control characters and the frames a
// progress bar overwrote must not reach the screen.
func TestSummariseSanitizesOutput(t *testing.T) {
	text := "\x1b[31mred\x1b[0m\n  \rprogress 10%\rprogress 100%\ndone\tnow\x00\n\n"
	res := Summarise("bash", text, false)

	want := []string{"red", "progress 100%", "done    now"}
	if !slices.Equal(res.Preview, want) {
		t.Fatalf("preview = %q, want %q", res.Preview, want)
	}
	if got, want := res.Meta, "3 lines"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
}

// A file's content only restates the call line's path, so a read never previews
// it however short it is.
func TestSummariseReadPreviewsNothing(t *testing.T) {
	res := Summarise("read", "package main\n", false)
	if len(res.Preview) != 0 {
		t.Fatalf("preview = %q, want none", res.Preview)
	}
	if got, want := res.Meta, "1 line"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
}

// A failed read has no file content behind it: its message is the only thing
// that says why, so it is shown without the reader opening the pane.
func TestSummariseReadFailureShowsTheReason(t *testing.T) {
	const text = "read: open foo.go: no such file or directory\n"
	res := Summarise("read", text, true)
	if !slices.Equal(res.Preview, []string{strings.TrimSpace(text)}) {
		t.Fatalf("preview = %q, want the failure text", res.Preview)
	}
	if got, want := res.Meta, "1 line"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
}

// A failure is the case the reader cannot predict, so its output is shown
// without being asked, tail first.
func TestSummariseFailureShowsTheTail(t *testing.T) {
	lines := make([]string, 0, 12)
	for i := range 12 {
		lines = append(lines, string(rune('a'+i)))
	}
	text := strings.Join(lines, "\n")

	res := Summarise("bash", text, true)
	if got, want := len(res.Preview), PreviewRows; got != want {
		t.Fatalf("preview rows = %d, want %d", got, want)
	}
	if got, want := res.Preview[len(res.Preview)-1], "l"; got != want {
		t.Fatalf("last preview row = %q, want the last output line %q", got, want)
	}
	if got, want := res.Meta, "12 lines"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
}

// The exit note is the fact the reader needs first, so it moves up into the
// status row instead of occupying a preview row of its own.
func TestSummariseLiftsTheExitCode(t *testing.T) {
	res := Summarise("bash", "boom\nexit code 1\n", true)
	if got, want := res.Meta, "exit 1 · 1 line"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
	if !slices.Equal(res.Preview, []string{"boom"}) {
		t.Fatalf("preview = %q, want the output without the note", res.Preview)
	}

	empty := Summarise("bash", "exit code 2", true)
	if got, want := empty.Meta, "exit 2"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
	if len(empty.Preview) != 0 {
		t.Fatalf("preview = %q, want none", empty.Preview)
	}
}

// Success is quiet unless it is short enough to read at a glance, which is what
// keeps a build's output from burying the conversation.
func TestSummariseSuccessPreviewsOnlyShortOutput(t *testing.T) {
	short := Summarise("bash", "3 passed", false)
	if !slices.Equal(short.Preview, []string{"3 passed"}) {
		t.Fatalf("preview = %q, want the short output", short.Preview)
	}

	long := Summarise("bash", "a\nb\nc\nd", false)
	if len(long.Preview) != 0 {
		t.Fatalf("preview = %q, want none for long output", long.Preview)
	}
	if got, want := long.Meta, "4 lines"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
}

// A failure with nothing to show still says so, rather than leaving the marker
// alone with no result row under it.
func TestSummariseBareFailureStillReports(t *testing.T) {
	res := Summarise("bash", "", true)
	if got, want := res.Meta, "error"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
}

// A write confirms what it did in one line, which is its whole result.
func TestSummariseWriteUsesTheConfirmation(t *testing.T) {
	res := Summarise("write", "wrote 12 lines to a.go\n", false)
	if got, want := res.Meta, "wrote 12 lines to a.go"; got != want {
		t.Fatalf("meta = %q, want %q", got, want)
	}
	if len(res.Preview) != 0 {
		t.Fatalf("preview = %q, want none", res.Preview)
	}
}

func TestResultTail(t *testing.T) {
	res := Summarise("bash", "a\nb\nc\n", false)
	if got, want := res.Tail(2), []string{"b", "c"}; !slices.Equal(got, want) {
		t.Fatalf("tail = %q, want %q", got, want)
	}
	if got, want := res.Tail(0), res.Lines; !slices.Equal(got, want) {
		t.Fatalf("tail = %q, want every row", got)
	}
}

// The image description is the only thing a successful read result says, so the
// result pane keeps it even though the preview stays empty.
func TestSummariseReadImageKeepsTheDescription(t *testing.T) {
	const text = "PNG image: 4x3 -> 2x1; resized; source: /tmp/shot.png\n"

	res := Summarise("read", text, false)
	if len(res.Lines) != 1 || res.Lines[0] != strings.TrimSpace(text) {
		t.Fatalf("lines = %q", res.Lines)
	}
	if res.Meta != "1 line" || len(res.Preview) != 0 {
		t.Fatalf("result = %+v, want a hidden preview and one line", res)
	}
}

// The transcript form is the raw text, abridged only when it outgrows the file's
// budget, and the marker says how much was dropped.
func TestSummariseCarriesTheTranscriptForm(t *testing.T) {
	short := Summarise("bash", "ok\n", false)
	if got, want := short.Transcript, "ok\n"; got != want {
		t.Fatalf("transcript = %q, want %q", got, want)
	}

	long := strings.Repeat("a line of output\n", 400)
	abridged := Summarise("bash", long, false).Transcript
	if len(abridged) > TranscriptBytes+128 {
		t.Fatalf("transcript = %d bytes, want about the %d-byte budget", len(abridged), TranscriptBytes)
	}
	if !strings.Contains(abridged, "transcript keeps") {
		t.Fatalf("transcript = %q, want the marker that says the file is abridged", abridged)
	}
}
