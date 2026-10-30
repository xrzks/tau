package tool

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Result is one call's outcome condensed for a front end that shows output.
type Result struct {
	Meta    string
	Lines   []string
	Preview []string
	// More is how many rows the preview left out, and zero for a tool that
	// shows no preview at all: its status already says everything worth a row.
	More int
}

// Tail returns the last n rows, for a front end that has no key to reveal the
// rest.
func (r Result) Tail(n int) []string {
	if n <= 0 || len(r.Lines) <= n {
		return r.Lines
	}

	return r.Lines[len(r.Lines)-n:]
}

const (
	// PreviewRows bounds the rows a failure shows before the reader asks for
	// the rest.
	PreviewRows = 6
	// ShortRows is the length at which a success is shown whole: below it the
	// output is cheaper than the line count that would replace it.
	ShortRows = 3
)

// exitCodeNote matches the note the agent appends to a failed result, so the
// status row can carry the code instead of repeating it in the preview.
var exitCodeNote = regexp.MustCompile(`^exit code (-?\d+)$`)

// Summarise condenses one result.
func Summarise(name, text string, isErr bool) Result {
	lines := outputLines(text)

	// The exit code is the one fact a failed command has to state, and it is the last
	// line the agent appends.
	code, hasCode := "", false
	if name == "bash" {
		if code, hasCode = exitCode(lines); hasCode {
			lines = lines[:len(lines)-1]
		}
	}

	// The count describes what is left to show, so it counts the lines after
	// the note is lifted.
	meta := lineLabel(len(lines))
	switch {
	case hasCode && meta != "":
		meta = code + " · " + meta
	case hasCode:
		meta = code
	}

	res := Result{Meta: meta, Lines: lines}
	// A successful read shows nothing: the content is the file the call line already
	// names.
	switch {
	case name == "read" && !isErr:
	case name == "write" || name == "edit":
		// The confirmation is one line and says all there is to say.
		if n := len(lines); n > 0 {
			res.Meta = lines[n-1]
		} else {
			res.Meta = "done"
		}
	default:
		res.Preview = previewLines(lines, isErr)
		res.More = len(lines) - len(res.Preview)
	}

	// A failure with no output of its own still has to say something: a bare
	// failure marker with no result row reads as a call that never finished.
	if res.Meta == "" && isErr {
		res.Meta = "error"
	}

	return res
}

// previewLines decides what a call shows unasked.
func previewLines(lines []string, isErr bool) []string {
	switch {
	case isErr:
		if len(lines) > PreviewRows {
			return lines[len(lines)-PreviewRows:]
		}

		return lines
	case len(lines) == 0 || len(lines) > ShortRows:
		return nil
	}

	return lines
}

// lineLabel names a line count in the singular when there is one of them, and
// says nothing when there is no output at all: a result with an empty body
// needs no row to report that it has none.
func lineLabel(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 line"
	default:
		return fmt.Sprintf("%d lines", n)
	}
}

// exitCode lifts the failure note off a bash result.
func exitCode(lines []string) (string, bool) {
	if len(lines) == 0 {
		return "", false
	}
	m := exitCodeNote.FindStringSubmatch(lines[len(lines)-1])
	if m == nil {
		return "", false
	}

	return "exit " + m[1], true
}

// outputLines splits a result into rows fit to draw: escapes and control
// characters gone, each carriage return keeping only the frame it finished, and
// trailing blank rows dropped.
func outputLines(text string) []string {
	raw := strings.Split(ansi.Strip(text), "\n")
	out := make([]string, 0, len(raw))
	for _, l := range raw {
		if i := strings.LastIndexByte(l, '\r'); i >= 0 {
			l = l[i+1:]
		}
		out = append(out, strings.TrimRight(printable(l), " \t"))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}

	return out
}

// printable expands tabs and drops the control characters a truncated escape
// sequence can leave behind.
func printable(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}
