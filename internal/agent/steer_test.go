package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// A message sent while calls run waits until the whole call set is answered,
// so the model reads it right after the results and before its next step.
func TestSteerWaitsForEveryResultOfTheStep(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "steer", `{}`)}, {Call: call("c2", "echo", `{"x":"b"}`)}}},
		{chunks: []openai.Chunk{{Text: "done"}}},
	}}
	var a *Agent
	steerer := &fakeTool{name: "steer", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		a.Steer("also check b")

		return openai.ToolOutput{Text: "a"}, nil
	}}
	a, events := newTestAgent(t, p, []tool.Tool{steerer, echoTool()}, 5)

	if err := a.Run(context.Background(), "check a"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkInvariants(t, a.messages)

	sent := p.reqs[1].Messages
	last := sent[len(sent)-1]
	if last.Role != openai.RoleUser || last.Text != "also check b" {
		t.Fatalf("second request ends with %+v, want the steered message", last)
	}
	if prev := sent[len(sent)-2]; prev.Role != openai.RoleTool || prev.Results[0].CallID != "c2" {
		t.Fatalf("steered message follows %+v, want the last result", prev)
	}

	steer := slices.IndexFunc(*events, func(e Event) bool { return e.Kind == EventSteer })
	lastCall := -1
	for i, e := range *events {
		if e.Kind == EventCall && !e.Call.Started {
			lastCall = i
		}
	}
	if steer < 0 || (*events)[steer].Text != "also check b" || steer < lastCall {
		t.Fatalf("steer event at %d after last result at %d, want one after it", steer, lastCall)
	}
}

// A message sent while the final answer streams keeps the run going, so the
// model answers it without the user starting another turn.
func TestSteerDuringTheAnswerContinuesTheRun(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Text: "first"}}},
		{chunks: []openai.Chunk{{Text: "second"}}},
	}}
	a, events := newTestAgent(t, p, nil, 5)
	front := a.cfg.Events
	steered := false
	a.cfg.Events = func(e Event) {
		front(e)
		if e.Kind == EventText && !steered {
			steered = true
			a.Steer("and more")
		}
	}

	if err := a.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	checkInvariants(t, a.messages)

	if len(p.reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(p.reqs))
	}
	sent := p.reqs[1].Messages
	if last := sent[len(sent)-1]; last.Role != openai.RoleUser || last.Text != "and more" {
		t.Fatalf("second request ends with %+v, want the steered message", last)
	}
	if got := a.Unsteer(); got != nil {
		t.Fatalf("Unsteer = %q, want nothing left", got)
	}
	if n := len(*events); (*events)[n-1].Kind != EventDone {
		t.Fatal("run did not end with Done")
	}
}

// An interrupted run never adds what was queued, so the front end can hand it
// back instead of the model acting on it later.
func TestInterruptLeavesSteeredTextQueued(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "steer", `{}`)}}},
	}}
	var a *Agent
	steerer := &fakeTool{name: "steer", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		a.Steer("never read")
		cancel()

		return openai.ToolOutput{Text: "a"}, nil
	}}
	a, _ = newTestAgent(t, p, []tool.Tool{steerer}, 5)

	if err := a.Run(ctx, "go"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
	checkInvariants(t, a.messages)
	for _, m := range a.messages {
		if m.Role == openai.RoleUser && m.Text == "never read" {
			t.Fatal("interrupted run added the steered message")
		}
	}
	if got := a.Unsteer(); !slices.Equal(got, []string{"never read"}) {
		t.Fatalf("Unsteer = %q, want the queued message", got)
	}
}

// A message steered into the last step's calls has no request left to carry
// it, so it stays queued for the front end instead of being recorded unread.
func TestSteerAtTheStepLimitStaysQueued(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{chunks: []openai.Chunk{{Call: call("c1", "steer", `{}`)}}},
	}}
	var a *Agent
	steerer := &fakeTool{name: "steer", run: func(context.Context, json.RawMessage) (openai.ToolOutput, error) {
		a.Steer("too late")

		return openai.ToolOutput{Text: "a"}, nil
	}}
	a, _ = newTestAgent(t, p, []tool.Tool{steerer}, 1)

	if err := a.Run(context.Background(), "go"); !errors.Is(err, ErrStepLimit) {
		t.Fatalf("Run error = %v, want ErrStepLimit", err)
	}
	for _, m := range a.messages {
		if m.Role == openai.RoleUser && m.Text == "too late" {
			t.Fatal("the steered message was recorded without being sent")
		}
	}
	if got := a.Unsteer(); !slices.Equal(got, []string{"too late"}) {
		t.Fatalf("Unsteer = %q, want the queued message", got)
	}
}
