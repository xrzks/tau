package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/xrzks/tau/internal/agent"
)

// defaultModel and defaultReasoningEffort are the only knobs not owned by the
// agent package.
const (
	defaultModel           = "deepseek-flash"
	defaultReasoningEffort = "high"
)

type config struct {
	prompt string
	model  string
	// compactModel writes compaction summaries; empty means model.
	compactModel string
	baseURL      string
	effort       string
	headless     bool
	apiKey       string
	system       string
	budget       int
	// continueSession and resume select a transcript to adopt before the run.
	continueSession bool
	resume          string
}

// newCommand builds the tau command. runner executes the resolved
// configuration and returns the process exit code.
func newCommand(cfg *config, stderr io.Writer, runner func(config) int) *cli.Command {
	return &cli.Command{
		Name:  "tau",
		Usage: "DeepSeek coding agent; requires DEEPSEEK_API_KEY",
		UsageText: "tau [flags]\n\n   DeepSeek coding agent; requires DEEPSEEK_API_KEY\n   with no -p, starts the interactive TUI\n" +
			"   sandbox flags, before any other flag: --tmp [DIR], --no-sandbox, --dry-run",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "p", Destination: &cfg.prompt, Usage: "run headless with this prompt"},
			&cli.StringFlag{Name: "model", Destination: &cfg.model, Usage: "DeepSeek model (default deepseek-flash; overrides TAU_MODEL)"},
			&cli.StringFlag{Name: "compact-model", Destination: &cfg.compactModel, Usage: "DeepSeek model that writes compaction summaries (default the -model; overrides TAU_COMPACT_MODEL)"},
			&cli.StringFlag{Name: "base-url", Destination: &cfg.baseURL, Usage: "advanced: override the DeepSeek API base URL for chat, search and fetch (default https://api.deepseek.com; overrides TAU_BASE_URL)"},
			&cli.StringFlag{Name: "reasoning-effort", Destination: &cfg.effort, Usage: "thinking level: low, high or max (default high; overrides TAU_REASONING_EFFORT)"},
			&cli.IntFlag{Name: "context-budget", Destination: &cfg.budget, Usage: "context window in tokens; compaction triggers at three quarters of it (default 512000; overrides TAU_CONTEXT_BUDGET)"},
			&cli.BoolFlag{Name: "continue", Destination: &cfg.continueSession, Usage: "resume the newest session in this directory"},
			&cli.StringFlag{Name: "resume", Destination: &cfg.resume, Usage: "resume the session with this id (the transcript file stem)"},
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
			_, _ = fmt.Fprintf(stderr, "tau: %v\n", err)

			return cli.Exit("", 2)
		},
		ArgValidator: func(_ context.Context, cmd *cli.Command) error {
			if args := cmd.Args(); args.Len() > 0 {
				return fmt.Errorf("unexpected argument %q", args.First())
			}

			return nil
		},
		Action: func(_ context.Context, cmd *cli.Command) error {
			cfg.headless = cmd.IsSet("p")
			if cfg.headless && strings.TrimSpace(cfg.prompt) == "" {
				return errors.New("-p needs a prompt; omit it to start the interactive TUI")
			}
			if cfg.continueSession && strings.TrimSpace(cfg.resume) != "" {
				return errors.New("--continue and --resume cannot be used together")
			}
			if cmd.IsSet("resume") && strings.TrimSpace(cfg.resume) == "" {
				return errors.New("--resume needs a session id")
			}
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
	if cfg.compactModel == "" {
		cfg.compactModel = os.Getenv("TAU_COMPACT_MODEL")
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

	if cfg.budget == 0 {
		budget, err := envInt("TAU_CONTEXT_BUDGET", agent.DefaultContextBudget)
		if err != nil {
			return err
		}
		cfg.budget = budget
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

// envInt reads a positive integer knob from the environment.
func envInt(key string, fallback int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive number, got %q", key, v)
	}

	return n, nil
}

func validReasoningEffort(s string) bool {
	switch s {
	case "low", "high", "max":
		return true
	}

	return false
}
