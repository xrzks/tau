package cli

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"strings"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/tool"
)

// failureTail is how much of a failed call's output headless prints. It is more
// generous than the TUI's preview because nothing here can open the rest
// afterwards, and the final line — the exit note — is what a reader greps for.
const failureTail = 20

// headlessSink returns the event sink for headless runs plus a finish function
// that terminates the answer with a newline so it does not run into the shell
// prompt. An empty answer prints nothing. The finish function returns the first
// output write or flush error. Tool starts and results go to stderr, with the
// tail of a failed call's output: a pipeline has no reveal key, so that tail is
// the only copy the reader gets. Successful completions are also recorded in the
// optional debug log.
func headlessSink(stdout, stderr io.Writer, logger *log.Logger) (agent.Events, func() error) {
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
				fmt.Fprintf(stderr, "[tool] %s %s\n", e.Call.Name, tool.Summary(e.Call.Name, e.Call.Args))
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
						fmt.Fprintln(stderr, "[tool] error")
					} else {
						fmt.Fprintf(stderr, "[tool] error: %s\n", msg)
					}
				}
				return
			}

			res := tool.Summarise(name, e.Text, e.IsError)
			fmt.Fprintf(stderr, "[tool] %s -> %s\n", name, res.Meta)
			rows := res.Preview
			if e.IsError {
				rows = res.Tail(failureTail)
			}
			for _, line := range rows {
				fmt.Fprintf(stderr, "  %s\n", line)
			}
			if !e.IsError && logger != nil {
				logger.Printf("[tool] done (%d bytes)", len(e.Text))
			}
		case agent.EventCompacted:
			if e.Compaction != nil {
				fmt.Fprintf(stderr, "[compact] %d messages summarized, %d kept\n", e.Compaction.Removed, e.Compaction.Kept)
			}
		case agent.EventError:
			if e.Err != nil {
				fmt.Fprintf(stderr, "tau: %s\n", agent.ErrorText(e.Err))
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
