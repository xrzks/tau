package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/urfave/cli/v3"
)

// defaultModel and defaultReasoningEffort are the only knobs not owned by the
// agent package. Quick questions want a quick answer, so thinking starts low and
// ctrl+t or -e raises it.
const (
	defaultModel           = "deepseek-flash"
	defaultReasoningEffort = "low"
)

// contextWindow is the context window, in tokens, the meter at the end of the
// prompt measures against: DeepSeek gives its current models, deepseek-flash
// and deepseek-v4-pro, a million tokens
// (https://api-docs.deepseek.com/quick_start/pricing/).
const contextWindow = 1_000_000

type config struct {
	// question is the words after the flags: the first thing to ask.
	question string
	model    string
	baseURL  string
	effort   string
	apiKey   string
	system   string
	// continueSession adopts the newest transcript recorded in this directory.
	continueSession bool
	// resumeSession opens the /resume picker as the prompt comes up.
	resumeSession bool
	// readOnly keeps the launch directory read-only and withholds the editing
	// tools.
	readOnly bool
}

// ReadOnly reports whether args, tau's own arguments, ask for a read-only
// session. The launcher asks before it applies the profile, so it parses the
// flags exactly as tau will; arguments tau would refuse ask for nothing.
func ReadOnly(args []string) bool {
	var cfg config
	cmd := newCommand("", &cfg, io.Discard, nil)
	readOnly := false
	cmd.Action = func(context.Context, *cli.Command) error {
		readOnly = cfg.readOnly
		return nil
	}
	cmd.OnUsageError = func(_ context.Context, _ *cli.Command, err error, _ bool) error { return err }
	_ = cmd.Run(context.Background(), append([]string{"tau"}, args...))

	return readOnly
}

// questionStart is the number of positional arguments after which flag parsing
// stops: the first word of the question ends the options.
var questionStart = 1

// newCommand builds the tau command. version is reported by --version, and
// runner executes the resolved configuration and returns the process exit code.
func newCommand(version string, cfg *config, stderr io.Writer, runner func(config) int) *cli.Command {
	return &cli.Command{
		Name:    "tau",
		Usage:   "ask DeepSeek a quick question from the terminal; requires DEEPSEEK_API_KEY",
		Version: version,
		UsageText: "tau [flags] [question...]\n\n" +
			"   Ask DeepSeek a quick question from the terminal; requires DEEPSEEK_API_KEY.\n" +
			"   With a terminal, opens a prompt (sending the question first, if given)\n" +
			"   and stays open for follow-ups. With piped input or output, answers once:\n" +
			"   stdin is attached to the question and the answer goes to stdout.\n\n" +
			"   tau reads and writes the current directory, except its .git and .env\n" +
			"   files, and its own scratch directory. After each turn you keep or revert\n" +
			"   each file it changed (/changes).\n" +
			"   flags come before the question; -- ends them for one that starts with -\n" +
			"   sandbox flags, before any other flag: --no-cwd, --no-sandbox, --dry-run",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "continue", Aliases: []string{"c"}, Destination: &cfg.continueSession, Usage: "continue the newest session in this directory"},
			&cli.BoolFlag{Name: "resume", Aliases: []string{"r"}, Destination: &cfg.resumeSession, Usage: "pick a session in this directory to continue"},
			&cli.StringFlag{Name: "reasoning-effort", Aliases: []string{"e"}, Destination: &cfg.effort, Usage: "thinking level: low, high or max (default low; overrides TAU_REASONING_EFFORT)"},
			&cli.BoolFlag{Name: "read-only", Aliases: []string{"ro"}, Destination: &cfg.readOnly, Usage: "answer only: the current directory stays read-only (implied by --no-cwd)"},
			&cli.StringFlag{Name: "model", Destination: &cfg.model, Usage: "DeepSeek model (default deepseek-flash; overrides TAU_MODEL)"},
			&cli.StringFlag{Name: "base-url", Destination: &cfg.baseURL, Usage: "advanced: override the DeepSeek API base URL for chat, search and fetch (default https://api.deepseek.com; overrides TAU_BASE_URL)"},
		},
		// Flags come before the question: a question is free text, and its
		// words, such as the -c in "what does grep -c do", are not options.
		StopOnNthArg: &questionStart,
		Writer:       stderr,
		ErrWriter:    stderr,
		// The exit code belongs to Main, so the command must not print and
		// exit on its own.
		ExitErrHandler: func(context.Context, *cli.Command, error) {},
		// One diagnostic, like every other usage error tau reports: urfave's
		// own banner is followed by the full help and then by Main's copy of
		// the same error, and the help is a flag away.
		OnUsageError: func(_ context.Context, _ *cli.Command, err error, _ bool) error {
			_, _ = fmt.Fprintf(stderr, "tau: %v (see tau --help)\n", err)

			return cli.Exit("", 2)
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			cfg.question = strings.TrimSpace(strings.Join(cmd.Args().Slice(), " "))
			if err := cfg.resolve(); err != nil {
				return err
			}
			if code := runner(*cfg); code != 0 {
				return cli.Exit("", code)
			}

			return nil
		},
	}
}

func (cfg *config) resolve() error {
	if cfg.model == "" {
		cfg.model = envOr("TAU_MODEL", defaultModel)
	}
	if cfg.baseURL == "" {
		cfg.baseURL = os.Getenv("TAU_BASE_URL")
	}
	if cfg.effort == "" {
		cfg.effort = envOr("TAU_REASONING_EFFORT", defaultReasoningEffort)
	}
	if !validReasoningEffort(cfg.effort) {
		return fmt.Errorf("reasoning effort must be low, high or max, got %q", cfg.effort)
	}
	if cfg.continueSession && cfg.resumeSession {
		return fmt.Errorf("-c continues the newest session and -r picks one: pass one of them")
	}

	cfg.apiKey = os.Getenv("DEEPSEEK_API_KEY")
	if cfg.apiKey == "" {
		return fmt.Errorf("DEEPSEEK_API_KEY is not set")
	}

	if path := os.Getenv("TAU_SYSTEM_PROMPT_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("system prompt: %w", err)
		}
		cfg.system = string(data)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}

	return fallback
}

func validReasoningEffort(s string) bool {
	switch s {
	case "low", "high", "max":
		return true
	}

	return false
}
