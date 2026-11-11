package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

type fakeProvider struct {
	steps  []fakeStep
	index  int
	reqs   []openai.Request
	cancel context.CancelFunc
}

type fakeStep struct {
	chunks    []openai.Chunk
	streamErr error
	failAt    int
	recvErr   error
}

func (p *fakeProvider) Stream(ctx context.Context, req openai.Request) (openai.Stream, error) {
	p.reqs = append(p.reqs, req)
	if p.index >= len(p.steps) {
		return nil, errors.New("fake: no more steps")
	}
	step := p.steps[p.index]
	p.index++
	if step.streamErr != nil {
		return nil, step.streamErr
	}

	return &fakeStream{step: step, ctx: ctx, cancel: p.cancel}, nil
}

type fakeStream struct {
	step   fakeStep
	ctx    context.Context
	cancel context.CancelFunc
	index  int
	closed bool
}

func (s *fakeStream) Recv() (openai.Chunk, error) {
	if s.step.failAt > 0 && s.index == s.step.failAt {
		if s.cancel != nil {
			s.cancel()
		}
		return openai.Chunk{}, s.step.recvErr
	}
	if s.index >= len(s.step.chunks) {
		return openai.Chunk{}, io.EOF
	}
	chunk := s.step.chunks[s.index]
	s.index++

	return chunk, nil
}

func (s *fakeStream) Close() error {
	s.closed = true

	return nil
}

type fakeTool struct {
	name string
	run  func(context.Context, json.RawMessage) (openai.ToolOutput, error)
	// parallel marks the tool's calls as safe to run alongside each other.
	parallel bool
}

func (f *fakeTool) Name() string { return f.name }

func (f *fakeTool) Schema() openai.Schema {
	return openai.Schema{Name: f.name, Description: "test tool", Params: json.RawMessage(`{"type":"object"}`)}
}

func (f *fakeTool) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	return f.run(ctx, args)
}

func (f *fakeTool) Meta(json.RawMessage) tool.Meta {
	return tool.Meta{Offered: true, Parallel: f.parallel}
}

func call(id, name, args string) *openai.CallPart {
	return &openai.CallPart{ID: id, Name: name, Args: json.RawMessage(args)}
}

func echoTool() *fakeTool {
	return &fakeTool{name: "echo", run: func(_ context.Context, args json.RawMessage) (openai.ToolOutput, error) {
		var a struct {
			X string `json:"x"`
		}
		if err := json.Unmarshal(args, &a); err != nil {
			return openai.ToolOutput{}, fmt.Errorf("echo: invalid arguments: %w", err)
		}

		return openai.ToolOutput{Text: a.X}, nil
	}}
}

func failTool() *fakeTool {
	return &fakeTool{name: "fail", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		return openai.ToolOutput{}, errors.New("boom")
	}}
}

func newTestAgent(t *testing.T, p *fakeProvider, tools []tool.Tool, maxSteps int) (*Agent, *[]Event) {
	t.Helper()

	return newTestAgentTimeout(t, p, tools, maxSteps, time.Second)
}

// attachSession chains a transcript sink after the agent's front end, the way
// the cli does.
func attachSession(a *Agent, s *Session) {
	front := a.cfg.Events
	recorder := NewSessionSink(s, front)
	a.cfg.Events = func(e Event) {
		front(e)
		e.Record(recorder)
	}
}

func newTestAgentTimeout(t *testing.T, p *fakeProvider, tools []tool.Tool, maxSteps int, timeout time.Duration) (*Agent, *[]Event) {
	t.Helper()

	var events []Event
	a := New(Config{
		Provider: p,
		Tools:    tool.Tools(tools),
		Model:    "test",
		System:   "system",
		Events: func(e Event) {
			events = append(events, e)
		},
	})
	tune(a, agentOpts{maxSteps: maxSteps, toolBudget: 4096, toolTimeout: timeout})

	return a, &events
}

func TestReasoningEffortReachesTheProvider(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "ok"}}}}}
	a := New(Config{
		Provider:        p,
		Model:           "test",
		System:          "system",
		ReasoningEffort: "max",
	})

	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 1 || p.reqs[0].ReasoningEffort != "max" {
		t.Fatalf("requests = %+v, want reasoning effort max", p.reqs)
	}
}

func TestSetReasoningEffortAppliesToTheNextRun(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "ok"}}}}}
	a := New(Config{
		Provider:        p,
		Model:           "test",
		System:          "system",
		ReasoningEffort: "low",
	})
	a.SetReasoningEffort("max")

	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 1 || p.reqs[0].ReasoningEffort != "max" {
		t.Fatalf("requests = %+v, want reasoning effort max", p.reqs)
	}
}

func TestReadOnlyModeReachesTheSystemPrompt(t *testing.T) {
	system := func(mode *tool.Mode) string {
		p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "ok"}}}}}
		a := New(Config{Provider: p, Model: "test", System: "system", Mode: mode})
		if err := a.Run(context.Background(), "hi"); err != nil {
			t.Fatalf("Run: %v", err)
		}

		return p.reqs[0].System
	}

	if got := system(tool.NewMode(true)); strings.Contains(got, "# Read-only mode") {
		t.Fatalf("writable system prompt = %q, want no read-only section", got)
	}

	mode := tool.NewMode(true)
	mode.SetReadOnly(true)
	if got := system(mode); !strings.Contains(got, "# Read-only mode") {
		t.Fatalf("read-only system prompt = %q, want the read-only section", got)
	}
}

func TestReadOnlyFlipIsASystemMessage(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "ok"}}},
		{chunks: []openai.Chunk{{Text: "ok"}}},
		{chunks: []openai.Chunk{{Text: "ok"}}},
	}}
	mode := tool.NewMode(true)
	a := New(Config{Provider: p, Model: "test", System: "system", Mode: mode})

	if err := a.Run(context.Background(), "first"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := p.reqs[0].Messages; len(got) != 1 {
		t.Fatalf("first request = %+v, want only the user turn: the system prompt already states the mode", got)
	}

	mode.SetReadOnly(true)
	if err := a.Run(context.Background(), "plan"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	msgs := p.reqs[1].Messages
	if note := msgs[len(msgs)-2]; note.Role != openai.RoleSystem || !strings.Contains(note.Text, "Read-only mode is now on") {
		t.Fatalf("flip on = %+v, want a system message before the prompt", note)
	}

	mode.SetReadOnly(false)
	if err := a.Run(context.Background(), "edit"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	msgs = p.reqs[2].Messages
	if note := msgs[len(msgs)-2]; note.Role != openai.RoleSystem || !strings.Contains(note.Text, "Read-only mode is now off") {
		t.Fatalf("flip off = %+v, want a system message before the prompt", note)
	}
	if last := msgs[len(msgs)-1]; last.Role != openai.RoleUser || last.Text != "edit" {
		t.Fatalf("last message = %+v, want the user turn after the note", last)
	}
}

func TestResetForgetsTheModeFlip(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "ok"}}},
		{chunks: []openai.Chunk{{Text: "ok"}}},
	}}
	mode := tool.NewMode(true)
	a := New(Config{Provider: p, Model: "test", System: "system", Mode: mode})

	if err := a.Run(context.Background(), "first"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// /new keeps the mode but drops the history, so the fresh system prompt is
	// the only place the posture has to be stated.
	mode.SetReadOnly(true)
	a.Reset()
	if err := a.Run(context.Background(), "again"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, m := range p.reqs[1].Messages {
		if m.Role == openai.RoleSystem {
			t.Fatalf("message after reset = %+v, want no mode note", m)
		}
	}
}

func TestRunOutcomes(t *testing.T) {
	tests := []struct {
		name       string
		steps      []fakeStep
		tools      []tool.Tool
		maxSteps   int
		wantErr    error
		wantCalls  int
		wantResult string
	}{
		{
			name: "text only",
			steps: []fakeStep{{chunks: []openai.Chunk{
				{Text: "hel"},
				{Text: "lo"},
				{Usage: &openai.Usage{In: 3, Out: 4}},
			}}},
			maxSteps: 5,
		},
		{
			name: "single call",
			steps: []fakeStep{
				{chunks: []openai.Chunk{
					{Text: "thinking"},
					{Call: call("c1", "echo", `{"x":"hi"}`)},
					{},
				}},
				{chunks: []openai.Chunk{{Text: "done"}, {}}},
			},
			tools:      []tool.Tool{echoTool()},
			maxSteps:   5,
			wantCalls:  1,
			wantResult: "hi",
		},
		{
			name: "parallel calls keep order",
			steps: []fakeStep{
				{chunks: []openai.Chunk{
					{Call: call("c1", "echo", `{"x":"one"}`)},
					{Call: call("c2", "echo", `{"x":"two"}`)},
				}},
				{chunks: []openai.Chunk{{Text: "done"}}},
			},
			tools:     []tool.Tool{echoTool()},
			maxSteps:  5,
			wantCalls: 2,
		},
		{
			name: "tool error becomes a result",
			steps: []fakeStep{
				{chunks: []openai.Chunk{{Call: call("c1", "fail", `{}`)}}},
				{chunks: []openai.Chunk{{Text: "recovered"}}},
			},
			tools:      []tool.Tool{failTool()},
			maxSteps:   5,
			wantCalls:  1,
			wantResult: "boom",
		},
		{
			name: "unknown tool",
			steps: []fakeStep{
				{chunks: []openai.Chunk{{Call: call("c1", "nope", `{}`)}}},
				{chunks: []openai.Chunk{{Text: "ok"}}},
			},
			maxSteps:   5,
			wantCalls:  1,
			wantResult: `unknown tool "nope"`,
		},
		{
			name: "malformed args",
			steps: []fakeStep{
				{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":`)}}},
				{chunks: []openai.Chunk{{Text: "ok"}}},
			},
			tools:      []tool.Tool{echoTool()},
			maxSteps:   5,
			wantCalls:  1,
			wantResult: "invalid arguments",
		},
		{
			name: "step limit",
			steps: []fakeStep{
				{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":"1"}`)}}},
				{chunks: []openai.Chunk{{Call: call("c2", "echo", `{"x":"2"}`)}}},
				{chunks: []openai.Chunk{{Call: call("c3", "echo", `{"x":"3"}`)}}},
			},
			tools:     []tool.Tool{echoTool()},
			maxSteps:  2,
			wantErr:   ErrStepLimit,
			wantCalls: 2,
		},
		{
			name:     "context overflow",
			steps:    []fakeStep{{streamErr: &fakeHTTPError{status: 400, body: "maximum context length is 8192 tokens"}}},
			maxSteps: 5,
			wantErr:  openai.ErrContext,
		},
		{
			name: "context overflow after assembled call still closes the call",
			steps: []fakeStep{{
				chunks:  []openai.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}},
				failAt:  1,
				recvErr: &fakeHTTPError{status: 400, body: "context_length_exceeded"},
			}},
			tools:     []tool.Tool{echoTool()},
			maxSteps:  5,
			wantErr:   openai.ErrContext,
			wantCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &fakeProvider{steps: tt.steps}
			a, _ := newTestAgent(t, p, tt.tools, tt.maxSteps)

			err := a.Run(context.Background(), "hello")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Run error = %v, want %v", err, tt.wantErr)
			}
			checkInvariants(t, a.messages)
			if got := countResults(a.messages); got != tt.wantCalls {
				t.Fatalf("results = %d, want %d", got, tt.wantCalls)
			}
			if tt.wantResult != "" {
				got := lastResult(a.messages)
				if !strings.Contains(got.Content, tt.wantResult) {
					t.Fatalf("result = %q, want it to contain %q", got.Content, tt.wantResult)
				}
			}
		})
	}
}

// Usage is reported per step and reaches the sink before the run returns, so a
// downstream footer is never left with a stale count for a finished step.
func TestUsageIsEmittedPerStep(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}, {Usage: &openai.Usage{In: 10, Out: 2}}}},
		{chunks: []openai.Chunk{{Text: "done"}, {Usage: &openai.Usage{In: 20, Out: 3}}}},
	}}
	a, events := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run error = %v", err)
	}

	var got []openai.Usage
	for _, e := range *events {
		if e.Kind == EventUsage {
			got = append(got, *e.Usage)
		}
	}

	want := []openai.Usage{{In: 10, Out: 2}, {In: 20, Out: 3}}
	if len(got) != len(want) {
		t.Fatalf("usage events = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("usage[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A provider notice marks a step that still succeeded: the partial answer is
// kept and the note reaches the front end.
func TestNoticeIsEmittedAndDoesNotFailTheStep(t *testing.T) {
	const notice = "provider: response truncated (finish_reason: length)"
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{
		{Text: "partial"},
		{Notice: notice},
		{Usage: &openai.Usage{In: 10, Out: 5}},
	}}}}
	a, events := newTestAgent(t, p, nil, 5)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run error = %v", err)
	}

	var got []string
	for _, e := range *events {
		if e.Kind == EventNotice {
			got = append(got, e.Notice.Text)
		}
	}
	if len(got) != 1 || got[0] != notice {
		t.Fatalf("notice events = %q, want one %q", got, notice)
	}
	if len(a.messages) == 0 || a.messages[len(a.messages)-1].Text != "partial" {
		t.Fatalf("messages = %+v, want the partial answer kept", a.messages)
	}
}

// A run ends with one Done event carrying its terminal error, so a front end
// has a single completion path instead of correlating the returned error with
// an earlier error event.
func TestRunEndsWithOneDone(t *testing.T) {
	failure := errors.New("provider: 401: bad key")
	for _, tt := range []struct {
		name     string
		steps    []fakeStep
		canceled bool
		want     error
	}{
		{name: "success", steps: []fakeStep{{chunks: []openai.Chunk{{Text: "done"}}}}, want: nil},
		{name: "failure", steps: []fakeStep{{streamErr: failure}}, want: failure},
		{name: "canceled", steps: []fakeStep{{chunks: []openai.Chunk{{Text: "par"}}}}, canceled: true, want: context.Canceled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := &fakeProvider{steps: tt.steps}
			a, events := newTestAgent(t, p, nil, 5)

			ctx := context.Background()
			if tt.canceled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			if err := a.Run(ctx, "hello"); !errors.Is(err, tt.want) {
				t.Fatalf("Run = %v, want %v", err, tt.want)
			}

			var done int
			for _, e := range *events {
				if e.Kind == EventDone {
					done++
				}
			}
			if done != 1 {
				t.Fatalf("EventDone x%d, want exactly one", done)
			}
			last := (*events)[len(*events)-1]
			if last.Kind != EventDone || !errors.Is(last.Err, tt.want) {
				t.Fatalf("last event = %+v, want done with %v", last, tt.want)
			}
		})
	}
}

func TestCancelMidStreamClosesCalls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &fakeProvider{
		cancel: cancel,
		steps: []fakeStep{{
			chunks:  []openai.Chunk{{Text: "par"}, {Call: call("c1", "echo", `{"x":"hi"}`)}},
			failAt:  2,
			recvErr: context.Canceled,
		}},
	}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	err := a.Run(ctx, "hello")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
	checkInvariants(t, a.messages)

	last := lastResult(a.messages)
	if last.CallID != "c1" || !last.IsError || !last.Interrupted || last.Content != "interrupted" {
		t.Fatalf("last result = %+v, want c1 interrupted", last)
	}
	if !strings.Contains(assistantText(a.messages), "par") {
		t.Fatal("partial assistant text was not kept")
	}
}

func TestCancelMidToolClosesEveryCall(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once

	blocking := &fakeTool{name: "block", run: func(ctx context.Context, _ json.RawMessage) (openai.ToolOutput, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return openai.ToolOutput{}, ctx.Err()
	}}

	ctx, cancel := context.WithCancel(context.Background())
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{
		{Call: call("c1", "block", `{}`)},
		{Call: call("c2", "echo", `{"x":"never"}`)},
	}}}}
	a, _ := newTestAgent(t, p, []tool.Tool{blocking, echoTool()}, 5)

	done := make(chan error, 1)
	go func() { done <- a.Run(ctx, "hello") }()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("tool did not start")
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	checkInvariants(t, a.messages)
	if got := countResults(a.messages); got != 2 {
		t.Fatalf("results = %d, want 2", got)
	}
	for _, m := range a.messages {
		for _, r := range m.Results {
			if !r.IsError || !r.Interrupted || r.Content != "interrupted" {
				t.Fatalf("result = %+v, want interrupted", r)
			}
		}
	}
}

type fakeHTTPError struct {
	status int
	body   string
}

func (e *fakeHTTPError) Error() string { return e.body }

// Unwrap mirrors the provider: a 400 naming the context length is ErrContext.
func (e *fakeHTTPError) Unwrap() error {
	if e.status == 400 {
		return openai.ErrContext
	}

	return nil
}

func countResults(msgs []openai.Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Results)
	}

	return n
}

func lastResult(msgs []openai.Message) openai.ResultPart {
	for i := len(msgs) - 1; i >= 0; i-- {
		if n := len(msgs[i].Results); n > 0 {
			return msgs[i].Results[n-1]
		}
	}

	return openai.ResultPart{}
}

func assistantText(msgs []openai.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.Role == openai.RoleAssistant {
			b.WriteString(m.Text)
		}
	}

	return b.String()
}

// checkInvariants verifies message invariants 1-5 on a transcript.
func checkInvariants(t *testing.T, msgs []openai.Message) {
	t.Helper()

	seenIDs := map[string]bool{}
	var open []string

	for i, m := range msgs {
		switch m.Role {
		case openai.RoleAssistant:
			if m.Text == "" && len(m.Calls) == 0 {
				t.Fatalf("message %d: empty assistant message", i)
			}
			if len(open) > 0 {
				t.Fatalf("message %d: previous call set still open: %v", i, open)
			}
			for _, call := range m.Calls {
				if call.ID == "" {
					t.Fatalf("message %d: call with empty ID", i)
				}
				if seenIDs[call.ID] {
					t.Fatalf("message %d: duplicate call ID %q", i, call.ID)
				}
				seenIDs[call.ID] = true
				open = append(open, call.ID)
			}

		case openai.RoleTool:
			if len(open) == 0 {
				t.Fatalf("message %d: tool message with no open call", i)
			}
			if len(m.Results) != 1 {
				t.Fatalf("message %d: tool message has %d results, want 1", i, len(m.Results))
			}
			if m.Results[0].CallID != open[0] {
				t.Fatalf("message %d: result for %q, want %q", i, m.Results[0].CallID, open[0])
			}
			open = open[1:]

		case openai.RoleUser:
			if m.Text == "" {
				t.Fatalf("message %d: empty user message", i)
			}
			if len(open) > 0 {
				t.Fatalf("message %d: user message while call set open: %v", i, open)
			}
		}
	}

	if len(open) > 0 {
		t.Fatalf("transcript ends with open call set: %v", open)
	}
}

func TestRunEmptyInputKeepsInvariants(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{chunks: []openai.Chunk{{Text: "ok"}}}}}
	a, _ := newTestAgent(t, p, nil, 5)

	if err := a.Run(context.Background(), ""); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkInvariants(t, a.messages)
	for _, m := range a.messages {
		if m.Role == openai.RoleUser {
			t.Fatal("empty input appended a user message")
		}
	}
}

func TestDuplicateCallIDsAreNormalizedAcrossSteps(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("call_0", "echo", `{"x":"one"}`)}}},
		{chunks: []openai.Chunk{{Call: call("call_0", "echo", `{"x":"two"}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkInvariants(t, a.messages)

	var ids []string
	for _, m := range a.messages {
		for _, r := range m.Results {
			ids = append(ids, r.CallID)
		}
	}
	if len(ids) != 2 || ids[0] != "call_0" || ids[1] != "call_0_2" {
		t.Fatalf("result ids = %v, want [call_0 call_0_2]", ids)
	}
}

func TestCallIDsAreNormalizedAcrossTurns(t *testing.T) {
	for _, reset := range []bool{false, true} {
		t.Run(fmt.Sprintf("reset=%t", reset), func(t *testing.T) {
			p := &fakeProvider{steps: []fakeStep{
				{chunks: []openai.Chunk{
					{Call: call("call_1", "echo", `{"x":"one"}`)},
					{Call: call("", "echo", `{"x":"two"}`)},
					{Call: call("call_1", "echo", `{"x":"three"}`)},
				}},
				{chunks: []openai.Chunk{{Text: "done"}}},
				{chunks: []openai.Chunk{
					{Call: call("", "echo", `{"x":"four"}`)},
					{Call: call("call_1", "echo", `{"x":"five"}`)},
					{Call: call("provided", "echo", `{"x":"six"}`)},
				}},
				{chunks: []openai.Chunk{{Text: "done"}}},
			}}
			a, events := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

			if err := a.Run(context.Background(), "first"); err != nil {
				t.Fatalf("first Run: %v", err)
			}
			checkInvariants(t, a.messages)
			if reset {
				a.Reset()
			}
			if err := a.Run(context.Background(), "second"); err != nil {
				t.Fatalf("second Run: %v", err)
			}
			checkInvariants(t, a.messages)

			var ids []string
			for _, e := range *events {
				if e.Kind == EventCall && e.Call.Started {
					ids = append(ids, e.Call.Part.ID)
				}
			}
			want := []string{"call_1", "call_1_2", "call_1_3", "call_2", "call_1_4", "provided"}
			if len(ids) != len(want) {
				t.Fatalf("execution IDs = %v, want %v", ids, want)
			}
			for i := range want {
				if ids[i] != want[i] {
					t.Errorf("execution ID %d = %q, want %q", i, ids[i], want[i])
				}
			}
		})
	}
}

// A call's announcement carries the summary the tool derives from the args, so
// a front end shows the call without decoding them itself.
func TestCallStartCarriesTheToolSummary(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "read", `{"path":"file.go"}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, events := newTestAgent(t, p, []tool.Tool{tool.Read{}}, 5)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	got := ""
	for _, e := range *events {
		if e.Kind == EventCall && e.Call.Started {
			got = e.Call.Summary
		}
	}
	if want := "file.go"; got != want {
		t.Fatalf("call summary = %q, want %q", got, want)
	}
}

func TestToolTimeoutForUncooperativeTool(t *testing.T) {
	stubborn := &fakeTool{name: "stubborn", run: func(ctx context.Context, _ json.RawMessage) (openai.ToolOutput, error) {
		<-ctx.Done()

		return openai.ToolOutput{}, ctx.Err()
	}}
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "stubborn", `{}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgentTimeout(t, p, []tool.Tool{stubborn}, 5, 50*time.Millisecond)

	started := time.Now()
	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("Run took %s, want the tool timeout to unblock it", elapsed)
	}

	last := lastResult(a.messages)
	if !last.IsError || !strings.Contains(last.Content, "timed out") {
		t.Fatalf("result = %+v, want timed out", last)
	}
	checkInvariants(t, a.messages)
}

// A tool that returns output and an error keeps its output, and the loop
// appends the error once, for the model.
func TestToolErrorNoteJoinsTheOutput(t *testing.T) {
	partial := &fakeTool{name: "partial", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		return openai.ToolOutput{Text: "kept\n"}, &tool.ExitError{Code: 3}
	}}
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "partial", `{}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{partial}, 5)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	last := lastResult(a.messages)
	if !last.IsError || last.Content != "kept\nexit code 3" {
		t.Fatalf("result = %+v, want the output followed by the exit note", last)
	}
}

func TestSyntheticCallEndIsAnError(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{
		chunks:  []openai.Chunk{{Call: call("c1", "echo", `{"x":"hi"}`)}},
		failAt:  1,
		recvErr: errors.New("connection reset"),
	}}}
	a, events := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	if err := a.Run(context.Background(), "hello"); err == nil {
		t.Fatal("Run succeeded, want a provider error")
	}

	var end *Event
	for i := range *events {
		if (*events)[i].Kind == EventCall && !(*events)[i].Call.Started {
			end = &(*events)[i]
		}
	}
	if end == nil {
		t.Fatal("no call result event")
	}
	if !end.Call.IsError {
		t.Fatalf("the result of a synthetic call is marked success: %+v", *end)
	}

	last := lastResult(a.messages)
	if !last.IsError || last.Content != end.Call.Text {
		t.Fatalf("event %q and transcript result %q disagree", end.Call.Text, last.Content)
	}
}

func TestStreamFailureDropsPartialText(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "par"}}, failAt: 1, recvErr: errors.New("connection reset")},
		{chunks: []openai.Chunk{{Text: "whole"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)

	if err := a.Run(context.Background(), "hello"); err == nil {
		t.Fatal("Run succeeded, want a provider error")
	}
	checkInvariants(t, a.messages)
	for _, m := range a.messages {
		if m.Role == openai.RoleAssistant {
			t.Fatalf("partial assistant message kept after a failed step: %+v", m)
		}
	}

	if err := a.Run(context.Background(), "again"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	for _, m := range p.reqs[1].Messages {
		if m.Role == openai.RoleAssistant {
			t.Fatalf("next turn sent the partial generation as history: %+v", m)
		}
	}
}

func TestStreamFailureWithCallKeepsAssistantMessage(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{
		chunks:  []openai.Chunk{{Text: "par"}, {Call: call("c1", "echo", `{"x":"hi"}`)}},
		failAt:  2,
		recvErr: errors.New("connection reset"),
	}}}
	a, _ := newTestAgent(t, p, []tool.Tool{echoTool()}, 5)

	if err := a.Run(context.Background(), "hello"); err == nil {
		t.Fatal("Run succeeded, want a provider error")
	}
	checkInvariants(t, a.messages)
	if !strings.Contains(assistantText(a.messages), "par") {
		t.Fatal("assistant message carrying the assembled call was dropped")
	}

	last := lastResult(a.messages)
	if last.CallID != "c1" || !last.IsError || !strings.Contains(last.Content, "provider error") {
		t.Fatalf("last result = %+v, want c1 closed with the provider error", last)
	}
}

func TestResetDropsHistory(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "hi"}}},
		{chunks: []openai.Chunk{{Text: "again"}}},
	}}
	a, _ := newTestAgent(t, p, nil, 5)

	if err := a.Run(context.Background(), "first"); err != nil {
		t.Fatalf("first run: %v", err)
	}
	a.Reset()
	if err := a.Run(context.Background(), "second"); err != nil {
		t.Fatalf("second run: %v", err)
	}

	msgs := p.reqs[1].Messages
	if len(msgs) != 1 || msgs[0].Role != openai.RoleUser || msgs[0].Text != "second" {
		t.Fatalf("messages = %+v, want only the new user message", msgs)
	}
}

// unboundedTool is a call that waits on a person: it outlives the per-call
// timeout and ends when the run is cancelled.
type unboundedTool struct {
	*fakeTool
	release chan struct{}
}

func (t *unboundedTool) Meta(json.RawMessage) tool.Meta {
	return tool.Meta{Offered: true, Unbounded: true}
}

func (t *unboundedTool) Run(ctx context.Context, _ json.RawMessage) (openai.ToolOutput, error) {
	select {
	case <-t.release:
		return openai.ToolOutput{Text: "- scope: tui"}, nil
	case <-ctx.Done():
		return openai.ToolOutput{}, ctx.Err()
	}
}

func TestAskOutlivesTheToolTimeout(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "ask", `{"questions":[{"question":"Scope?","type":"text"}]}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	ut := &unboundedTool{
		fakeTool: &fakeTool{name: "ask"},
		release:  make(chan struct{}),
	}
	a, _ := newTestAgentTimeout(t, p, []tool.Tool{ut}, 4, time.Millisecond)

	go func() {
		time.Sleep(20 * time.Millisecond)
		close(ut.release)
	}()

	if err := a.Run(context.Background(), "go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := a.messages[2].Results[0].Content; got != "- scope: tui" {
		t.Errorf("result = %q, want the answer", got)
	}
	if a.messages[2].Results[0].IsError {
		t.Error("the answer came back as an error")
	}
}

// The same call failing stuckFailures times in a row earns one system note,
// after the call set it ended, so the model stops repeating it.
func TestRepeatedFailureIsNoted(t *testing.T) {
	steps := make([]fakeStep, 0, 4)
	for i := range 3 {
		args := `{"x":1}`
		if i == 1 {
			args = `{ "x": 1 }` // spacing alone does not make it a new call
		}
		steps = append(steps, fakeStep{chunks: []openai.Chunk{{Call: call(fmt.Sprintf("c%d", i), "fail", args)}}})
	}
	steps = append(steps, fakeStep{chunks: []openai.Chunk{{Text: "done"}}})
	p := &fakeProvider{steps: steps}
	a, _ := newTestAgent(t, p, []tool.Tool{failTool()}, 10)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var notes []string
	for _, m := range a.messages {
		if m.Role == openai.RoleSystem {
			notes = append(notes, m.Text)
		}
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "fail call has now failed 3 times") {
		t.Fatalf("system notes = %q, want one stuck note", notes)
	}
	if last := p.reqs[len(p.reqs)-1].Messages; last[len(last)-1].Role != openai.RoleSystem {
		t.Fatal("the stuck note did not reach the model")
	}
}

// A different call in between starts the count over.
func TestVariedFailuresAreNotNoted(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "fail", `{"x":1}`)}}},
		{chunks: []openai.Chunk{{Call: call("c2", "fail", `{"x":2}`)}}},
		{chunks: []openai.Chunk{{Call: call("c3", "fail", `{"x":1}`)}}},
		{chunks: []openai.Chunk{{Call: call("c4", "fail", `{"x":1}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	a, _ := newTestAgent(t, p, []tool.Tool{failTool()}, 10)

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, m := range a.messages {
		if m.Role == openai.RoleSystem {
			t.Fatalf("unexpected system note %q", m.Text)
		}
	}
}
