// Package agent contains the synchronous run loop and the interfaces it depends
// on.
package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// Provider is the model backend.
type Provider interface {
	Stream(ctx context.Context, req core.Request) (core.Stream, error)
}

// Config wires one agent.
type Config struct {
	Provider Provider
	Tools    tool.Tools
	Model    string
	System   string // system.md contents; TAU_SYSTEM_PROMPT_FILE may have replaced it
	// Skills are the user-level skills listed in the system prompt, so the
	// model can read one when a task matches it.
	Skills []Skill
	// Mode is the session's write posture.
	Mode *tool.Mode
	// ReasoningEffort is the provider's thinking level, passed through with
	// every request.
	ReasoningEffort string
	MaxSteps        int
	ToolBudget      int
	ToolTimeout     time.Duration
	// MaxRetries is how often one request is sent again after a transient provider
	// failure: a rate limit, a server fault, or a connection that dropped before
	// producing output.
	MaxRetries int
	// RetryWait is the first backoff step; each further attempt doubles it.
	RetryWait time.Duration
	// ContextBudget is the model's context window in tokens.
	ContextBudget int
	// KeepMessages is how many recent messages a compaction keeps verbatim.
	KeepMessages int
	// CompactAt overrides the trigger in tokens.
	CompactAt int
	Events    Events
	Log       *log.Logger
	// Session, when set, receives every message appended to the transcript.
	Session *Session
}

// Defaults for the numeric knobs.
const (
	DefaultMaxSteps    = 200
	DefaultToolBudget  = 65536
	DefaultToolTimeout = 120 * time.Second
	DefaultMaxRetries  = 3
	DefaultRetryWait   = 500 * time.Millisecond
)

// Agent is the loop.
type Agent struct {
	cfg Config

	messages []core.Message
	idSeq    int
	ids      map[string]bool
	// readOnly and modeSeen hold the posture the transcript was last told about.
	readOnly bool
	modeSeen bool
	// promptTokens is the size of the last prompt the provider reported.
	promptTokens int
}

// New returns an agent.
func New(cfg Config) *Agent {
	if cfg.Events == nil {
		cfg.Events = func(Event) {}
	}
	if cfg.System == "" {
		cfg.System = systemMD
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = DefaultMaxSteps
	}
	if cfg.ToolBudget <= 0 {
		cfg.ToolBudget = DefaultToolBudget
	}
	if cfg.ToolTimeout <= 0 {
		cfg.ToolTimeout = DefaultToolTimeout
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	if cfg.RetryWait <= 0 {
		cfg.RetryWait = DefaultRetryWait
	}
	if cfg.ContextBudget <= 0 {
		cfg.ContextBudget = DefaultContextBudget
	}
	if cfg.KeepMessages <= 0 {
		cfg.KeepMessages = DefaultKeepMessages
	}

	return &Agent{
		cfg: cfg,
		ids: make(map[string]bool),
	}
}

// Reset drops the conversation, so the next Run starts a new context.
func (a *Agent) Reset() {
	a.messages = nil
	a.modeSeen = false
	a.promptTokens = 0
}

// SetReasoningEffort changes the thinking level that the next request carries.
func (a *Agent) SetReasoningEffort(effort string) {
	a.cfg.ReasoningEffort = effort
}

// noteMode tells the model when /ro flipped since the last run.
func (a *Agent) noteMode(readOnly bool) {
	flipped := a.modeSeen && a.readOnly != readOnly
	a.readOnly = readOnly
	a.modeSeen = true

	if flipped {
		a.append(core.Message{Role: core.RoleSystem, Text: modeNote(readOnly)})
	}
}

// Run executes one user turn to completion.
func (a *Agent) Run(ctx context.Context, input string) error {
	cwd, _ := os.Getwd()
	readOnly := a.cfg.Mode.ReadOnly()
	system := buildSystem(a.cfg.System, cwd, tool.Shell(), time.Now(), a.cfg.Skills, readOnly)
	// Before the user text: a /ro flip belongs to the turn that runs in it.
	a.noteMode(readOnly)

	if input != "" {
		a.append(core.Message{Role: core.RoleUser, Text: input})
	}

	compactions := 0
	for steps := 0; ; {
		if steps >= a.cfg.MaxSteps {
			err := fmt.Errorf("%w: %d assistant steps", ErrStepLimit, a.cfg.MaxSteps)
			a.emit(Event{Kind: EventError, Err: err})

			return err
		}
		steps++

		text, calls, usage, err := a.step(ctx, system, &compactions)
		a.normalizeCallIDs(calls)
		if err != nil {
			// A cancelled step keeps the partial generation: the user chose to
			// stop, and a follow-up turn can continue from what is on screen.
			if ctx.Err() != nil {
				a.appendAssistant(text, calls, usage)
				a.closeCalls(calls, "interrupted")
				return ctx.Err()
			}
			// A failed step keeps the generation only when calls were assembled.
			if len(calls) > 0 {
				a.appendAssistant(text, calls, usage)
				a.closeCalls(calls, "provider error: "+err.Error())
			}
			if errors.Is(err, core.ErrContext) {
				cerr := fmt.Errorf("%w (%d messages in history)", err, len(a.messages))
				a.emit(Event{Kind: EventError, Err: cerr})
				return cerr
			}
			a.emit(Event{Kind: EventError, Err: err})
			return err
		}

		a.appendAssistant(text, calls, usage)

		if len(calls) == 0 {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			return nil
		}

		if err := a.runCalls(ctx, calls); err != nil {
			return err
		}
	}
}

// normalizeCallIDs enforces invariant 2 for the whole agent, not just one stream:
// ids are non-empty and unique across every Run.
func (a *Agent) normalizeCallIDs(calls []core.CallPart) {
	for i := range calls {
		base := calls[i].ID
		if base == "" {
			a.idSeq++
			base = fmt.Sprintf("call_%d", a.idSeq)
		}
		id := base
		for n := 2; a.ids[id]; n++ {
			id = fmt.Sprintf("%s_%d", base, n)
		}
		a.ids[id] = true
		calls[i].ID = id
	}
}

// step performs one assistant generation, compacting first when the last prompt
// crossed the threshold.
func (a *Agent) step(ctx context.Context, system string, compactions *int) (string, []core.CallPart, *core.Usage, error) {
	a.compactIfFull(ctx)

	for {
		text, calls, usage, err := a.streamStep(ctx, system)
		if usage != nil {
			a.promptTokens = usage.In
		}
		// Calls already assembled mean the failure path has to close them, and a
		// compaction may not cut into an open call set.
		if !errors.Is(err, core.ErrContext) || len(calls) > 0 || ctx.Err() != nil || *compactions >= maxContextRetries {
			return text, calls, usage, err
		}
		if _, cerr := a.compact(ctx); cerr != nil {
			if a.cfg.Log != nil {
				a.cfg.Log.Printf("compact: %v", cerr)
			}

			return text, calls, usage, err
		}
		*compactions = *compactions + 1
	}
}

// compactIfFull compacts before a request once the last prompt the provider
// reported crossed the threshold.
func (a *Agent) compactIfFull(ctx context.Context) {
	if a.promptTokens < a.compactAt() {
		return
	}
	if _, err := a.compact(ctx); err != nil && a.cfg.Log != nil {
		a.cfg.Log.Printf("compact: %v", err)
	}
}

// compactAt is the prompt size in tokens that triggers a compaction.
func (a *Agent) compactAt() int {
	if a.cfg.CompactAt > 0 {
		return a.cfg.CompactAt
	}

	return a.cfg.ContextBudget * compactNumerator / compactDenominator
}

// streamStep performs one assistant generation.
func (a *Agent) streamStep(ctx context.Context, system string) (string, []core.CallPart, *core.Usage, error) {
	return a.read(ctx, core.Request{
		Model:           a.cfg.Model,
		System:          system,
		Messages:        a.messages,
		Tools:           a.cfg.Tools.Schemas(),
		ReasoningEffort: a.cfg.ReasoningEffort,
	}, true)
}

// collect performs one completion for the harness.
func (a *Agent) collect(ctx context.Context, req core.Request) (string, error) {
	text, _, _, err := a.read(ctx, req, false)

	return text, err
}

// read runs one request to its end.
func (a *Agent) read(ctx context.Context, req core.Request, report bool) (string, []core.CallPart, *core.Usage, error) {
	for attempt := 0; ; attempt++ {
		text, calls, usage, err := a.readOnce(ctx, req, report)
		if err == nil {
			return text, calls, usage, nil
		}

		after, ok := transient(err)
		// A retried step must not repeat text the user already saw, and a call set must
		// never be cut in half.
		if !ok || attempt >= a.cfg.MaxRetries || len(calls) > 0 || (report && text != "") || ctx.Err() != nil {
			return text, calls, usage, err
		}

		wait := retryWait(a.cfg.RetryWait, attempt, after)
		a.emit(Event{Kind: EventRetry, Text: retryText(err, wait, attempt, a.cfg.MaxRetries)})
		if err := sleepWait(ctx, wait); err != nil {
			return text, calls, usage, err
		}
	}
}

// readOnce performs one request from the provider call through the last chunk.
func (a *Agent) readOnce(ctx context.Context, req core.Request, report bool) (string, []core.CallPart, *core.Usage, error) {
	stream, err := a.cfg.Provider.Stream(ctx, req)
	if err != nil {
		return "", nil, nil, err
	}
	defer stream.Close()

	var text strings.Builder
	var calls []core.CallPart
	var usage *core.Usage

	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return text.String(), calls, usage, nil
		}
		if err != nil {
			return text.String(), calls, usage, err
		}
		if chunk.Text != "" {
			text.WriteString(chunk.Text)
			if report {
				a.emit(Event{Kind: EventTextDelta, Text: chunk.Text})
			}
		}
		if chunk.Call != nil {
			calls = append(calls, *chunk.Call)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
			if report {
				a.emit(Event{Kind: EventUsage, Usage: chunk.Usage})
			}
		}
	}
}

// runCalls executes calls in order.
func (a *Agent) runCalls(ctx context.Context, calls []core.CallPart) error {
	for i, call := range calls {
		if ctx.Err() != nil {
			a.closeCalls(calls[i:], "interrupted")
			return ctx.Err()
		}

		c := call
		a.emit(Event{Kind: EventCallStart, Call: &c})
		content, isErr := a.execCall(ctx, call)
		a.emit(Event{Kind: EventCallEnd, Call: &c, Text: content, IsError: isErr})
		a.appendResult(call, content, isErr)

		if ctx.Err() != nil {
			a.closeCalls(calls[i+1:], "interrupted")
			return ctx.Err()
		}
	}

	return nil
}

// execCall runs one tool with its effective timeout, applies the output
// budget and returns the result text.
func (a *Agent) execCall(ctx context.Context, call core.CallPart) (string, bool) {
	if a.cfg.Log != nil {
		a.cfg.Log.Printf("tool %s args=%s", call.Name, call.Args)
	}

	timeout := a.cfg.Tools.Timeout(call.Name, call.Args, a.cfg.ToolTimeout)
	var (
		callCtx context.Context
		cancel  context.CancelFunc
	)
	if a.cfg.Tools.Unbounded(call.Name) {
		// A call that waits on the user ends when the run is cancelled, not
		// when a clock runs out.
		callCtx, cancel = context.WithCancel(ctx)
	} else {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	content, err := a.cfg.Tools.Run(callCtx, call.Name, call.Args)

	if ctx.Err() != nil {
		return "interrupted", true
	}

	isErr := err != nil
	switch {
	case errors.Is(callCtx.Err(), context.DeadlineExceeded):
		// The single place a timeout becomes a result.
		isErr = true
		content = withNote(content, "timed out after "+timeout.String())
	case err != nil:
		// The tool's output stays; the error says how the call failed.
		content = withNote(content, err.Error())
	}

	out, _ := tool.Truncate(content, a.cfg.ToolBudget, isErr)

	return out, isErr
}

// withNote appends one line to a tool result, keeping the output's own lines
// intact.
func withNote(content, note string) string {
	if content == "" {
		return note
	}

	return strings.TrimSuffix(content, "\n") + "\n" + note
}

// closeCalls appends synthetic error results for every call in calls.
func (a *Agent) closeCalls(calls []core.CallPart, reason string) {
	for _, call := range calls {
		c := call
		a.emit(Event{Kind: EventCallStart, Call: &c})
		a.emit(Event{Kind: EventCallEnd, Call: &c, Text: reason, IsError: true})
		a.appendResult(call, reason, true)
	}
}

func (a *Agent) appendAssistant(text string, calls []core.CallPart, usage *core.Usage) {
	if text == "" && len(calls) == 0 {
		return
	}

	a.append(core.Message{Role: core.RoleAssistant, Text: text, Calls: calls, Usage: usage})
}

func (a *Agent) appendResult(call core.CallPart, content string, isErr bool) {
	a.append(core.Message{
		Role:    core.RoleTool,
		Results: []core.ResultPart{{CallID: call.ID, Content: content, IsError: isErr}},
	})
}

// append adds one message to the transcript and records it in the session log.
func (a *Agent) append(msg core.Message) {
	a.messages = append(a.messages, msg)

	if a.cfg.Session == nil {
		return
	}
	if err := a.cfg.Session.Record(msg); err != nil && a.cfg.Log != nil {
		a.cfg.Log.Printf("session: %v", err)
	}
}

func (a *Agent) emit(e Event) {
	a.cfg.Events(e)
}
