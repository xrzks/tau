package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/xrzks/tau/internal/agent"
)

// defaultModel and defaultReasoningEffort are the only knobs not owned by the
// agent package. Quick questions want a quick answer, so thinking starts low and
// ctrl+t or -e raises it.
const (
	defaultModel           = "deepseek-flash"
	defaultReasoningEffort = "low"
)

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
	// readOnly withholds the editing tools.
	readOnly bool
	// review is when staged changes are put to the user: after the turn or as
	// each is made.
	review string
	// yes applies staged changes without asking.
	yes bool
}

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
			"   tau can read the current directory and write only to its scratch directory.\n" +
			"   Edits to the current directory, or to files named with @path, are staged\n" +
			"   and applied only once you approve them.\n" +
			"   sandbox flags, before any other flag: --no-cwd, --no-sandbox, --dry-run",
		Flags: []cli.Flag{
			&cli.BoolFlag{Name: "continue", Aliases: []string{"c"}, Destination: &cfg.continueSession, Usage: "continue the newest session in this directory"},
			&cli.StringFlag{Name: "reasoning-effort", Aliases: []string{"e"}, Destination: &cfg.effort, Usage: "thinking level: low, high or max (default low; overrides TAU_REASONING_EFFORT)"},
			&cli.BoolFlag{Name: "read-only", Aliases: []string{"ro"}, Destination: &cfg.readOnly, Usage: "answer only: withhold the editing tools (implied by --no-cwd)"},
			&cli.StringFlag{Name: "review", Destination: &cfg.review, Usage: "when to review staged edits: end (after the turn, default) or each (as each is made)"},
			&cli.BoolFlag{Name: "yes", Aliases: []string{"y"}, Destination: &cfg.yes, Usage: "apply staged edits without review; piped, without it, they are printed as a patch"},
			&cli.StringFlag{Name: "model", Destination: &cfg.model, Usage: "DeepSeek model (default deepseek-flash; overrides TAU_MODEL)"},
			&cli.StringFlag{Name: "base-url", Destination: &cfg.baseURL, Usage: "advanced: override the DeepSeek API base URL for chat, search and fetch (default https://api.deepseek.com; overrides TAU_BASE_URL)"},
		},
		Writer:    stderr,
		ErrWriter: stderr,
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
	if cfg.review == "" {
		cfg.review = agent.ReviewEnd
	}
	if cfg.review != agent.ReviewEnd && cfg.review != agent.ReviewEach {
		return fmt.Errorf("review must be end or each, got %q", cfg.review)
	}
	if !validReasoningEffort(cfg.effort) {
		return fmt.Errorf("reasoning effort must be low, high or max, got %q", cfg.effort)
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
