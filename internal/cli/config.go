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

// errHelp reports that the command printed its help instead of running.
var errHelp = errors.New("help requested")

type config struct {
	prompt   string
	model    string
	baseURL  string
	effort   string
	debug    bool
	headless bool
	apiKey   string
	system   string
	budget   int
}

func newCommand(cfg *config, stderr io.Writer) *cli.Command {
	return &cli.Command{
		Name:      "tau",
		Usage:     "DeepSeek coding agent; requires DEEPSEEK_API_KEY",
		UsageText: "tau [flags]\n\n   DeepSeek coding agent; requires DEEPSEEK_API_KEY\n   with no -p, starts the interactive TUI",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "p", Destination: &cfg.prompt, Usage: "run headless with this prompt"},
			&cli.StringFlag{Name: "model", Destination: &cfg.model, Usage: "DeepSeek model (default deepseek-flash; overrides TAU_MODEL)"},
			&cli.StringFlag{Name: "base-url", Destination: &cfg.baseURL, Usage: "advanced: override the DeepSeek API base URL for chat, search and fetch (default https://api.deepseek.com; overrides TAU_BASE_URL)"},
			&cli.StringFlag{Name: "reasoning-effort", Destination: &cfg.effort, Usage: "thinking level: low, high or max (default high; overrides TAU_REASONING_EFFORT)"},
			&cli.IntFlag{Name: "context-budget", Destination: &cfg.budget, Usage: "context window in tokens; compaction triggers at three quarters of it (default 512000; overrides TAU_CONTEXT_BUDGET)"},
			&cli.BoolFlag{Name: "debug", Destination: &cfg.debug, Usage: "write a debug log under the state directory"},
		},
		Writer:    stderr,
		ErrWriter: stderr,
	}
}

func parseFlags(args []string, stderr io.Writer) (config, error) {
	var cfg config
	cmd := newCommand(&cfg, stderr)
	// Parsing only: Main runs the agent once the configuration is resolved.
	cmd.Action = func(context.Context, *cli.Command) error { return nil }
	err := cmd.Run(context.Background(), append([]string{"tau"}, args...))
	// Positional arguments are rejected even when they came with -h, which
	// would otherwise swallow them as a help topic.
	if cmd.Args().Len() > 0 {
		err := fmt.Errorf("unexpected argument %q", cmd.Args().First())
		fmt.Fprintf(stderr, "tau: %v\n", err)
		return cfg, err
	}
	if err != nil {
		return cfg, err
	}
	if cmd.Bool("help") {
		return cfg, errHelp
	}
	cfg.headless = cmd.IsSet("p")
	if cfg.headless && strings.TrimSpace(cfg.prompt) == "" {
		err := fmt.Errorf("-p needs a prompt; omit it to start the interactive TUI")
		fmt.Fprintf(stderr, "tau: %v\n", err)

		return cfg, err
	}

	return cfg, nil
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
