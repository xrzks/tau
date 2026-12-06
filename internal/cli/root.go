// Package cli parses flags and wires the agent to either the inline prompt or a
// one-shot answer on stdout.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/urfave/cli/v3"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/catalog"
	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/sandbox"
	"github.com/xrzks/tau/internal/text"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// ReadOnly reports whether args, tau's own arguments, ask for a read-only
// session. The launcher asks before it applies the profile, so it parses the
// flags exactly as tau will; arguments tau would refuse ask for nothing.
func ReadOnly(args []string) bool {
	var cfg config
	cmd := newCommand("", &cfg)
	cmd.Writer, cmd.ErrWriter = io.Discard, io.Discard
	readOnly := false
	cmd.Action = func(context.Context, *cli.Command) error {
		readOnly = cfg.readOnly || cfg.noTools || cfg.web
		return nil
	}
	cmd.OnUsageError = func(_ context.Context, _ *cli.Command, err error, _ bool) error { return err }
	_ = cmd.Run(context.Background(), append([]string{"tau"}, args...))

	return readOnly
}

// questionStart is the number of positional arguments after which flag parsing
// stops: the first word of the question ends the options.
var questionStart = 1

// New builds the tau command. version is reported by --version. The question
// is read from the command's Reader when it is piped, the answer goes to its
// Writer, and notices and progress to its ErrWriter.
func New(version string) *cli.Command {
	var cfg config
	cmd := newCommand(version, &cfg)
	cmd.Action = func(ctx context.Context, cmd *cli.Command) error {
		cfg.question = strings.TrimSpace(strings.Join(cmd.Args().Slice(), " "))
		if err := cfg.resolve(); err != nil {
			return err
		}
		r := cmd.Root()

		return run(ctx, cfg, r.Reader, r.Writer, r.ErrWriter)
	}

	return cmd
}

// newCommand builds the tau command without its action, which New and ReadOnly
// supply. Parsed flags land in cfg.
func newCommand(version string, cfg *config) *cli.Command {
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
			&cli.BoolFlag{Name: "resume", Destination: &cfg.resumeSession, Usage: "pick a session in this directory to continue"},
			&cli.StringFlag{Name: "reasoning-effort", Aliases: []string{"e"}, Destination: &cfg.effort, Usage: "thinking level: low, high or max (default low; overrides TAU_REASONING_EFFORT)"},
			&cli.BoolFlag{Name: "read-only", Aliases: []string{"ro"}, Destination: &cfg.readOnly, Usage: "answer only: the current directory stays read-only (implied by --no-cwd)"},
			&cli.BoolFlag{Name: "no-tools", Destination: &cfg.noTools, Usage: "answer from the question alone: no tools, and the current directory stays read-only"},
			&cli.BoolFlag{Name: "web", Destination: &cfg.web, Usage: "answer from the web: only the search and fetch tools, and the current directory stays read-only"},
			&cli.BoolFlag{Name: "math", Destination: &cfg.math, Usage: "write the LaTeX in a piped answer as Unicode text, for programs that render its Markdown"},
			&cli.StringFlag{Name: "draft", Aliases: []string{"d"}, Destination: &cfg.draft, Usage: "open the prompt with this text in it, unsent (needs a terminal)"},
			&cli.StringFlag{Name: "model", Destination: &cfg.model, Usage: "DeepSeek model (default deepseek-flash; overrides TAU_MODEL)"},
			&cli.StringFlag{Name: "base-url", Destination: &cfg.baseURL, Usage: "advanced: override the DeepSeek API base URL for chat, search and fetch (default https://api.deepseek.com; overrides TAU_BASE_URL)"},
		},
		// Flags come before the question: a question is free text, and its
		// words, such as the -c in "what does grep -c do", are not options.
		StopOnNthArg: &questionStart,
		// Return usage errors instead of printing them with the full help; main
		// prints the returned error, so this keeps it to a single line.
		OnUsageError: func(_ context.Context, _ *cli.Command, err error, _ bool) error {
			return fmt.Errorf("%w (see tau --help)", err)
		},
	}
}

// maxInputBytes bounds what piped input attaches to a question.
const maxInputBytes = 1 << 20

func newAgent(cfg config, opts agent.Config, ask tool.Asker) *agent.Agent {
	root := ""
	if opts.Editable {
		root = opts.Cwd
	}
	opts.Provider = openai.New(openai.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
	})
	tc := tool.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Scratch: opts.Scratch,
		Root:    root,
		Ask:     ask,
	}
	switch {
	case cfg.web:
		opts.Tools = tool.Web(tc)
		opts.WebOnly = true
	case !cfg.noTools:
		opts.Tools = tool.Default(tc)
	}
	opts.Model = cfg.model
	opts.System = cfg.system
	opts.ReasoningEffort = cfg.effort

	return agent.New(opts)
}

// run answers cfg's question, at a prompt when stdin and stdout are terminals
// and once otherwise. Cancelling ctx stops the run in flight, waits for it to
// wind down, and returns.
func run(ctx context.Context, cfg config, stdin io.Reader, stdout, stderr io.Writer) error {
	// A prompt needs a terminal to type in and one to draw on; anything else
	// gets one answer.
	interactive := isTerminal(stdin) && isTerminal(stdout)
	question := cfg.question
	if !isTerminal(stdin) {
		input, err := readInput(stdin)
		if err != nil {
			return fmt.Errorf("failed to read stdin: %w", err)
		}
		question = withInput(question, input)
	}
	if cfg.draft != "" && !interactive {
		return errors.New("--draft fills the prompt, which needs a terminal (see tau --help)")
	}
	if !interactive && question == "" {
		return errors.New("no question: pass one as arguments or pipe it on stdin (see tau --help)")
	}

	// Leaving the boundary is per invocation, so each one says so once.
	notice := sandbox.Notice()
	var notices []string
	if notice != "" {
		notices = append(notices, notice)
	}

	cwd, hidden := launchDir()

	if cfg.resumeSession && !interactive {
		return errors.New("--resume picks a session at the prompt, which needs a terminal: use -c to continue the newest (see tau --help)")
	}

	var (
		session *agent.Session
		history []openai.Message
	)
	if cfg.continueSession {
		path, err := latestSession(cwd)
		if err != nil {
			return err
		}
		session, history, err = agent.OpenSession(path)
		if err != nil {
			return fmt.Errorf("failed to continue session %s: %w", path, err)
		}
		notices = append(notices, "continuing session "+session.ID())
	} else {
		session = agent.NewSession(newSessionPath(), cfg.model, cwd)
	}

	// A hidden launch directory leaves nothing to edit, and neither does one
	// that holds $HOME, which the sandbox keeps read-only too.
	readOnly := cfg.readOnly || cfg.noTools || cfg.web
	editable := !readOnly && !hidden && fsutil.Editable(cwd)
	if !readOnly && !hidden && !editable {
		notices = append(notices, "read-only: "+cwd+" holds your home directory, so tau does not write it")
	}

	// The lock keeps another tau from pruning this session's snapshots and
	// scratch, and from continuing it at the same time.
	ws, err := openWorkspace(session, history, cwd, editable, hidden)
	if err != nil {
		_ = session.Close()
		return fmt.Errorf("session %s is open in another tau: continue it there, or start a new one without -c", session.ID())
	}
	// /resume replaces ws, so the session closed at exit is the one open then.
	defer func() { ws.close() }()

	pruneScratch(fsutil.ScratchRoot(), fsutil.SnapshotRoot(), session.ID(), time.Now())
	pruneSnapshots(fsutil.SnapshotRoot(), time.Now())

	visible := cwd
	if hidden {
		visible = ""
	}

	// A hidden launch directory hides its project's commands and skills too.
	root := ""
	if !hidden {
		root = catalog.Root(cwd)
	}
	home, _ := os.UserHomeDir()
	cat := catalog.Load(catalog.Dirs(home, root)...)

	// Without a prompt, a question that starts with /name is expanded here.
	if !interactive {
		prompt, ok, err := cat.Expand(question)
		if err != nil {
			return err
		}
		if ok {
			question = prompt
		}
	}

	// Skills are read with read, so a session without it lists none.
	skills := cat.Section()
	if cfg.noTools || cfg.web {
		skills = ""
	}

	agentFor := func(w *workspace) func(agent.Events, tool.Asker) *agent.Agent {
		return func(events agent.Events, ask tool.Asker) *agent.Agent {
			opts := agent.Config{
				Cwd:      visible,
				Scratch:  w.scratch,
				Editable: editable,
				Skills:   skills,
				Events:   events,
				Session:  w.session,
			}
			if w.changes != nil {
				opts.Turn = w.changes
			}
			a := newAgent(cfg, opts, ask)
			a.Restore(w.history)

			return a
		}
	}

	if interactive {
		return tui.Run(ctx, tui.Options{
			Input:           stdin,
			Output:          stdout,
			NewAgent:        agentFor(ws),
			Model:           cfg.model,
			ReasoningEffort: cfg.effort,
			ContextWindow:   contextWindow,
			Notices:         notices,
			History:         history,
			First:           question,
			Draft:           cfg.draft,
			Changes:         ws.changes,
			Catalog:         cat,
			Pick:            cfg.resumeSession,
			Sessions: func() ([]agent.SessionInfo, error) {
				return resumableSessions(cwd, ws.session.ID())
			},
			Resume: func(path string) (tui.Resumed, error) {
				next, history, err := agent.OpenSession(path)
				if err != nil {
					return tui.Resumed{}, err
				}
				// The new session is taken before the old one is let go, so a
				// session that cannot be had leaves the current one as it was.
				w, err := openWorkspace(next, history, cwd, editable, hidden)
				if err != nil {
					_ = next.Close()
					return tui.Resumed{}, err
				}
				ws.close()
				ws = w

				return tui.Resumed{ID: ws.session.ID(), NewAgent: agentFor(ws), History: history, Changes: ws.changes}, nil
			},
			// /new starts a transcript of its own: the old one keeps its
			// conversation, its lock, its scratch and its snapshots, and
			// /resume finds it again.
			New: func() (tui.Resumed, error) {
				next := agent.NewSession(newSessionPath(), cfg.model, cwd)
				w, err := openWorkspace(next, nil, cwd, editable, hidden)
				if err != nil {
					_ = next.Close()
					return tui.Resumed{}, err
				}
				ws.close()
				ws = w

				return tui.Resumed{ID: ws.session.ID(), NewAgent: agentFor(ws), Changes: ws.changes}, nil
			},
		})
	}

	for _, n := range notices {
		_, _ = fmt.Fprintf(stderr, "tau: %s\n", n)
	}

	sink, finish := onceSink(stdout, stderr, cfg.math)
	// There is no prompt to draw a form in, so the ask tool is withheld.
	err = agentFor(ws)(sink, nil).Run(ctx, question)
	outputErr := finish()
	reportChanges(ws.changes, stderr)
	switch {
	case err != nil:
		return runError{err}
	case outputErr != nil:
		return fmt.Errorf("failed to write answer: %w", outputErr)
	}

	return nil
}

// runError is a failed run, reported in the agent's words.
type runError struct{ err error }

func (e runError) Error() string { return text.Printable(agent.ErrorText(e.err)) }
func (e runError) Unwrap() error { return e.err }

// reportChanges lists on stderr the files a one-shot run changed. There is no
// prompt to review them in; git is the way back.
func reportChanges(changes *change.Set, stderr io.Writer) {
	if changes == nil {
		return
	}
	for _, c := range changes.Pending() {
		_, _ = fmt.Fprintf(stderr, "tau: changed %s %s\n", c.Kind(), changes.Display(c.Path))
	}
}

// launchDir is the directory tau was started in, and whether it is hidden from
// the model. Under --no-cwd tau runs elsewhere and the launcher names it.
func launchDir() (string, bool) {
	if dir := os.Getenv(sandbox.NoCwdEnv); dir != "" {
		return dir, true
	}
	cwd, _ := os.Getwd()

	return cwd, false
}

// readInput reads piped input, keeping at most maxInputBytes of it.
func readInput(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxInputBytes+1))
	if err != nil {
		return "", err
	}
	text := string(data)
	if len(data) > maxInputBytes {
		text = string(data[:maxInputBytes]) + "\n[tau: input cut at 1 MiB]"
	}

	return strings.TrimSpace(text), nil
}

// withInput attaches piped input to a question. Input alone is the question.
func withInput(question, input string) string {
	switch {
	case input == "":
		return question
	case question == "":
		return input
	}

	return question + "\n\n<stdin>\n" + input + "\n</stdin>"
}

// isTerminal reports whether a stream is a terminal; anything that is not a
// file, such as a test's buffer, is not.
func isTerminal(stream any) bool {
	f, ok := stream.(*os.File)

	return ok && term.IsTerminal(f.Fd())
}
