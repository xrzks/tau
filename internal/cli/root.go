// Package cli parses flags and wires the agent to either the inline prompt or a
// one-shot answer on stdout.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/urfave/cli/v3"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/apply"
	"github.com/xrzks/tau/internal/catalog"
	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/sandbox"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// maxInputBytes bounds what piped input attaches to a question.
const maxInputBytes = 1 << 20

// Main runs tau and returns the process exit code. version is reported by
// --version.
func Main(version string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cfg config
	cmd := newCommand(version, &cfg, stderr, func(cfg config) int { return run(cfg, stdin, stdout, stderr) })
	// Parsing and running are one step: the command's action resolves the
	// configuration and starts the agent, after help and usage errors have
	// taken their leave.
	err := cmd.Run(context.Background(), append([]string{"tau"}, args...))
	var exit cli.ExitCoder
	switch {
	case errors.As(err, &exit):
		return exit.ExitCode()
	case err != nil:
		return fail(stderr, 2, err.Error())
	}

	return 0
}

func newAgent(cfg config, opts agent.Config, ask tool.Asker, changes *change.Set, review tool.Reviewer) *agent.Agent {
	opts.Provider = openai.New(openai.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
	})
	opts.Tools = tool.Default(tool.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Scratch: opts.Scratch,
		Ask:     ask,
		Changes: changes,
		Review:  review,
	})
	opts.Model = cfg.model
	opts.System = cfg.system
	opts.ReasoningEffort = cfg.effort

	return agent.New(opts)
}

func run(cfg config, stdin io.Reader, stdout, stderr io.Writer) int {
	// The launcher's descriptor is taken first, before any command could
	// inherit it.
	applier := apply.FromEnv()

	// A prompt needs a terminal to type in and one to draw on; anything else
	// gets one answer.
	interactive := isTerminal(stdin) && isTerminal(stdout)
	question := cfg.question
	if !isTerminal(stdin) {
		input, err := readInput(stdin)
		if err != nil {
			return fail(stderr, 2, fmt.Sprintf("read stdin: %v", err))
		}
		question = withInput(question, input)
	}
	if !interactive && question == "" {
		return fail(stderr, 2, "no question: pass one as arguments or pipe it on stdin")
	}

	// Leaving the boundary is per invocation, so each one says so once.
	notice := sandbox.Notice()
	var notices []string
	if notice != "" {
		notices = append(notices, notice)
	}

	cwd, hidden := launchDir()

	var (
		session *agent.Session
		history []openai.Message
	)
	if cfg.continueSession {
		path, err := latestSession(cwd)
		if err != nil {
			return fail(stderr, 2, err.Error())
		}
		session, history, err = agent.OpenSession(path)
		if err != nil {
			return fail(stderr, 2, fmt.Sprintf("continue session %s: %v", path, err))
		}
		notices = append(notices, "continuing session "+session.ID())
	} else {
		session = agent.NewSession(newSessionPath(), cfg.model, cwd)
	}
	defer func() { _ = session.Close() }()

	scratch := fsutil.ScratchDir(session.ID())
	pruneScratch(fsutil.ScratchRoot(), session.ID(), time.Now())
	if hidden {
		// tau starts in its state directory when the launch directory is
		// hidden; scratch is the better place for a relative path to land.
		if err := os.MkdirAll(scratch, 0o700); err == nil {
			_ = os.Chdir(scratch)
		}
	}

	visible := cwd
	if hidden {
		visible = ""
	}

	// A hidden launch directory hides its project's commands and skills too.
	root := ""
	if !hidden {
		root = catalog.Root(cwd)
	}
	home, _ := os.UserHomeDir()
	cat := catalog.Load(catalog.Dirs(home, root)...)

	// Without a prompt, a question that starts with /name is expanded here.
	if !interactive {
		prompt, ok, err := cat.Expand(question)
		if err != nil {
			return fail(stderr, 2, err.Error())
		}
		if ok {
			question = prompt
		}
	}

	// A hidden launch directory leaves nothing to edit.
	var changes *change.Set
	review := ""
	if !cfg.readOnly && !hidden {
		changes = change.NewSet(cwd, scratch)
		for _, m := range history {
			if m.Role == openai.RoleUser {
				changes.Mention(m.Text)
			}
		}
		changes.Mention(question)
		review = cfg.review
		// Without a prompt, or with --yes, nobody reviews as changes are made.
		if !interactive || cfg.yes {
			review = agent.ReviewEnd
		}
	}

	makeAgent := func(events agent.Events, ask tool.Asker, reviewer tool.Reviewer) *agent.Agent {
		if review != agent.ReviewEach {
			reviewer = nil
		}
		a := newAgent(cfg, agent.Config{
			Cwd:     visible,
			Scratch: scratch,
			Review:  review,
			Skills:  cat.Section(),
			Events:  events,
			Session: session,
		}, ask, changes, reviewer)
		a.Restore(history)

		return a
	}

	if interactive {
		err := tui.Run(tui.Options{
			NewAgent:        makeAgent,
			Model:           cfg.model,
			ReasoningEffort: cfg.effort,
			Notices:         notices,
			History:         history,
			First:           question,
			Changes:         changes,
			Catalog:         cat,
			Applier:         applier,
			Yes:             cfg.yes,
		})
		if err != nil {
			return fail(stderr, 1, err.Error())
		}

		return 0
	}

	for _, n := range notices {
		_, _ = fmt.Fprintf(stderr, "tau: %s\n", n)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sink, finish := onceSink(stdout, stderr)
	// There is no prompt to draw a form in, so the ask tool is withheld.
	err := makeAgent(sink, nil, nil).Run(ctx, question)
	outputErr := finish()
	if outputErr != nil {
		_, _ = fmt.Fprintf(stderr, "tau: output: %v\n", outputErr)
	}
	editsOK := true
	if err == nil && outputErr == nil {
		editsOK = finishEdits(changes, applier, cfg.yes, stdout, stderr)
	} else if changes != nil && changes.Len() > 0 {
		_, _ = fmt.Fprintf(stderr, "tau: %d staged changes dropped: the run did not finish\n", changes.Len())
	}
	switch {
	case errors.Is(err, context.Canceled):
		return 130
	case err != nil || outputErr != nil || !editsOK:
		return 1
	default:
		return 0
	}
}

// finishEdits ends a one-shot run's changes: applied with yes, printed after
// the answer as a patch git apply takes otherwise. It reports whether every
// change it was asked to apply was.
func finishEdits(changes *change.Set, applier apply.Applier, yes bool, stdout, stderr io.Writer) bool {
	if changes == nil || changes.Len() == 0 {
		return true
	}
	if !yes {
		_, _ = fmt.Fprint(stdout, "\n"+changes.Patch())

		return true
	}
	ok := true
	for _, c := range changes.Pending() {
		name := changes.Display(c.Path)
		if err := changes.Apply(c.Path, applier); err != nil {
			ok = false
			_, _ = fmt.Fprintf(stderr, "tau: not applied: %s: %v\n", name, err)

			continue
		}
		_, _ = fmt.Fprintf(stderr, "tau: applied %s %s\n", c.Kind(), name)
	}

	return ok
}

// launchDir is the directory tau was started in, and whether it is hidden from
// the model. Under --no-cwd tau runs elsewhere and the launcher names it.
func launchDir() (string, bool) {
	if dir := os.Getenv(sandbox.NoCwdEnv); dir != "" {
		return dir, true
	}
	cwd, _ := os.Getwd()

	return cwd, false
}

// readInput reads piped input, keeping at most maxInputBytes of it.
func readInput(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxInputBytes+1))
	if err != nil {
		return "", err
	}
	text := string(data)
	if len(data) > maxInputBytes {
		text = string(data[:maxInputBytes]) + "\n[tau: input cut at 1 MiB]"
	}

	return strings.TrimSpace(text), nil
}

// withInput attaches piped input to a question. Input alone is the question.
func withInput(question, input string) string {
	switch {
	case input == "":
		return question
	case question == "":
		return input
	}

	return question + "\n\n<stdin>\n" + input + "\n</stdin>"
}

// isTerminal reports whether a stream is a terminal; anything that is not a
// file, such as a test's buffer, is not.
func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)

	return ok && term.IsTerminal(f.Fd())
}

func fail(stderr io.Writer, code int, msg string) int {
	_, _ = fmt.Fprintf(stderr, "tau: %s\n", msg)

	return code
}
