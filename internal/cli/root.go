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
	"syscall"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/provider/openai"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// Main runs tau and returns the process exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if err != nil {
		// parseFlags already printed the diagnostic or help to stderr.
		if errors.Is(err, errHelp) {
			return 0
		}
		return 2
	}
	if err := cfg.resolve(); err != nil {
		return fail(stderr, 2, err.Error())
	}
	return run(cfg, stdout, stderr)
}

func newAgent(cfg config, opts agent.Config, ask tool.Asker) *agent.Agent {
	opts.Provider = openai.New(openai.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Log:     opts.Log,
	})
	opts.Tools = tool.Default(tool.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Mode:    opts.Mode,
		Ask:     ask,
	})
	opts.Model = cfg.model
	opts.System = cfg.system
	opts.ReasoningEffort = cfg.effort
	opts.ContextBudget = cfg.budget
	return agent.New(opts)
}

func run(cfg config, stdout, stderr io.Writer) int {
	skills := agent.LoadSkills(agent.SkillsDir())

	// Read-only mode is a session property that /ro flips, so one value is
	// shared by the tool set and the TUI. Without bwrap there is no sandbox to
	// enforce it: the mode stays nil and /ro refuses.
	var mode *tool.Mode
	if tool.SandboxAvailable() {
		mode = &tool.Mode{}
	}

	logger, logFile := openLog(cfg.debug)
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	cwd, _ := os.Getwd()
	session, closeSession := openSession(agent.Info{Cwd: cwd, Model: cfg.model}, agent.Meta{
		Effort:   cfg.effort,
		BaseURL:  cfg.baseURL,
		Argv:     os.Args,
		ReadOnly: mode.ReadOnly(),
	})
	defer closeSession()

	makeAgent := func(events agent.Events, ask tool.Asker) *agent.Agent {
		return newAgent(cfg, agent.Config{
			Skills:  skills,
			Mode:    mode,
			Events:  events,
			Log:     logger,
			Session: session,
		}, ask)
	}

	if !cfg.headless {
		err := tui.Run(tui.Options{
			NewAgent:        makeAgent,
			Model:           cfg.model,
			ReasoningEffort: cfg.effort,
			Skills:          skills,
			Mode:            mode,
		})
		if err != nil {
			return fail(stderr, 1, err.Error())
		}

		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sink, finish := headlessSink(stdout, stderr, logger)
	// Headless has no prompt to draw a form in, so the ask tool is withheld.
	err := makeAgent(sink, nil).Run(ctx, cfg.prompt)
	outputErr := finish()
	if outputErr != nil {
		fmt.Fprintf(stderr, "tau: output: %v\n", outputErr)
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
	fmt.Fprintf(stderr, "tau: %s\n", msg)

	return code
}
