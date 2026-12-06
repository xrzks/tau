package cli

import (
	"fmt"
	"os"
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
	// draft is text left in the prompt, unsent, as it comes up.
	draft string
	// noTools withholds every tool, so the model answers from the message
	// alone; the launch directory stays read-only.
	noTools bool
	// web offers only the search and fetch tools; the launch directory stays
	// read-only.
	web bool
	// math rewrites the LaTeX in a piped answer as Unicode.
	math bool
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
		return fmt.Errorf("reasoning effort must be low, high or max, got %q (see tau --help)", cfg.effort)
	}
	if cfg.continueSession && cfg.resumeSession {
		return fmt.Errorf("--continue continues the newest session and --resume picks one: pass one of them (see tau --help)")
	}

	if cfg.noTools && cfg.web {
		return fmt.Errorf("--no-tools offers no tools and --web the web ones: pass one of them (see tau --help)")
	}

	if cfg.draft != "" && cfg.question != "" {
		return fmt.Errorf("--draft fills the prompt and a question is sent: pass one of them (see tau --help)")
	}

	cfg.apiKey = os.Getenv("DEEPSEEK_API_KEY")
	if cfg.apiKey == "" {
		return fmt.Errorf("DEEPSEEK_API_KEY is not set")
	}

	if path := os.Getenv("TAU_SYSTEM_PROMPT_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to load system prompt: %w", err)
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
