// Package cli parses flags and wires the agent to either the TUI or the
// headless sink.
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

	"github.com/charmbracelet/x/term"
	"github.com/urfave/cli/v3"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/sandbox"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// Main runs tau and returns the process exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	var cfg config
	cmd := newCommand(&cfg, stderr, func(cfg config) int { return run(cfg, stdout, stderr) })
	// Parsing and running are one step: the command's action resolves the
	// configuration and starts the agent, after help and usage errors have
	// taken their leave.
	err := cmd.Run(context.Background(), append([]string{"tau"}, args...))
	var exit cli.ExitCoder
	switch {
	// Positional arguments are rejected even when they came with -h, which
	// would otherwise swallow them as a help topic.
	case cmd.Args().Len() > 0:
		return fail(stderr, 2, fmt.Sprintf("unexpected argument %q", cmd.Args().First()))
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
	tools := tool.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Mode:    opts.Mode,
		Ask:     ask,
	}
	opts.Model = cfg.model
	opts.CompactModel = cfg.compactModel
	opts.System = cfg.system
	opts.ReasoningEffort = cfg.effort
	opts.ContextBudget = cfg.budget

	// A subagent shares the provider and model settings but explores with the
	// read-only tools, which leave task out.
	sub := opts
	sub.Tools = tool.Explore(tools)
	cwd, _ := os.Getwd()
	tools.Delegate = agent.NewDelegate(sub, cwd)
	opts.Tools = tool.Default(tools)

	return agent.New(opts)
}

func run(cfg config, stdout, stderr io.Writer) int {
	// Bubbletea waits for keypresses that a pipe or a redirected /dev/null
	// never delivers, so a non-terminal stdin would hang the TUI forever.
	if !cfg.headless && !term.IsTerminal(os.Stdin.Fd()) {
		return fail(stderr, 2, "stdin is not a terminal; use -p to run headless")
	}

	skills := agent.LoadSkills(agent.SkillsDir())

	// Read-only mode is a session property that /ro flips, so one value is shared by
	// the tool set and the TUI.
	mode := tool.NewMode(tool.SandboxAvailable())

	// Leaving the boundary is per invocation: the session records it and the
	// transcript says so once. Running inside somebody else's container is not
	// the same kind of escape, so sandbox.Notice says something else.
	notice := sandbox.Notice()

	cwd, _ := os.Getwd()

	var (
		replay       *agent.Replay
		session      *agent.Session
		closeSession func()
		notices      []string
	)
	if cfg.continueSession || strings.TrimSpace(cfg.resume) != "" {
		path, err := resumePath(cfg, cwd)
		if err != nil {
			return fail(stderr, 2, err.Error())
		}
		session, replay, closeSession, err = openResumedSession(path, agent.Info{Cwd: cwd, Model: cfg.model}, &cfg, mode)
		if err != nil {
			return fail(stderr, 2, fmt.Sprintf("resume session %s: %v", path, err))
		}
		notices = resumeNotices(replay)
		if replay.ReadOnly && !mode.Available() {
			notices = append(notices, "read-only mode needs bwrap on PATH, which only Linux has; write and edit stay withheld")
		}
	} else {
		session, closeSession = openSession(agent.Info{Cwd: cwd, Model: cfg.model}, agent.Meta{
			Effort:        cfg.effort,
			BaseURL:       cfg.baseURL,
			Argv:          os.Args,
			ReadOnly:      mode.ReadOnly(),
			ContextBudget: cfg.budget,
			NoSandbox:     notice != "",
		})
	}
	defer func() { closeSession() }()

	// Say which guidance the session starts with, once, on the same channel as
	// the resume notices.
	notices = append(notices, agent.LoadInstructions(cwd).Notices()...)

	makeAgent := func(events agent.Events, ask tool.Asker) *agent.Agent {
		a := newAgent(cfg, agent.Config{
			Skills: skills,
			Mode:   mode,
			// A new agent starts from its own copy of the project guidance, so a
			// new session announces the same files again.
			Instructions: agent.LoadInstructions(cwd),
			Events:       withSession(events, session),
		}, ask)
		if replay != nil {
			a.Restore(replay.Messages, mode.ReadOnly(), replay.PromptTokens)
		}

		return a
	}

	// resumeTo hands the TUI another transcript: this process stops appending to
	// the one it had and adopts the chosen one, so the agent makeAgent builds
	// next continues that conversation.
	resumeTo := func(id string) (*agent.Replay, []string, error) {
		path, err := resolveSessionID(id)
		if err != nil {
			return nil, nil, err
		}
		s, next, closeNext, err := openResumedSession(path, agent.Info{Cwd: cwd, Model: cfg.model}, &cfg, mode)
		if err != nil {
			return nil, nil, fmt.Errorf("resume session %s: %w", path, err)
		}

		// The old transcript is closed only once the new one is open, so a
		// failed switch leaves the session this process was on intact.
		previous := closeSession
		session, closeSession, replay = s, closeNext, next
		previous()

		notices := resumeNotices(next)
		if next.ReadOnly && !mode.Available() {
			notices = append(notices, "read-only mode needs bwrap on PATH, which only Linux has; write and edit stay withheld")
		}

		return next, notices, nil
	}

	if !cfg.headless {
		var history []openai.Message
		var usage *openai.Usage
		if replay != nil {
			history, usage = replay.History, replay.Usage
		}
		err := tui.Run(tui.Options{
			NewAgent:        makeAgent,
			Model:           cfg.model,
			ReasoningEffort: cfg.effort,
			Skills:          skills,
			Mode:            mode,
			Notice:          notice,
			History:         history,
			Notices:         notices,
			Usage:           usage,
			// The running session is locked by this process, so offering it
			// would only fail.
			Sessions: func() ([]agent.SessionSummary, error) { return sessionSummaries(cwd, session.ID()) },
			Resume:   resumeTo,
		})
		if err != nil {
			return fail(stderr, 1, err.Error())
		}

		return 0
	}

	if notice != "" {
		_, _ = fmt.Fprintf(stderr, "tau: %s\n", notice)
	}
	for _, n := range notices {
		_, _ = fmt.Fprintf(stderr, "tau: %s\n", n)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sink, finish := headlessSink(stdout, stderr)
	// Headless has no prompt to draw a form in, so the ask tool is withheld.
	err := makeAgent(sink, nil).Run(ctx, cfg.prompt)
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

func fail(stderr io.Writer, code int, msg string) int {
	_, _ = fmt.Fprintf(stderr, "tau: %s\n", msg)

	return code
}
