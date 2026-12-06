package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
)

// parseFlags runs the command with a runner that records the resolved
// configuration instead of starting an agent.
func parseFlags(args []string, stderr io.Writer) (config, error) {
	var parsed config
	cmd := newCommand("test", &parsed)
	cmd.Writer, cmd.ErrWriter = stderr, stderr
	cmd.Action = func(_ context.Context, cmd *cli.Command) error {
		parsed.question = strings.TrimSpace(strings.Join(cmd.Args().Slice(), " "))

		return parsed.resolve()
	}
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
			name:  "flags override environment",
			args:  []string{"--model", "flag-model", "--base-url", "https://flag.example.com", "--reasoning-effort", "max"},
			model: "env-model", baseURL: "https://env.example.com", effort: "invalid",
			want: config{model: "flag-model", baseURL: "https://flag.example.com", effort: "max"},
		},
		{
			name: "short flags and a question",
			args: []string{"-c", "-e", "high", "what", "is", "a", "monad?"},
			want: config{question: "what is a monad?", continueSession: true, model: defaultModel, effort: "high"},
		},
		{
			name: "dash-words in a question stay in it",
			args: []string{"what", "does", "grep", "-c", "do", "-e", "--help"},
			want: config{question: "what does grep -c do -e --help", model: defaultModel, effort: defaultReasoningEffort},
		},
		{
			name: "a question after -- may start with a dash",
			args: []string{"-ro", "--", "-x", "means?"},
			want: config{question: "-x means?", model: defaultModel, effort: defaultReasoningEffort, readOnly: true},
		},
		{
			name: "editing flags",
			args: []string{"-ro"},
			want: config{model: defaultModel, effort: defaultReasoningEffort, readOnly: true},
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
			t.Setenv("TAU_BASE_URL", tc.baseURL)
			t.Setenv("TAU_REASONING_EFFORT", tc.effort)
			t.Setenv("TAU_SYSTEM_PROMPT_FILE", "")
			t.Setenv("DEEPSEEK_API_KEY", "test-key")

			var stderr bytes.Buffer
			cfg, err := parseFlags(tc.args, &stderr)
			if err != nil {
				t.Fatalf("parseFlags: %v; stderr = %q", err, stderr.String())
			}
			want := tc.want
			want.apiKey = "test-key"
			if cfg != want {
				t.Fatalf("config = %+v, want %+v", cfg, want)
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %q", stderr.String())
			}
		})
	}
}

func TestReadOnlyParsesLikeTau(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"-ro"}, true},
		{[]string{"-e", "high", "--read-only", "hi"}, true},
		{[]string{"--no-tools", "hi"}, true},
		{[]string{"--web", "hi"}, true},
		// The question ends the options, so a dash-word in it is text.
		{[]string{"explain", "-ro"}, false},
		{[]string{"--", "explain", "-ro"}, false},
		{[]string{"--bogus", "-ro"}, false},
	} {
		if got := ReadOnly(tc.args); got != tc.want {
			t.Errorf("ReadOnly(%q) = %v, want %v", tc.args, got, tc.want)
		}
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
		{name: "missing system prompt", apiKey: "test-key", want: "failed to load system prompt: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			t.Setenv("XDG_STATE_HOME", state)
			t.Setenv("TAU_SYSTEM_PROMPT_FILE", filepath.Join(t.TempDir(), "missing"))
			t.Setenv("TAU_REASONING_EFFORT", "high")
			t.Setenv("DEEPSEEK_API_KEY", tc.apiKey)

			var stdout, stderr bytes.Buffer
			args := append(tc.args, "hi")
			if code := runMain(context.Background(), args, strings.NewReader(""), &stdout, &stderr); code != 1 {
				t.Fatalf("exit = %d, want 1; stderr = %q", code, stderr.String())
			}
			if !strings.HasPrefix(stderr.String(), "error: "+tc.want) {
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
