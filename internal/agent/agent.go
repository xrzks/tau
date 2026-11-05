// Package agent contains the synchronous run loop and the interfaces it depends
// on.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// Instructions is the project guidance loaded from AGENTS.md files. Nil
	// means the session reads none.
	Instructions *Instructions
	// Mode is the session's write posture. New substitutes one without a sandbox
	// when nil.
	Mode *tool.Mode
	// ReasoningEffort is the provider's thinking level, passed through with
	// every request.
	ReasoningEffort string
	// ContextBudget is the model's context window in tokens.
	ContextBudget int
	Events        Events
	// Session, when set, receives every message appended to the transcript.
	Session *Session
}

// Defaults for the run's limits.
const (
	defaultMaxSteps    = 200
	defaultToolBudget  = 65536
	defaultToolTimeout = 120 * time.Second
	defaultMaxRetries  = 3
	defaultRetryWait   = 500 * time.Millisecond
)

// Agent is the loop.
type Agent struct {
	cfg Config

	maxSteps     int
	toolBudget   int
	toolTimeout  time.Duration
	maxRetries   int
	retryWait    time.Duration
	keepMessages int
	// compactAtTokens overrides the compaction trigger in tokens when positive.
	compactAtTokens int

	messages []core.Message
	idSeq    int
	ids      map[string]bool
	// readOnly and modeSeen hold the posture the transcript was last told about.
	readOnly bool
	modeSeen bool
	// sessionWarned reports that the transcript write failure was announced.
	sessionWarned bool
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
	if cfg.Mode == nil {
		cfg.Mode = tool.NewMode(false)
	}
	if cfg.ContextBudget <= 0 {
		cfg.ContextBudget = DefaultContextBudget
	}

	return &Agent{
		cfg:          cfg,
		maxSteps:     defaultMaxSteps,
		toolBudget:   defaultToolBudget,
		toolTimeout:  defaultToolTimeout,
		maxRetries:   defaultMaxRetries,
		retryWait:    defaultRetryWait,
		keepMessages: defaultKeepMessages,
		ids:          make(map[string]bool),
	}
}

// Reset drops the conversation, so the next Run starts a new context, and
// re-reads the project guidance, announcing it again because the transcript it
// was announced into is gone. A session records the boundary when there was a
// conversation to end.
func (a *Agent) Reset() {
	hadMessages := len(a.messages) > 0
	a.messages = nil
	a.modeSeen = false
	a.promptTokens = 0
	a.cfg.Instructions.reset()
	for _, notice := range a.cfg.Instructions.Notices() {
		a.emit(Event{Kind: EventNotice, Text: notice})
	}

	if hadMessages && a.cfg.Session != nil {
		if err := a.cfg.Session.RecordNew(); err != nil {
			a.warnSession(err)
		}
	}
}

// Restore adopts a conversation read back from a session. The posture is part
// of that state, so the next Run does not announce a flip that never happened.
// promptTokens is the last prompt size that still describes the active context.
func (a *Agent) Restore(messages []core.Message, readOnly bool, promptTokens int) {
	a.messages = append([]core.Message(nil), messages...)
	a.readOnly = readOnly
	a.modeSeen = true
	a.promptTokens = promptTokens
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

// RecordConfig writes the session's current runtime configuration, so a resume
// can restore the posture and effort it ended with.
func (a *Agent) RecordConfig() {
	if a.cfg.Session == nil {
		return
	}
	readOnly := a.cfg.Mode.ReadOnly()
	if err := a.cfg.Session.RecordConfig(SessionConfig{Effort: a.cfg.ReasoningEffort, ReadOnly: &readOnly}); err != nil {
		a.warnSession(err)
	}
}

// CallSummary describes one recorded call, so a resumed TUI can redraw it the
// way the live call was labelled.
func (a *Agent) CallSummary(name string, args json.RawMessage) string {
	return a.cfg.Tools.Meta(name, args).Summary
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
	err := a.run(ctx, input)
	a.emit(Event{Kind: EventDone, Err: err})

	return err
}

// run is Run without the terminal event.
func (a *Agent) run(ctx context.Context, input string) error {
	cwd, _ := os.Getwd()
	readOnly := a.cfg.Mode.ReadOnly()
	system := buildSystem(a.cfg.System, cwd, tool.Shell(), time.Now(), a.cfg.Skills, readOnly, a.cfg.Instructions)
	// Before the user text: a /ro flip belongs to the turn that runs in it.
	a.noteMode(readOnly)

	if input != "" {
		a.append(core.Message{Role: core.RoleUser, Text: input})
	}

	compactions := 0
	for steps := 0; ; {
		if steps >= a.maxSteps {
			return fmt.Errorf("%w: %d assistant steps", ErrStepLimit, a.maxSteps)
		}
		steps++

		text, calls, usage, err := a.step(ctx, system, &compactions)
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
			if errors.Is(err, core.ErrContext) {
				return fmt.Errorf("%w (%d messages in history)", err, len(a.messages))
			}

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
		// compaction may not cut into an open call set. A prompt the provider
		// rejected as too long or too large gets one legal compaction attempt,
		// sharing the same per-run allowance.
		if !recoverable(err) || len(calls) > 0 || ctx.Err() != nil || *compactions >= maxContextRetries {
			return text, calls, usage, err
		}
		if _, cerr := a.compact(ctx); cerr != nil {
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
	_, _ = a.compact(ctx)
}

// compactAt is the prompt size in tokens that triggers a compaction.
func (a *Agent) compactAt() int {
	if a.compactAtTokens > 0 {
		return a.compactAtTokens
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
		if !ok || attempt >= a.maxRetries || len(calls) > 0 || (report && text != "") || ctx.Err() != nil {
			return text, calls, usage, err
		}

		wait := retryWait(a.retryWait, attempt, after)
		a.emit(Event{Kind: EventRetry, Text: retryText(err, wait, attempt, a.maxRetries)})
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
		if chunk.Notice != "" && report {
			a.emit(Event{Kind: EventNotice, Text: chunk.Notice})
		}
	}
}

// runCalls executes calls in order.
func (a *Agent) runCalls(ctx context.Context, calls []core.CallPart) error {
	// Guidance a call brings in is added once the whole call set is answered, so
	// a call and its results stay together in the transcript.
	var load InstructionLoad
	defer func() { a.noteInstructions(load) }()

	for i, call := range calls {
		if ctx.Err() != nil {
			a.closeCalls(calls[i:], "interrupted", true)
			return ctx.Err()
		}

		meta := a.startCall(call)
		out, isErr := a.execCall(ctx, call, meta)
		out, isErr = a.admit(ctx, out, isErr)
		interrupted := ctx.Err() != nil
		a.emit(Event{Kind: EventCallEnd, Call: &call, Text: out.Text, IsError: isErr})
		a.appendResult(call, out, isErr, interrupted)
		load.add(a.cfg.Instructions.Access(callPath(call.Args)))

		if interrupted {
			a.closeCalls(calls[i+1:], "interrupted", true)
			return ctx.Err()
		}
	}

	return nil
}

// callPath is the file a call names, when its arguments carry one. The paths the
// tools work on are the only signal that a turn entered a directory.
func callPath(args json.RawMessage) string {
	var a struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(args, &a)

	return a.Path
}

// noteInstructions tells the model which guidance a turn brought in, and says so
// once in the transcript's notice stream.
func (a *Agent) noteInstructions(load InstructionLoad) {
	if load.empty() {
		return
	}
	for _, f := range load.Files {
		a.emit(Event{Kind: EventNotice, Text: "project instructions: " + f.Name})
	}
	a.append(core.Message{Role: core.RoleSystem, Text: load.note()})
}

// admit decides whether the images a successful call produced fit the active
// history. A candidate that does not fit gets one compaction of an older,
// closed-turn prefix; if it still does not fit it is discarded and the call is
// reported as a failure. This runs before any success event or session write.
func (a *Agent) admit(ctx context.Context, out core.ToolOutput, isErr bool) (core.ToolOutput, bool) {
	if isErr || len(out.Images) == 0 {
		out.Images = nil

		return out, isErr
	}
	if err := validateImages(out.Images); err != nil {
		out.Images = nil

		return core.ToolOutput{Text: withNote(out.Text, "image not attached: "+err.Error())}, true
	}
	if reason := a.imageBudget(out.Images); reason != "" {
		// One compaction of the older part of the transcript, with the current
		// turn and this pending batch outside the summary input.
		_, _ = a.compact(ctx)
		if reason = a.imageBudget(out.Images); reason != "" {
			out.Images = nil

			return core.ToolOutput{Text: withNote(out.Text, "image not attached: "+reason+"; start a new session or read fewer or smaller images")}, true
		}
	}
	if ctx.Err() != nil {
		out.Images = nil

		return out, true
	}
	return out, false
}

// imageBudget names the cap an extra set of images would cross, or the empty
// string when they fit.
func (a *Agent) imageBudget(extra []core.ImagePart) string {
	count, bytes := a.activeImages()
	count += len(extra)
	for _, p := range extra {
		bytes += len(p.Data)
	}
	if count > core.MaxActiveImages {
		return fmt.Sprintf("the session holds %d images and the limit is %d", count, core.MaxActiveImages)
	}
	if bytes > core.MaxActiveImageBytes {
		return fmt.Sprintf("the session's images would need %d bytes and the limit is %d", bytes, core.MaxActiveImageBytes)
	}

	return ""
}

// activeImages counts the image occurrences and encoded bytes in the history.
func (a *Agent) activeImages() (int, int) {
	count, bytes := 0, 0
	for _, m := range a.messages {
		for _, p := range m.Images {
			count++
			bytes += len(p.Data)
		}
		for _, r := range m.Results {
			for _, p := range r.Images {
				count++
				bytes += len(p.Data)
			}
		}
	}

	return count, bytes
}

// validateImages checks that each payload is present and that the metadata
// describes it. A payload is never reconstructed from its source path.
func validateImages(images []core.ImagePart) error {
	for i, p := range images {
		if len(p.Data) == 0 {
			return fmt.Errorf("image %d has no payload", i+1)
		}
		if p.Bytes != len(p.Data) {
			return fmt.Errorf("image %d says %d bytes but carries %d", i+1, p.Bytes, len(p.Data))
		}
		if len(p.Data) > core.MaxImageBytes {
			return fmt.Errorf("image %d is %d bytes; the limit is %d", i+1, len(p.Data), core.MaxImageBytes)
		}
		if p.Width <= 0 || p.Height <= 0 {
			return fmt.Errorf("image %d has non-positive dimensions %dx%d", i+1, p.Width, p.Height)
		}
		if p.MIME != "image/png" && p.MIME != "image/jpeg" {
			return fmt.Errorf("image %d has unsupported MIME type %q", i+1, p.MIME)
		}
	}
	if len(images) > core.MaxActiveImages {
		return fmt.Errorf("%d images in one result; the limit is %d", len(images), core.MaxActiveImages)
	}

	return nil
}

// startCall announces a call and returns what the tool says about running it.
func (a *Agent) startCall(call core.CallPart) tool.Meta {
	meta := a.cfg.Tools.Meta(call.Name, call.Args)
	a.emit(Event{Kind: EventCallStart, Call: &call, Summary: meta.Summary})

	return meta
}

// execCall runs one tool with its effective timeout, applies the output
// budget to its text and returns the result.
func (a *Agent) execCall(ctx context.Context, call core.CallPart, meta tool.Meta) (core.ToolOutput, bool) {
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

	content, err := a.cfg.Tools.Run(callCtx, call.Name, call.Args)

	if ctx.Err() != nil {
		return core.ToolOutput{Text: "interrupted"}, true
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

// closeCalls appends synthetic error results for every call in calls.
func (a *Agent) closeCalls(calls []core.CallPart, reason string, interrupted bool) {
	for _, call := range calls {
		a.startCall(call)
		a.emit(Event{Kind: EventCallEnd, Call: &call, Text: reason, IsError: true})
		a.appendResult(call, core.ToolOutput{Text: reason}, true, interrupted)
	}
}

func (a *Agent) appendAssistant(text string, calls []core.CallPart, usage *core.Usage) {
	if text == "" && len(calls) == 0 {
		return
	}

	a.append(core.Message{Role: core.RoleAssistant, Text: text, Calls: calls, Usage: usage})
}

func (a *Agent) appendResult(call core.CallPart, out core.ToolOutput, isErr, interrupted bool) {
	result := core.ResultPart{CallID: call.ID, Content: out.Text, IsError: isErr, Interrupted: interrupted}
	if !isErr {
		result.Images = out.Images
	}
	a.append(core.Message{Role: core.RoleTool, Results: []core.ResultPart{result}})
}

// append adds one message to the transcript and records it in the session log.
func (a *Agent) append(msg core.Message) {
	a.messages = append(a.messages, msg)

	if a.cfg.Session == nil {
		return
	}
	if err := a.cfg.Session.Record(msg); err != nil {
		a.warnSession(err)
	}
}

// warnSession announces a transcript write failure once per agent. The run
// carries on without a transcript, so this notice is the only sign the user
// gets that nothing from here on is being saved.
func (a *Agent) warnSession(err error) {
	if a.sessionWarned {
		return
	}
	a.sessionWarned = true
	a.emit(Event{Kind: EventNotice, Text: "transcript not saved: " + err.Error()})
}

func (a *Agent) emit(e Event) {
	a.cfg.Events(e)
}
