package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xrzks/tau/internal/agent"
)

// parseFlags runs the command with a runner that records the resolved
// configuration instead of starting an agent.
func parseFlags(args []string, stderr io.Writer) (config, error) {
	var parsed config
	cmd := newCommand(&parsed, stderr, func(cfg config) int {
		parsed = cfg

		return 0
	})
	err := cmd.Run(context.Background(), append([]string{"tau"}, args...))

	return parsed, err
}

func TestConfigResolution(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		model   string
		baseURL string
		effort  string
		budget  string
		want    config
	}{
		{
			name: "defaults",
			want: config{model: defaultModel, effort: defaultReasoningEffort},
		},
		{
			name:  "environment",
			model: "env-model", baseURL: "https://env.example.com", effort: "low",
			want: config{model: "env-model", baseURL: "https://env.example.com", effort: "low"},
		},
		{
			name:   "context budget from environment",
			budget: "64000",
			want:   config{model: defaultModel, effort: defaultReasoningEffort, budget: 64000},
		},
		{
			name:   "context budget flag overrides environment",
			args:   []string{"--context-budget", "32000"},
			budget: "64000",
			want:   config{model: defaultModel, effort: defaultReasoningEffort, budget: 32000},
		},
		{
			name:  "flags override environment",
			args:  []string{"-p", "hello", "--model", "flag-model", "--base-url", "https://flag.example.com", "--reasoning-effort", "max"},
			model: "env-model", baseURL: "https://env.example.com", effort: "invalid",
			want: config{prompt: "hello", headless: true, model: "flag-model", baseURL: "https://flag.example.com", effort: "max"},
		},
		{
			name:  "empty flags fall back to environment",
			args:  []string{"--model=", "--base-url=", "--reasoning-effort="},
			model: "env-model", baseURL: "https://env.example.com", effort: "low",
			want: config{model: "env-model", baseURL: "https://env.example.com", effort: "low"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TAU_MODEL", tc.model)
			t.Setenv("TAU_COMPACT_MODEL", "")
			t.Setenv("TAU_BASE_URL", tc.baseURL)
			t.Setenv("TAU_REASONING_EFFORT", tc.effort)
			t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
			t.Setenv("TAU_CONTEXT_BUDGET", tc.budget)
			t.Setenv("DEEPSEEK_API_KEY", "test-key")

			var stderr bytes.Buffer
			cfg, err := parseFlags(tc.args, &stderr)
			if err != nil {
				t.Fatalf("parseFlags: %v; stderr = %q", err, stderr.String())
			}
			want := tc.want
			want.apiKey = "test-key"
			if want.budget == 0 {
				want.budget = agent.DefaultContextBudget
			}
			if cfg != want {
				t.Fatalf("config = %+v, want %+v", cfg, want)
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %q", stderr.String())
			}
		})
	}
}

// A prompt flag with no text would put a system-only request on the wire.
func TestEmptyPromptRejected(t *testing.T) {
	for _, prompt := range []string{"", "  \n"} {
		var stderr bytes.Buffer
		_, err := parseFlags([]string{"-p", prompt}, &stderr)
		if err == nil || !strings.Contains(err.Error(), "needs a prompt") {
			t.Fatalf("parseFlags(-p %q) = %v, want a rejection", prompt, err)
		}
	}
}

// A budget that is not a positive number is a typo, not a request for the
// default.
func TestContextBudgetRejectsNonNumbers(t *testing.T) {
	t.Setenv("TAU_CONTEXT_BUDGET", "lots")
	t.Setenv("TAU_REASONING_EFFORT", "high")
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
	t.Setenv("DEEPSEEK_API_KEY", "test-key")

	var cfg config
	if err := cfg.resolve(); err == nil || !strings.Contains(err.Error(), "TAU_CONTEXT_BUDGET") {
		t.Fatalf("resolve = %v, want a TAU_CONTEXT_BUDGET error", err)
	}
}

func TestConfigSystemPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "system.txt")
	const system = "Custom system prompt.\n"
	if err := os.WriteFile(path, []byte(system), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", path)
	t.Setenv("TAU_REASONING_EFFORT", "high")
	t.Setenv("DEEPSEEK_API_KEY", "test-key")

	var cfg config
	if err := cfg.resolve(); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if cfg.system != system {
		t.Fatalf("system = %q, want %q", cfg.system, system)
	}
}

func TestMainConfigErrorsDoNotCreateState(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		apiKey string
		want   string
	}{
		{name: "invalid effort", args: []string{"--reasoning-effort", "huge"}, want: `reasoning effort must be low, high or max, got "huge"`},
		{name: "missing key", want: "DEEPSEEK_API_KEY is not set"},
		{name: "missing system prompt", apiKey: "test-key", want: "system prompt: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			t.Setenv("XDG_STATE_HOME", state)
			t.Setenv("TAU_SYSTEM_PROMPT_FILE", filepath.Join(t.TempDir(), "missing"))
			t.Setenv("TAU_REASONING_EFFORT", "high")
			t.Setenv("DEEPSEEK_API_KEY", tc.apiKey)

			var stdout, stderr bytes.Buffer
			args := append([]string{"-p", "hi"}, tc.args...)
			if code := Main(args, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stderr = %q", code, stderr.String())
			}
			if !strings.HasPrefix(stderr.String(), "tau: "+tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.want)
			}
			if stdout.Len() != 0 {
				t.Fatalf("unexpected stdout: %q", stdout.String())
			}
			entries, err := os.ReadDir(state)
			if err != nil || len(entries) != 0 {
				t.Fatalf("state entries = %v, err = %v; want no files", entries, err)
			}
		})
	}
}

func TestCompactModelFlagOverridesEnvironment(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "test-key")
	t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
	t.Setenv("TAU_COMPACT_MODEL", "env-cheap")

	for args, want := range map[string]string{"": "env-cheap", "--compact-model=flag-cheap": "flag-cheap"} {
		var stderr bytes.Buffer
		var argv []string
		if args != "" {
			argv = []string{args}
		}
		cfg, err := parseFlags(argv, &stderr)
		if err != nil {
			t.Fatalf("parseFlags(%q): %v", args, err)
		}
		if cfg.compactModel != want {
			t.Fatalf("parseFlags(%q) compact model = %q, want %q", args, cfg.compactModel, want)
		}
	}
}
