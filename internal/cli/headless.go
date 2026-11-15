package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/xrzks/tau/internal/agent"
)

// onceWriter is the sink for a one-shot answer: the answer on stdout, and on
// stderr the harness's remarks plus, when stderr is a terminal, one status line
// that is erased once the answer starts.
type onceWriter struct {
	out    *bufio.Writer
	stderr io.Writer
	// width is the terminal stderr draws on, or zero when stderr is not one and
	// gets no status line.
	width int
	// shown reports a status line on screen.
	shown bool
	// wrote and newline track the answer, so finish can terminate a line that
	// did not end in one.
	wrote, newline bool
	outputErr      error
}

var _ agent.Sink = (*onceWriter)(nil)

// onceSink returns the event sink for a one-shot answer plus a finish function
// that terminates the answer with a newline so it does not run into the shell
// prompt.
func onceSink(stdout, stderr io.Writer) (agent.Events, func() error) {
	w := &onceWriter{out: bufio.NewWriter(stdout), stderr: stderr, newline: true, width: terminalWidth(stderr)}
	w.status("thinking")
	sink := func(e agent.Event) { e.Present(w) }

	finish := func() error {
		w.clearStatus()
		if w.wrote && !w.newline {
			w.write("\n")
		}

		return w.outputErr
	}

	return sink, finish
}

// terminalWidth is the width of the terminal a stream draws on, or zero when it
// is not a terminal.
func terminalWidth(stream io.Writer) int {
	f, ok := stream.(*os.File)
	if !ok || !term.IsTerminal(f.Fd()) {
		return 0
	}
	width, _, err := term.GetSize(f.Fd())
	if err != nil || width <= 0 {
		return 80
	}

	return width
}

// status replaces the status line. Once the answer has started, the answer is
// what the user watches, so the status line stays away.
func (w *onceWriter) status(text string) {
	if w.width == 0 || w.wrote {
		return
	}
	_, _ = fmt.Fprint(w.stderr, "\r"+ansi.EraseEntireLine+ansi.Truncate("· "+text, w.width-1, "…"))
	w.shown = true
}

func (w *onceWriter) clearStatus() {
	if !w.shown {
		return
	}
	_, _ = fmt.Fprint(w.stderr, "\r"+ansi.EraseEntireLine)
	w.shown = false
}

// write sends answer text to the buffered stdout, keeping the first write error
// for finish to report.
func (w *onceWriter) write(text string) {
	if w.outputErr != nil {
		return
	}
	_, w.outputErr = w.out.WriteString(text)
	if w.outputErr == nil {
		w.outputErr = w.out.Flush()
	}
}

func (w *onceWriter) Text(text string) {
	if text == "" {
		return
	}
	w.clearStatus()
	w.write(text)
	w.wrote, w.newline = true, strings.HasSuffix(text, "\n")
}

func (w *onceWriter) Call(c agent.Call) {
	if !c.Started {
		w.status("thinking")

		return
	}
	text := c.Part.Name
	if c.Summary != "" {
		text += ": " + c.Summary
	}
	w.status(text)
}

func (w *onceWriter) Notice(n agent.Notice) {
	if n.Kind == agent.NoticeRetry {
		w.status("retrying: " + n.Text)

		return
	}
	w.clearStatus()
	_, _ = fmt.Fprintf(w.stderr, "tau: %s\n", n.Text)
}

// Steer never happens: a one-shot answer has no prompt to write to.
func (w *onceWriter) Steer(string) {}

func (w *onceWriter) Done(err error) {
	w.clearStatus()
	// An interrupt is the user's own doing, so it gets no diagnostic.
	if err != nil && !errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintf(w.stderr, "tau: %s\n", agent.ErrorText(err))
	}
}
