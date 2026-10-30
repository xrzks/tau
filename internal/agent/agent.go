// Package agent contains the synchronous run loop and the interfaces it
// depends on. It imports core and tool, never a provider or a terminal
// package.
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

// Provider is the model backend. Providers implement core.Stream and import
// core only, never this package.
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
	// Mode is the session's write posture. When it reports read-only, the
	// system prompt says so; the tool set is what enforces it.
	Mode *tool.Mode
	// ReasoningEffort is the provider's thinking level, passed through with
	// every request.
	ReasoningEffort string
	MaxSteps        int
	ToolBudget      int
	ToolTimeout     time.Duration
	Events          Events
	Log             *log.Logger
	// Session, when set, receives every message appended to the transcript.
	Session *Session
}

// Defaults for the numeric knobs. New applies them whenever a knob is zero or
// negative, because the zero values are hostile: a zero ToolTimeout expires
// every call immediately, a zero MaxSteps fails before the first step, and a
// zero ToolBudget disables truncation.
const (
	DefaultMaxSteps    = 200
	DefaultToolBudget  = 65536
	DefaultToolTimeout = 120 * time.Second
)

// Agent is the loop. Messages persist across Run calls so the conversation
// continues across turns.
//
// An Agent is not safe for concurrent use: Run mutates the transcript, the
// call-id sequence and the posture, and Session appends from that goroutine
// only. A front end must serialize Run, Reset and the mode flips it makes
// between them. The TUI does this by refusing input while a run is live.
type Agent struct {
	cfg Config

	messages []core.Message
	idSeq    int
	ids      map[string]bool
	// readOnly and modeSeen hold the posture the transcript was last told
	// about. modeSeen separates the first run, which the system prompt already
	// covers, from a flip between turns, which needs a message of its own.
	readOnly bool
	modeSeen bool
}

// New returns an agent. Numeric knobs that are zero or negative take the
// package defaults.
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

	return &Agent{
		cfg: cfg,
		ids: make(map[string]bool),
	}
}

// Reset drops the conversation, so the next Run starts a new context. The
// call-id sequence is kept: ids must stay unique across every Run, and the
// history that used them is gone either way. The posture is forgotten too: the
// fresh system prompt states it, so no note has to.
func (a *Agent) Reset() {
	a.messages = nil
	a.modeSeen = false
}

// SetReasoningEffort changes the thinking level that the next request carries.
// The front end calls it between runs, so the level is not swapped underneath a
// request that is already streaming.
func (a *Agent) SetReasoningEffort(effort string) {
	a.cfg.ReasoningEffort = effort
}

// noteMode tells the model when /ro flipped since the last run. The mode is a
// session property the tool set enforces, so the model has to hear about it in
// the transcript: the rebuilt system prompt is easy to miss mid-conversation,
// and a model that was told to plan in write mode keeps planning writes.
func (a *Agent) noteMode(readOnly bool) {
	flipped := a.modeSeen && a.readOnly != readOnly
	a.readOnly = readOnly
	a.modeSeen = true

	if flipped {
		a.append(core.Message{Role: core.RoleSystem, Text: modeNote(readOnly)})
	}
}

// Run executes one user turn to completion. Every return path leaves the
// transcript with no open call set (invariant 5). A failed step keeps no
// partial assistant text, but keeps calls it already assembled so their
// results can close them; a cancelled step keeps the partial generation.
func (a *Agent) Run(ctx context.Context, input string) error {
	cwd, _ := os.Getwd()
	readOnly := a.cfg.Mode.ReadOnly()
	system := buildSystem(a.cfg.System, cwd, tool.Shell(), time.Now(), a.cfg.Skills, readOnly)
	// Before the user text: a /ro flip belongs to the turn that runs in it.
	a.noteMode(readOnly)

	if input != "" {
		a.append(core.Message{Role: core.RoleUser, Text: input})
	}

	for steps := 0; ; {
		if steps >= a.cfg.MaxSteps {
			err := fmt.Errorf("%w: %d assistant steps", ErrStepLimit, a.cfg.MaxSteps)
			a.emit(Event{Kind: EventError, Err: err})

			return err
		}
		steps++

		text, calls, usage, err := a.streamStep(ctx, system)
		a.normalizeCallIDs(calls)
		if err != nil {
			// A cancelled step keeps the partial generation: the user chose to
			// stop, and a follow-up turn can continue from what is on screen.
			if ctx.Err() != nil {
				a.appendAssistant(text, calls, usage)
				a.closeCalls(calls, "interrupted")
				return ctx.Err()
			}
			// A failed step keeps the generation only when calls were
			// assembled. Invariant 5 gives every call exactly one result, and
			// the assistant message carrying the calls is what pairs them, so
			// that message must stay. Calls arrive fully assembled, never with
			// partial arguments. With no calls the text is a truncated
			// fragment, so it is dropped: otherwise the next turn would send
			// half an answer as history.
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

// normalizeCallIDs enforces invariant 2 for the whole agent, not just one
// stream: ids are non-empty and unique across every Run. Providers preserve
// supplied IDs; missing or duplicate IDs are assigned here before execution.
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

// streamStep performs one assistant generation. It returns the step's usage so
// the transcript can carry the token counts on the message they paid for.
func (a *Agent) streamStep(ctx context.Context, system string) (string, []core.CallPart, *core.Usage, error) {
	stream, err := a.cfg.Provider.Stream(ctx, core.Request{
		Model:           a.cfg.Model,
		System:          system,
		Messages:        a.messages,
		Tools:           a.cfg.Tools.Schemas(),
		ReasoningEffort: a.cfg.ReasoningEffort,
	})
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
			a.emit(Event{Kind: EventTextDelta, Text: chunk.Text})
		}
		if chunk.Call != nil {
			calls = append(calls, *chunk.Call)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
			a.emit(Event{Kind: EventUsage, Usage: chunk.Usage})
		}
	}
}

// runCalls executes calls in order. Every call gets exactly one result, even
// when the run is cancelled partway through.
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
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	content, err := a.cfg.Tools.Run(callCtx, call.Name, call.Args)

	if ctx.Err() != nil {
		return "interrupted", true
	}

	isErr := err != nil
	switch {
	case errors.Is(callCtx.Err(), context.DeadlineExceeded):
		// The single place a timeout becomes a result. A tool that returned
		// partial output keeps it, with the timeout appended.
		isErr = true
		content = withNote(content, "timed out after "+timeout.String())
	case err != nil:
		// The tool's output stays; the error says how the call failed. The
		// model reads both, so no caller has to parse the failure back out.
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
// A record failure never fails the run: the conversation is already in memory,
// and a full disk must not kill it.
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
