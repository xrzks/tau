package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// failureTail is how much of a failed call's output headless prints.
const failureTail = 20

// headlessWriter is the sink for headless runs: the answer on stdout and the
// harness's remarks on stderr.
type headlessWriter struct {
	out    *bufio.Writer
	stderr io.Writer
	// wrote and newline track the answer, so finish can terminate a line that
	// did not end in one.
	wrote, newline bool
	outputErr      error
}

var _ agent.Sink = (*headlessWriter)(nil)

// headlessSink returns the event sink for headless runs plus a finish function
// that terminates the answer with a newline so it does not run into the shell
// prompt.
func headlessSink(stdout, stderr io.Writer) (agent.Events, func() error) {
	w := &headlessWriter{out: bufio.NewWriter(stdout), stderr: stderr, newline: true}
	sink := func(e agent.Event) { e.Present(w) }

	finish := func() error {
		if w.wrote && !w.newline {
			w.write("\n")
		}

		return w.outputErr
	}

	return sink, finish
}

// write sends answer text to the buffered stdout, keeping the first write error
// for finish to report.
func (w *headlessWriter) write(text string) {
	if w.outputErr != nil {
		return
	}
	_, w.outputErr = w.out.WriteString(text)
	if w.outputErr == nil {
		w.outputErr = w.out.Flush()
	}
}

func (w *headlessWriter) Text(text string) {
	w.write(text)
	if text != "" {
		w.wrote, w.newline = true, strings.HasSuffix(text, "\n")
	}
}

func (w *headlessWriter) Call(c agent.Call) {
	if c.Started {
		_, _ = fmt.Fprintf(w.stderr, "[tool] %s %s\n", c.Part.Name, c.Summary)

		return
	}
	// A result with no call carries only the reason the call never started.
	if c.Part.Name == "" {
		if c.IsError {
			msg := strings.TrimSpace(strings.Join(c.Result.Lines, "\n"))
			if msg == "" {
				_, _ = fmt.Fprintln(w.stderr, "[tool] error")
			} else {
				_, _ = fmt.Fprintf(w.stderr, "[tool] error: %s\n", msg)
			}
		}

		return
	}

	_, _ = fmt.Fprintf(w.stderr, "[tool] %s -> %s\n", c.Part.Name, c.Result.Meta)
	rows := c.Result.Preview
	if c.IsError {
		rows = c.Result.Tail(failureTail)
	}
	for _, line := range rows {
		_, _ = fmt.Fprintf(w.stderr, "  %s\n", line)
	}
}

func (w *headlessWriter) Notice(n agent.Notice) {
	switch n.Kind {
	case agent.NoticeRetry:
		_, _ = fmt.Fprintf(w.stderr, "[retry] %s\n", n.Text)
	case agent.NoticeCompacted:
		if c := n.Compaction; len(c.Stubs) > 0 {
			_, _ = fmt.Fprintf(w.stderr, "[compact] %d old tool results dropped\n", len(c.Stubs))
		} else {
			_, _ = fmt.Fprintf(w.stderr, "[compact] %d messages summarized, %d kept\n", c.Removed, c.Kept)
		}
	default:
		_, _ = fmt.Fprintf(w.stderr, "[notice] %s\n", n.Text)
	}
}

func (w *headlessWriter) Usage(*openai.Usage) {}

// Steer never fires: a headless run reads its one prompt and nothing after.
func (w *headlessWriter) Steer(string) {}

func (w *headlessWriter) Done(err error) {
	// An interrupt is the user's own doing, so it gets no diagnostic.
	if err != nil && !errors.Is(err, context.Canceled) {
		_, _ = fmt.Fprintf(w.stderr, "tau: %s\n", agent.ErrorText(err))
	}
}
