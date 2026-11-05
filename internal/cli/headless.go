package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/tool"
)

// failureTail is how much of a failed call's output headless prints.
const failureTail = 20

// headlessSink returns the event sink for headless runs plus a finish function
// that terminates the answer with a newline so it does not run into the shell
// prompt.
func headlessSink(stdout, stderr io.Writer) (agent.Events, func() error) {
	out := bufio.NewWriter(stdout)
	wrote, newline := false, true
	var outputErr error
	write := func(text string) {
		if outputErr != nil {
			return
		}
		_, outputErr = out.WriteString(text)
		if outputErr == nil {
			outputErr = out.Flush()
		}
	}

	sink := func(e agent.Event) {
		switch e.Kind {
		case agent.EventTextDelta:
			write(e.Text)

			if e.Text != "" {
				wrote, newline = true, strings.HasSuffix(e.Text, "\n")
			}
		case agent.EventCallStart:
			if e.Call != nil {
				_, _ = fmt.Fprintf(stderr, "[tool] %s %s\n", e.Call.Name, e.Summary)
			}
		case agent.EventCallEnd:
			name := ""
			if e.Call != nil {
				name = e.Call.Name
			}
			if name == "" {
				if e.IsError {
					msg := strings.TrimSpace(e.Text)
					if msg == "" {
						_, _ = fmt.Fprintln(stderr, "[tool] error")
					} else {
						_, _ = fmt.Fprintf(stderr, "[tool] error: %s\n", msg)
					}
				}
				return
			}

			res := tool.Summarise(name, e.Text, e.IsError)
			_, _ = fmt.Fprintf(stderr, "[tool] %s -> %s\n", name, res.Meta)
			rows := res.Preview
			if e.IsError {
				rows = res.Tail(failureTail)
			}
			for _, line := range rows {
				_, _ = fmt.Fprintf(stderr, "  %s\n", line)
			}
		case agent.EventNotice:
			_, _ = fmt.Fprintf(stderr, "[notice] %s\n", e.Text)
		case agent.EventCompacted:
			if e.Compaction != nil {
				_, _ = fmt.Fprintf(stderr, "[compact] %d messages summarized, %d kept\n", e.Compaction.Removed, e.Compaction.Kept)
			}
		case agent.EventRetry:
			_, _ = fmt.Fprintf(stderr, "[retry] %s\n", e.Text)
		case agent.EventDone:
			// An interrupt is the user's own doing, so it gets no diagnostic.
			if e.Err != nil && !errors.Is(e.Err, context.Canceled) {
				_, _ = fmt.Fprintf(stderr, "tau: %s\n", agent.ErrorText(e.Err))
			}
		}
	}

	finish := func() error {
		if wrote && !newline {
			write("\n")
		}
		return outputErr
	}

	return sink, finish
}
