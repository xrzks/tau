// Package agent contains the synchronous run loop and the interfaces it depends
// on.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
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
	Model    string
	System   string // system.md contents; TAU_SYSTEM_PROMPT_FILE may have replaced it
	// Cwd is the directory the model may read, or empty when it is hidden.
	Cwd string
	// Scratch is the one directory the model may write to.
	Scratch string
	// ReasoningEffort is the provider's thinking level, passed through with
	// every request.
	ReasoningEffort string
	Events          Events
}

// Agent is the loop.
type Agent struct {
	cfg  Config
	opts agentOpts

	messages []openai.Message
	idSeq    int
	ids      map[string]bool
	// failedCall and failures track the last call that failed and how many
	// times in a row it failed with the same arguments.
	failedCall string
	failures   int
}

// New returns an agent.
func New(cfg Config) *Agent {
	if cfg.Events == nil {
		cfg.Events = func(Event) {}
	}
	if cfg.System == "" {
		cfg.System = systemMD
	}

	return &Agent{
		cfg:  cfg,
		opts: defaultOpts(),
		ids:  make(map[string]bool),
	}
}

// Reset drops the conversation, so the next Run starts a new context. It emits
// a new boundary when there was a conversation to end.
func (a *Agent) Reset() {
	hadMessages := len(a.messages) > 0
	a.messages = nil
	if hadMessages {
		a.emit(Event{Kind: EventNew})
	}
}

// Restore adopts a conversation read back from a session.
func (a *Agent) Restore(messages []openai.Message) {
	a.messages = append([]openai.Message(nil), messages...)
	for _, m := range a.messages {
		for _, c := range m.Calls {
			if c.ID != "" {
				a.ids[c.ID] = true
			}
		}
	}
}

// SetReasoningEffort changes the thinking level that the next request carries.
func (a *Agent) SetReasoningEffort(effort string) {
	if effort == a.cfg.ReasoningEffort {
		return
	}
	a.cfg.ReasoningEffort = effort
	a.RecordConfig()
}

// RecordConfig emits the session's current runtime configuration, so a resume
// can restore the effort it ended with.
func (a *Agent) RecordConfig() {
	a.emit(Event{Kind: EventConfig, Config: &SessionConfig{Effort: a.cfg.ReasoningEffort}})
}

// Run executes one user turn to completion.
func (a *Agent) Run(ctx context.Context, input string) error {
	err := a.run(ctx, input)
	a.emit(Event{Kind: EventDone, Err: err})

	return err
}

// run is Run without the terminal event.
func (a *Agent) run(ctx context.Context, input string) error {
	system := buildSystem(a.cfg.System, a.cfg.Cwd, a.cfg.Scratch, tool.Shell(), time.Now())

	if input != "" {
		a.append(openai.Message{Role: openai.RoleUser, Text: input})
	}
	// A new turn is a new attempt, so failures from the last one do not count.
	a.failedCall, a.failures = "", 0

	for steps := 0; ; {
		if steps >= a.opts.maxSteps {
			return fmt.Errorf("%w: %d assistant steps", ErrStepLimit, a.opts.maxSteps)
		}
		steps++

		text, calls, usage, err := a.streamStep(ctx, system)
		a.normalizeCallIDs(calls)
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
			return ctx.Err()
		}

		if err := a.runCalls(ctx, calls); err != nil {
			return err
		}
	}
}

// normalizeCallIDs enforces invariant 2 for the whole agent, not just one stream:
// ids are non-empty and unique across every Run.
func (a *Agent) normalizeCallIDs(calls []openai.CallPart) {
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
		if !ok || attempt >= a.opts.maxRetries || len(calls) > 0 || (report && text != "") || ctx.Err() != nil {
			return text, calls, usage, err
		}

		wait := retryWait(a.opts.retryWait, attempt, after)
		a.emit(Event{Kind: EventNotice, Notice: Notice{Kind: NoticeRetry, Text: retryText(err, wait, attempt, a.opts.maxRetries)}})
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
		if err == io.EOF {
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
			if report {
				a.emit(Event{Kind: EventUsage, Usage: chunk.Usage})
			}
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
	// The nudge waits until the whole call set is answered, so a call and its
	// results stay together in the transcript.
	var stuck string
	defer func() { a.noteStuck(stuck) }()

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
			interrupted := ctx.Err() != nil
			a.emit(Event{Kind: EventCall, Call: Call{Part: call, Text: out.Text, IsError: isErr}})
			a.appendResult(call, out, isErr, interrupted)
			if !interrupted && a.countFailure(call, isErr) {
				stuck = call.Name
			}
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

// countFailure tracks consecutive failures of one identical call and reports
// whether this one reached stuckFailures. Any other call, or a success, starts
// the count over.
func (a *Agent) countFailure(call openai.CallPart, isErr bool) bool {
	if !isErr {
		a.failedCall, a.failures = "", 0

		return false
	}
	key := call.Name + "\x00" + compactJSON(call.Args)
	if key != a.failedCall {
		a.failedCall, a.failures = key, 0
	}
	a.failures++

	return a.failures >= stuckFailures
}

// compactJSON drops the insignificant whitespace in args, so a call repeated
// with different spacing still counts as the same call.
func compactJSON(args json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, args) != nil {
		return string(args)
	}

	return b.String()
}

// noteStuck tells the model, once the call set is answered, that it keeps
// repeating a call that fails, so it does not spend the step limit on it.
func (a *Agent) noteStuck(name string) {
	if name == "" {
		return
	}
	text := fmt.Sprintf("The same %s call has now failed %d times in a row with identical arguments. Do not repeat it: change approach, read what you are acting on again, or ask the user.", name, a.failures)
	a.emit(Event{Kind: EventNotice, Notice: Notice{Kind: NoticeInfo, Text: fmt.Sprintf("%s failed %d times in a row; told the model to change approach", name, a.failures)}})
	a.append(openai.Message{Role: openai.RoleSystem, Text: text})
}

// admit decides whether the images a successful call produced fit the active
// history. A candidate that does not fit is discarded and the call is reported
// as a failure: there is no compaction to make room, so the way out is a new
// session. This runs before any success event or session write.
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
	timeout := a.opts.toolTimeout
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

	out.Text, _ = tool.Truncate(out.Text, a.opts.toolBudget, isErr)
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

// closeCalls appends synthetic error results for every call in calls.
func (a *Agent) closeCalls(calls []openai.CallPart, reason string, interrupted bool) {
	for _, call := range calls {
		a.startCall(call)
		a.emit(Event{Kind: EventCall, Call: Call{Part: call, Text: reason, IsError: true}})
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

// append adds one message to the transcript and emits it, so a transcript sink
// records the same messages the model sees.
func (a *Agent) append(msg openai.Message) {
	a.messages = append(a.messages, msg)
	a.emit(Event{Kind: EventMessage, Message: &msg})
}

func (a *Agent) emit(e Event) {
	a.cfg.Events(e)
}
