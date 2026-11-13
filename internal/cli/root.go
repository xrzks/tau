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
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/sandbox"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// maxInputBytes bounds what piped input attaches to a question.
const maxInputBytes = 1 << 20

// Main runs tau and returns the process exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cfg config
	cmd := newCommand(&cfg, stderr, func(cfg config) int { return run(cfg, stdin, stdout, stderr) })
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

func newAgent(cfg config, opts agent.Config, ask tool.Asker) *agent.Agent {
	opts.Provider = openai.New(openai.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
	})
	opts.Tools = tool.Default(tool.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Scratch: opts.Scratch,
		Ask:     ask,
	})
	opts.Model = cfg.model
	opts.System = cfg.system
	opts.ReasoningEffort = cfg.effort

	return agent.New(opts)
}

func run(cfg config, stdin io.Reader, stdout, stderr io.Writer) int {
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

	// Leaving the boundary is per invocation: the session records it and says
	// so once.
	notice := sandbox.Notice()
	var notices []string
	if notice != "" {
		notices = append(notices, notice)
	}

	cwd, hidden := launchDir()

	var (
		replay       *agent.Replay
		session      *agent.Session
		closeSession func()
	)
	if cfg.continueSession {
		path, err := latestSession(cwd)
		if err != nil {
			return fail(stderr, 2, err.Error())
		}
		session, replay, closeSession, err = openResumedSession(path, agent.Info{Cwd: cwd, Model: cfg.model}, &cfg)
		if err != nil {
			return fail(stderr, 2, fmt.Sprintf("continue session %s: %v", path, err))
		}
		notices = append(notices, resumeNotice(replay))
	} else {
		session, closeSession = openSession(agent.Info{Cwd: cwd, Model: cfg.model}, agent.Meta{
			Effort:    cfg.effort,
			BaseURL:   cfg.baseURL,
			Argv:      os.Args,
			NoCwd:     hidden,
			NoSandbox: notice != "",
		})
	}
	defer func() { closeSession() }()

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
	makeAgent := func(events agent.Events, ask tool.Asker) *agent.Agent {
		a := newAgent(cfg, agent.Config{
			Cwd:     visible,
			Scratch: scratch,
			Events:  withSession(events, session),
		}, ask)
		if replay != nil {
			a.Restore(replay.Messages)
		}

		return a
	}

	if interactive {
		var history []openai.Message
		if replay != nil {
			history = replay.History
		}
		err := tui.Run(tui.Options{
			NewAgent:        makeAgent,
			Model:           cfg.model,
			ReasoningEffort: cfg.effort,
			Notices:         notices,
			History:         history,
			First:           question,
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
	err := makeAgent(sink, nil).Run(ctx, question)
	outputErr := finish()
	if outputErr != nil {
		_, _ = fmt.Fprintf(stderr, "tau: output: %v\n", outputErr)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return 130
	case err != nil || outputErr != nil:
		return 1
	default:
		return 0
	}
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
