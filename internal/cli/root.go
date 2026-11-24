// Package cli parses flags and wires the agent to either the inline prompt or a
// one-shot answer on stdout.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/urfave/cli/v3"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/catalog"
	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/sandbox"
	"github.com/xrzks/tau/internal/tool"
	"github.com/xrzks/tau/internal/tui"
)

// maxInputBytes bounds what piped input attaches to a question.
const maxInputBytes = 1 << 20

// Main runs tau and returns the process exit code. version is reported by
// --version.
func Main(version string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cfg config
	cmd := newCommand(version, &cfg, stderr, func(cfg config) int { return run(cfg, stdin, stdout, stderr) })
	// Parsing and running are one step: the command's action resolves the
	// configuration and starts the agent, after help and usage errors have
	// taken their leave.
	err := cmd.Run(context.Background(), append([]string{"tau"}, args...))
	var exit cli.ExitCoder
	switch {
	case errors.As(err, &exit):
		return exit.ExitCode()
	case err != nil:
		return fail(stderr, 2, err.Error())
	}

	return 0
}

func newAgent(cfg config, opts agent.Config, ask tool.Asker) *agent.Agent {
	root := ""
	if opts.Editable {
		root = opts.Cwd
	}
	opts.Provider = openai.New(openai.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
	})
	opts.Tools = tool.Default(tool.Config{
		APIKey:  cfg.apiKey,
		BaseURL: cfg.baseURL,
		Scratch: opts.Scratch,
		Root:    root,
		Ask:     ask,
	})
	opts.Model = cfg.model
	opts.System = cfg.system
	opts.ReasoningEffort = cfg.effort

	return agent.New(opts)
}

func run(cfg config, stdin io.Reader, stdout, stderr io.Writer) int {
	// A prompt needs a terminal to type in and one to draw on; anything else
	// gets one answer.
	interactive := isTerminal(stdin) && isTerminal(stdout)
	question := cfg.question
	if !isTerminal(stdin) {
		input, err := readInput(stdin)
		if err != nil {
			return fail(stderr, 2, fmt.Sprintf("read stdin: %v", err))
		}
		question = withInput(question, input)
	}
	if !interactive && question == "" {
		return fail(stderr, 2, "no question: pass one as arguments or pipe it on stdin")
	}

	// Leaving the boundary is per invocation, so each one says so once.
	notice := sandbox.Notice()
	var notices []string
	if notice != "" {
		notices = append(notices, notice)
	}

	cwd, hidden := launchDir()

	if cfg.resumeSession && !interactive {
		return fail(stderr, 2, "--resume picks a session at the prompt, which needs a terminal: use -c to continue the newest")
	}

	var (
		session *agent.Session
		history []openai.Message
	)
	if cfg.continueSession {
		path, err := latestSession(cwd)
		if err != nil {
			return fail(stderr, 2, err.Error())
		}
		session, history, err = agent.OpenSession(path)
		if err != nil {
			return fail(stderr, 2, fmt.Sprintf("continue session %s: %v", path, err))
		}
		notices = append(notices, "continuing session "+session.ID())
	} else {
		session = agent.NewSession(newSessionPath(), cfg.model, cwd)
	}

	// A hidden launch directory leaves nothing to edit, and neither does one
	// that holds $HOME, which the sandbox keeps read-only too.
	editable := !cfg.readOnly && !hidden && fsutil.Editable(cwd)
	if !cfg.readOnly && !hidden && !editable {
		notices = append(notices, "read-only: "+cwd+" holds your home directory, so tau does not write it")
	}

	// The lock keeps another tau from pruning this session's snapshots and
	// scratch, and from continuing it at the same time.
	ws, err := openWorkspace(session, history, cwd, editable, hidden)
	if err != nil {
		_ = session.Close()
		return fail(stderr, 2, fmt.Sprintf("session %s is open in another tau: continue it there, or start a new one without -c", session.ID()))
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
			return fail(stderr, 2, err.Error())
		}
		if ok {
			question = prompt
		}
	}

	agentFor := func(w *workspace) func(agent.Events, tool.Asker) *agent.Agent {
		return func(events agent.Events, ask tool.Asker) *agent.Agent {
			opts := agent.Config{
				Cwd:      visible,
				Scratch:  w.scratch,
				Editable: editable,
				Skills:   cat.Section(),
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
		err := tui.Run(tui.Options{
			NewAgent:        agentFor(ws),
			Model:           cfg.model,
			ReasoningEffort: cfg.effort,
			ContextWindow:   contextWindow,
			Notices:         notices,
			History:         history,
			First:           question,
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
		// A signal ended the prompt; like an interrupt, it gets no diagnostic.
		var stopped *tui.SignalError
		if errors.As(err, &stopped) {
			return signalStatus(stopped.Signal)
		}
		if err != nil {
			return fail(stderr, 1, err.Error())
		}

		return 0
	}

	for _, n := range notices {
		_, _ = fmt.Fprintf(stderr, "tau: %s\n", n)
	}

	ctx, caught, stop := notifySignals(context.Background())
	defer stop()

	sink, finish := onceSink(stdout, stderr)
	// There is no prompt to draw a form in, so the ask tool is withheld.
	err = agentFor(ws)(sink, nil).Run(ctx, question)
	outputErr := finish()
	if outputErr != nil {
		_, _ = fmt.Fprintf(stderr, "tau: output: %v\n", outputErr)
	}
	reportChanges(ws.changes, stderr)
	switch {
	case errors.Is(err, context.Canceled):
		return signalStatus(caught())
	case err != nil || outputErr != nil:
		return 1
	default:
		return 0
	}
}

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

// notifySignals returns a context that tui.StopSignals cancel, and a function
// that reports which of them did, or nil. A signal cancels the run instead of
// killing tau, so the commands it started are killed with it and what it
// changed is still reported.
func notifySignals(parent context.Context) (context.Context, func() os.Signal, func()) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, tui.StopSignals...)

	var (
		mu     sync.Mutex
		caught os.Signal
	)
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-signals:
			mu.Lock()
			caught = sig
			mu.Unlock()
			cancel()
		case <-done:
		}
	}()
	stop := func() {
		signal.Stop(signals)
		close(done)
		cancel()
	}

	return ctx, func() os.Signal {
		mu.Lock()
		defer mu.Unlock()

		return caught
	}, stop
}

// signalStatus is the exit status for a run a signal ended: 128 plus the
// signal's number, as a shell reports it, so an interrupt is 130 and a
// termination 143.
func signalStatus(sig os.Signal) int {
	if s, ok := sig.(syscall.Signal); ok {
		return 128 + int(s)
	}

	return 128 + int(syscall.SIGINT)
}

func fail(stderr io.Writer, code int, msg string) int {
	_, _ = fmt.Fprintf(stderr, "tau: %s\n", msg)

	return code
}
