// Package agent contains the synchronous run loop and the interfaces it depends
// on.
package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// Provider is the model backend.
type Provider interface {
	Stream(ctx context.Context, req openai.Request) (openai.Stream, error)
}

// Config wires one agent.
type Config struct {
	Provider Provider
	Tools    tool.Tools
	// WebOnly reports that Tools holds only the web tools: the system prompt
	// describes just those, with no directories or shell.
	WebOnly bool
	Model   string
	System  string // system.md contents; TAU_SYSTEM_PROMPT_FILE may have replaced it
	// Skills is the system prompt's list of the user's skills, or empty.
	Skills string
	// Cwd is the directory the model may read, or empty when it is hidden.
	Cwd string
	// Scratch is the one directory the model may write to directly.
	Scratch string
	// Editable reports that the model may change files in Cwd.
	Editable bool
	// Turn brackets every run, or is nil.
	Turn Turn
	// ReasoningEffort is the provider's thinking level, passed through with
	// every request.
	ReasoningEffort string
	Events          Events
	// Session is the transcript every message is appended to, or nil.
	Session *Session
}

// Turn is told when a run starts and when it stops, before the run's Done
// event, so what the run changed is known by the time a front end hears it
// ended. An error from either becomes a notice; the run goes on.
type Turn interface {
	Begin() error
	End() error
}

// Agent is the loop.
type Agent struct {
	cfg Config

	maxSteps    int
	toolBudget  int
	toolTimeout time.Duration
	maxRetries  int
	retryWait   time.Duration

	messages []openai.Message
	idSeq    int
	// unsaved reports a transcript write that failed; the run carries on
	// without one.
	unsaved bool
	// lastTurnErr is the Turn error last reported.
	lastTurnErr string

	steer steering
}

// New returns an agent.
func New(cfg Config) *Agent {
	if cfg.Events == nil {
		cfg.Events = func(Event) {}
	}
	if cfg.System == "" {
		cfg.System = systemMD
		if cfg.WebOnly {
			cfg.System = systemWebMD
		}
	}

	return &Agent{
		cfg:         cfg,
		maxSteps:    defaultMaxSteps,
		toolBudget:  defaultToolBudget,
		toolTimeout: defaultToolTimeout,
		maxRetries:  defaultMaxRetries,
		retryWait:   defaultRetryWait,
	}
}

// Restore adopts a conversation read back from a session.
func (a *Agent) Restore(messages []openai.Message) {
	a.messages = append([]openai.Message(nil), messages...)
}

// CallSummary is the one-line description of a call, as its announcement
// carries it, for a front end that shows a call it did not see run.
func (a *Agent) CallSummary(call openai.CallPart) string {
	return a.cfg.Tools.Meta(call.Name, call.Args).Summary
}

// SetReasoningEffort changes the thinking level that the next request carries.
func (a *Agent) SetReasoningEffort(effort string) {
	a.cfg.ReasoningEffort = effort
}

// Run executes one user turn to completion.
func (a *Agent) Run(ctx context.Context, input string) error {
	turn := a.cfg.Turn
	if turn != nil {
		a.turnNotice(turn.Begin())
	}
	err := a.run(ctx, input)
	if turn != nil {
		a.turnNotice(turn.End())
	}
	a.emit(Event{Kind: EventDone, Err: err})

	return err
}

// turnNotice reports a Turn's error, once per distinct message: a session whose
// changes cannot be tracked would otherwise say so before every answer.
func (a *Agent) turnNotice(err error) {
	if err == nil || err.Error() == a.lastTurnErr {
		return
	}
	a.lastTurnErr = err.Error()
	a.emit(Event{Kind: EventNotice, Notice: Notice{Text: err.Error()}})
}

// system is the system prompt of the next request: the run preamble and the
// base prompt, the user's skills, and, while the history holds tool results a
// transcript shortened, the note that says so.
func (a *Agent) system() string {
	var system string
	if a.cfg.WebOnly {
		system = buildWebSystem(a.cfg.System, time.Now())
	} else {
		system = buildSystem(a.cfg.System, a.cfg.Cwd, a.cfg.Scratch, tool.Shell(), a.cfg.Editable, time.Now())
	}
	if a.cfg.Skills != "" {
		system = strings.TrimRight(system, "\n") + "\n\n" + a.cfg.Skills
	}
	switch {
	case len(a.cfg.Tools) == 0:
		system = strings.TrimRight(system, "\n") + "\n\n" + noToolsNote
	case a.cfg.WebOnly && a.cfg.System != systemWebMD:
		system = strings.TrimRight(system, "\n") + "\n\n" + webOnlyNote
	}
	if hasClipped(a.messages) {
		system = strings.TrimRight(system, "\n") + "\n\n" + clippedNote
	}

	return system
}

// run is Run without the terminal event.
func (a *Agent) run(ctx context.Context, input string) error {
	system := a.system()

	if input != "" {
		a.append(openai.Message{Role: openai.RoleUser, Text: input})
	}

	for steps := 0; ; {
		if steps >= a.maxSteps {
			return fmt.Errorf("%w: %d assistant steps", ErrStepLimit, a.maxSteps)
		}
		steps++

		text, calls, usage, err := a.streamStep(ctx, system)
		a.normalizeCallIDs(calls)
		if usage != nil {
			a.emit(Event{Kind: EventUsage, Usage: *usage})
		}
		if err != nil {
			// A cancelled step keeps the partial generation: the user chose to
			// stop, and a follow-up turn can continue from what is on screen.
			if ctx.Err() != nil {
				a.appendAssistant(text, calls, usage)
				a.closeCalls(calls, "interrupted", true)
				return ctx.Err()
			}
			// A failed step keeps the generation only when calls were assembled.
			if len(calls) > 0 {
				a.appendAssistant(text, calls, usage)
				a.closeCalls(calls, "provider error: "+err.Error(), false)
			}
			if errors.Is(err, openai.ErrContext) {
				return fmt.Errorf("%w (%d messages in history)", err, len(a.messages))
			}

			return err
		}

		a.appendAssistant(text, calls, usage)

		if len(calls) == 0 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// The user wrote while the answer streamed, so the turn goes on. At the
			// step limit no request would carry the message, so it stays pending and
			// the front end gets it back.
			if steps < a.maxSteps && a.takeSteered() {
				continue
			}

			return nil
		}

		if err := a.runCalls(ctx, calls); err != nil {
			return err
		}
		if steps < a.maxSteps {
			a.takeSteered()
		}
	}
}

// normalizeCallIDs gives every call in one step a non-empty id of its own, so
// each result answers exactly one call.
func (a *Agent) normalizeCallIDs(calls []openai.CallPart) {
	seen := make(map[string]bool, len(calls))
	for i := range calls {
		for calls[i].ID == "" || seen[calls[i].ID] {
			a.idSeq++
			calls[i].ID = fmt.Sprintf("call_%d", a.idSeq)
		}
		seen[calls[i].ID] = true
	}
}

// streamStep performs one assistant generation.
func (a *Agent) streamStep(ctx context.Context, system string) (string, []openai.CallPart, *openai.Usage, error) {
	return a.read(ctx, openai.Request{
		Model:           a.cfg.Model,
		System:          system,
		Messages:        a.messages,
		Tools:           a.cfg.Tools.Schemas(),
		ReasoningEffort: a.cfg.ReasoningEffort,
	}, true)
}

// read runs one request to its end.
func (a *Agent) read(ctx context.Context, req openai.Request, report bool) (string, []openai.CallPart, *openai.Usage, error) {
	for attempt := 0; ; attempt++ {
		text, calls, usage, err := a.readOnce(ctx, req, report)
		if err == nil {
			return text, calls, usage, nil
		}

		after, ok := transient(err)
		// A retried step must not repeat text the user already saw, and a call set must
		// never be cut in half.
		if !ok || attempt >= a.maxRetries || len(calls) > 0 || (report && text != "") || ctx.Err() != nil {
			return text, calls, usage, err
		}

		wait := retryWait(a.retryWait, attempt, after)
		a.emit(Event{Kind: EventNotice, Notice: Notice{Kind: NoticeRetry, Text: retryText(err, wait, attempt, a.maxRetries)}})
		if err := sleepWait(ctx, wait); err != nil {
			return text, calls, usage, err
		}
	}
}

// readOnce performs one request from the provider call through the last chunk.
func (a *Agent) readOnce(ctx context.Context, req openai.Request, report bool) (string, []openai.CallPart, *openai.Usage, error) {
	stream, err := a.cfg.Provider.Stream(ctx, req)
	if err != nil {
		return "", nil, nil, err
	}
	defer func() { _ = stream.Close() }()

	var text strings.Builder
	var calls []openai.CallPart
	var usage *openai.Usage

	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return text.String(), calls, usage, nil
		}
		if err != nil {
			return text.String(), calls, usage, err
		}
		if chunk.Text != "" {
			text.WriteString(chunk.Text)
			if report {
				a.emit(Event{Kind: EventText, Text: chunk.Text})
			}
		}
		if chunk.Call != nil {
			calls = append(calls, *chunk.Call)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		if chunk.Notice != "" && report {
			a.emit(Event{Kind: EventNotice, Notice: Notice{Text: chunk.Notice}})
		}
	}
}

// runCalls executes calls in order. A run of calls that change nothing executes
// at once, and its results are still committed in call order, so the transcript
// reads the same as if they had run one by one.
func (a *Agent) runCalls(ctx context.Context, calls []openai.CallPart) error {
	for i := 0; i < len(calls); {
		if ctx.Err() != nil {
			a.closeCalls(calls[i:], "interrupted", true)
			return ctx.Err()
		}

		batch := a.nextBatch(calls[i:])
		outs := a.execBatch(ctx, batch)
		i += len(batch)
		// Committing is serial: the transcript is the loop's alone.
		for j, call := range batch {
			out, isErr := a.admit(ctx, outs[j].out, outs[j].isErr)
			a.emit(Event{Kind: EventCall, Call: Call{Part: call}})
			a.appendResult(call, out, isErr, ctx.Err() != nil)
		}

		if ctx.Err() != nil {
			a.closeCalls(calls[i:], "interrupted", true)
			return ctx.Err()
		}
	}

	return nil
}

// nextBatch is the calls that execute together next: the leading run of
// parallel calls, or the one call that is not parallel.
func (a *Agent) nextBatch(calls []openai.CallPart) []openai.CallPart {
	n := 0
	for n < len(calls) && a.cfg.Tools.Meta(calls[n].Name, calls[n].Args).Parallel {
		n++
	}

	return calls[:max(n, 1)]
}

// callOutcome is one executed call's result before it is committed.
type callOutcome struct {
	out   openai.ToolOutput
	isErr bool
}

// execBatch announces every call in batch, executes them, at most
// maxParallelCalls at a time, and returns their outcomes in call order.
func (a *Agent) execBatch(ctx context.Context, batch []openai.CallPart) []callOutcome {
	metas := make([]tool.Meta, len(batch))
	for j, call := range batch {
		metas[j] = a.startCall(call)
	}

	outs := make([]callOutcome, len(batch))
	if len(batch) == 1 {
		outs[0].out, outs[0].isErr = a.execCall(ctx, batch[0], metas[0])

		return outs
	}

	sem := make(chan struct{}, maxParallelCalls)
	var wg sync.WaitGroup
	for j := range batch {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			outs[j].out, outs[j].isErr = a.execCall(ctx, batch[j], metas[j])
		})
	}
	wg.Wait()

	return outs
}

// admit decides whether the images a successful call produced fit the active
// history. A candidate that does not fit is discarded and the call is reported
// as a failure: only the user compacts, so the way out is a new or a compacted
// conversation. This runs before any success event or session write.
func (a *Agent) admit(ctx context.Context, out openai.ToolOutput, isErr bool) (openai.ToolOutput, bool) {
	if isErr || len(out.Images) == 0 {
		out.Images = nil

		return out, isErr
	}
	// The session-wide account is imageBudget's; payload validity is checked
	// once, at the wire.
	if reason := a.imageBudget(out.Images); reason != "" {
		return openai.ToolOutput{Text: withNote(out.Text, "image not attached: "+reason+"; start a new session or read fewer or smaller images")}, true
	}
	if ctx.Err() != nil {
		out.Images = nil

		return out, true
	}
	return out, false
}

// imageBudget names the cap an extra set of images would cross, or the empty
// string when they fit.
func (a *Agent) imageBudget(extra []openai.ImagePart) string {
	count, bytes := a.activeImages()
	count += len(extra)
	for _, p := range extra {
		bytes += len(p.Data)
	}
	if count > openai.MaxActiveImages {
		return fmt.Sprintf("the session holds %d images and the limit is %d", count, openai.MaxActiveImages)
	}
	if bytes > openai.MaxActiveImageBytes {
		return fmt.Sprintf("the session's images would need %d bytes and the limit is %d", bytes, openai.MaxActiveImageBytes)
	}

	return ""
}

// activeImages counts the image occurrences and encoded bytes in the history.
func (a *Agent) activeImages() (int, int) {
	count, bytes := 0, 0
	for _, m := range a.messages {
		for _, r := range m.Results {
			for _, p := range r.Images {
				count++
				bytes += len(p.Data)
			}
		}
	}

	return count, bytes
}

// startCall announces a call and returns what the tool says about running it.
func (a *Agent) startCall(call openai.CallPart) tool.Meta {
	meta := a.cfg.Tools.Meta(call.Name, call.Args)
	a.emit(Event{Kind: EventCall, Call: Call{Part: call, Summary: meta.Summary, Started: true}})

	return meta
}

// execCall runs one tool with its effective timeout, applies the output
// budget to its text and returns the result.
func (a *Agent) execCall(ctx context.Context, call openai.CallPart, meta tool.Meta) (openai.ToolOutput, bool) {
	timeout := a.toolTimeout
	if meta.Timeout > 0 {
		timeout = meta.Timeout
	}
	var (
		callCtx context.Context
		cancel  context.CancelFunc
	)
	if meta.Unbounded {
		// A call that waits on the user ends when the run is cancelled, not
		// when a clock runs out.
		callCtx, cancel = context.WithCancel(ctx)
	} else {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	// A call queued behind a full batch may find the run already cancelled.
	if ctx.Err() != nil {
		return openai.ToolOutput{Text: "interrupted"}, true
	}
	content, err := a.cfg.Tools.Run(callCtx, call.Name, call.Args)

	if ctx.Err() != nil {
		return openai.ToolOutput{Text: "interrupted"}, true
	}

	isErr := err != nil
	out := content
	switch {
	case errors.Is(callCtx.Err(), context.DeadlineExceeded):
		// The single place a timeout becomes a result.
		isErr = true
		out.Text = withNote(out.Text, "timed out after "+timeout.String())
	case err != nil:
		// The tool's output stays; the error says how the call failed.
		out.Text = withNote(out.Text, err.Error())
	}

	out.Text, _ = tool.Truncate(out.Text, a.toolBudget, isErr)
	if isErr {
		// Text truncation never touches images, and a failed call owns none.
		out.Images = nil
	}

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

// closeCalls appends synthetic error results for every call in calls. The
// calls never ran, so they are not announced as started: a front end prints
// the announcement as a step that happened.
func (a *Agent) closeCalls(calls []openai.CallPart, reason string, interrupted bool) {
	for _, call := range calls {
		a.emit(Event{Kind: EventCall, Call: Call{Part: call}})
		a.appendResult(call, openai.ToolOutput{Text: reason}, true, interrupted)
	}
}

func (a *Agent) appendAssistant(text string, calls []openai.CallPart, usage *openai.Usage) {
	if text == "" && len(calls) == 0 {
		return
	}

	a.append(openai.Message{Role: openai.RoleAssistant, Text: text, Calls: calls, Usage: usage})
}

func (a *Agent) appendResult(call openai.CallPart, out openai.ToolOutput, isErr, interrupted bool) {
	result := openai.ResultPart{CallID: call.ID, Content: out.Text, IsError: isErr, Interrupted: interrupted}
	if !isErr {
		result.Images = out.Images
	}
	a.append(openai.Message{Role: openai.RoleTool, Results: []openai.ResultPart{result}})
}

// append adds one message to the conversation and the transcript, so the
// transcript holds the same messages the model sees.
func (a *Agent) append(msg openai.Message) {
	a.messages = append(a.messages, msg)
	a.save(func(s *Session) error { return s.recordMessage(msg) })
}

// save writes one transcript record. The first failure is announced and ends
// the transcript, so that notice is the only sign nothing more is saved.
func (a *Agent) save(write func(*Session) error) {
	if a.cfg.Session == nil || a.unsaved {
		return
	}
	if err := write(a.cfg.Session); err != nil {
		a.unsaved = true
		a.emit(Event{Kind: EventNotice, Notice: Notice{Text: "transcript not saved: " + err.Error()}})
	}
}

func (a *Agent) emit(e Event) {
	a.cfg.Events(e)
}
