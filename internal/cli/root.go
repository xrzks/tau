// Package cli parses flags and wires the agent to either the TUI or the
// headless sink.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/provider/openai"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// defaultModel and defaultReasoningEffort are the only knobs not owned by the
// agent package.
const (
	defaultModel           = "deepseek-flash"
	defaultReasoningEffort = "high"
)

// Main runs tau and returns the process exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tau", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		prompt  string
		model   string
		baseURL string
		effort  string
		debug   bool
	)
	fs.StringVar(&prompt, "p", "", "run headless with this prompt")
	fs.StringVar(&model, "model", "", "model name (default deepseek-flash; overrides TAU_MODEL)")
	fs.StringVar(&baseURL, "base-url", "", "chat/completions base URL (default https://api.deepseek.com; overrides TAU_BASE_URL)")
	fs.StringVar(&effort, "reasoning-effort", "", "thinking level: low, high or max (default high; overrides TAU_REASONING_EFFORT)")
	fs.BoolVar(&debug, "debug", false, "write a debug log under the state directory")
	fs.Usage = func() {
		out := fs.Output()
		fmt.Fprintln(out, "usage: tau [flags]")
		fmt.Fprintln(out, "  with no -p, starts the interactive TUI")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		// flag already printed the error and the usage to stderr.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}
	if fs.NArg() > 0 {
		return fail(stderr, 2, fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
	}

	if model == "" {
		model = envOr("TAU_MODEL", defaultModel)
	}
	if baseURL == "" {
		baseURL = os.Getenv("TAU_BASE_URL")
	}
	if effort == "" {
		effort = envOr("TAU_REASONING_EFFORT", defaultReasoningEffort)
	}
	if !validReasoningEffort(effort) {
		return fail(stderr, 2, fmt.Sprintf("reasoning effort must be low, high or max, got %q", effort))
	}

	apiKey := os.Getenv("DEEPSEEK_API_KEY")
	if apiKey == "" {
		return fail(stderr, 2, "DEEPSEEK_API_KEY is not set")
	}

	var system string
	if path := os.Getenv("TAU_SYSTEM_PROMPT_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return fail(stderr, 2, "system prompt: "+err.Error())
		}
		system = string(data)
	}

	skills := agent.LoadSkills(agent.SkillsDir())

	headless := promptGiven(fs)

	logger, logFile := openLog(debug)
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	session, closeSession := openSession()
	defer closeSession()

	newAgent := func(events agent.Events) *agent.Agent {
		provider := openai.New(openai.Config{
			APIKey:  apiKey,
			BaseURL: baseURL,
			Log:     logger,
		})

		return agent.New(agent.Config{
			Provider:        provider,
			Tools:           tool.Default(tool.Config{APIKey: apiKey, BaseURL: baseURL}),
			Model:           model,
			System:          system,
			Skills:          skills,
			ReasoningEffort: effort,
			Events:          events,
			Log:             logger,
			Session:         session,
		})
	}

	if !headless {
		err := tui.Run(tui.Options{NewAgent: newAgent, Model: model, ReasoningEffort: effort, Skills: skills})
		if err != nil {
			fmt.Fprintf(stderr, "tau: %v\n", err)
			return 1
		}

		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sink, finish := headlessSink(stdout, stderr)
	err := newAgent(sink).Run(ctx, prompt)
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

// promptGiven reports whether -p appeared on the command line. Presence, not a
// non-empty value, selects headless mode: `-p ""` is an explicit empty prompt
// and must not silently start the TUI.
func promptGiven(fs *flag.FlagSet) bool {
	given := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "p" {
			given = true
		}
	})

	return given
}

// headlessSink returns the event sink for headless runs plus a finish function
// that terminates the answer with a newline so it does not run into the shell
// prompt. An empty answer prints nothing. The finish function returns the first
// output write or flush error.
func headlessSink(stdout, stderr io.Writer) (agent.Events, func() error) {
	out := bufio.NewWriter(stdout)
	wrote, newline := false, true
	var outputErr error
	write := func(text string) {
		if outputErr != nil {
			return
		}
		_, outputErr = out.WriteString(text)
		if outputErr == nil {
			outputErr = out.Flush()
		}
	}

	sink := func(e agent.Event) {
		switch e.Kind {
		case agent.EventTextDelta:
			write(e.Text)

			if e.Text != "" {
				wrote, newline = true, strings.HasSuffix(e.Text, "\n")
			}
		case agent.EventCallStart:
			if e.Call != nil {
				fmt.Fprintf(stderr, "[tool] %s %s\n", e.Call.Name, tool.Summary(e.Call.Name, e.Call.Args))
			}
		case agent.EventCallEnd:
			if e.IsError {
				// The trailing exit-code note is redundant with the error
				// prefix, so it is left out of the display.
				msg := strings.TrimSpace(tool.TrimExitNote(e.Text))
				if msg == "" {
					fmt.Fprintln(stderr, "[tool] error")
				} else {
					fmt.Fprintf(stderr, "[tool] error: %s\n", msg)
				}
			} else {
				fmt.Fprintf(stderr, "[tool] done (%d bytes)\n", len(e.Text))
			}
		case agent.EventError:
			if e.Err != nil {
				fmt.Fprintf(stderr, "tau: %s\n", agent.ErrorText(e.Err))
			}
		}
	}

	finish := func() error {
		if wrote && !newline {
			write("\n")
		}
		return outputErr
	}

	return sink, finish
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

func openLog(enabled bool) (*log.Logger, *os.File) {
	if !enabled {
		return nil, nil
	}
	dir := logDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil
	}
	path := filepath.Join(dir, time.Now().Format("20060102T150405.000")+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil
	}

	return log.New(f, "", log.LstdFlags), f
}

// logDir returns the directory holding debug logs.
func logDir() string {
	return filepath.Join(stateDir(), "logs")
}

// sessionDir returns the directory holding session transcripts.
func sessionDir() string {
	return filepath.Join(stateDir(), "sessions")
}

// openSession starts the JSONL transcript for this process. It mirrors openLog:
// a failure to create the file is not fatal, and the run continues without a
// transcript. The close function is always safe to call.
func openSession() (*agent.Session, func()) {
	noop := func() {}
	dir := sessionDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, noop
	}
	// The timestamp orders sessions; the pid keeps two processes started in
	// the same instant out of one file.
	name := fmt.Sprintf("%s-%d.jsonl", time.Now().Format("20060102T150405.000"), os.Getpid())
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, noop
	}

	return agent.NewSession(f), func() { _ = f.Close() }
}

// stateDir returns tau's state directory, honouring XDG_STATE_HOME.
func stateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "tau")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}

	return filepath.Join(home, ".local", "state", "tau")
}

func fail(stderr io.Writer, code int, msg string) int {
	fmt.Fprintf(stderr, "tau: %s\n", msg)

	return code
}
