package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// rateLimited is what a provider returns for a 429 with a Retry-After hint.
func rateLimited(after time.Duration) error {
	return fmt.Errorf("provider: %w", &openai.TransientError{
		Err:        errors.New("provider: 429: slow down"),
		RetryAfter: after,
	})
}

func newRetryAgent(t *testing.T, p *fakeProvider, maxSteps int) (*Agent, *[]Event) {
	t.Helper()

	a, events := newTestAgent(t, p, []tool.Tool{echoTool()}, maxSteps)
	tune(a, agentOpts{maxRetries: 2, retryWait: time.Millisecond})

	return a, events
}

func TestTransientFailureIsRetriedWithoutSpendingAStep(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: rateLimited(0)},
		{chunks: []openai.Chunk{{Text: "ok"}}},
	}}
	// One step of budget: the retry must happen inside it.
	a, events := newRetryAgent(t, p, 1)

	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(p.reqs) != 2 {
		t.Fatalf("requests = %d, want the failed attempt and its retry", len(p.reqs))
	}
	if !retryNoticed(*events) {
		t.Fatalf("events = %+v, want a retry notice", *events)
	}
	if assistantText(a.messages) != "ok" {
		t.Fatalf("assistant text = %q, want ok", assistantText(a.messages))
	}
}

func TestTransientFailureGivesUpAfterMaxRetries(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: rateLimited(0)},
		{streamErr: rateLimited(0)},
		{streamErr: rateLimited(0)},
		{streamErr: rateLimited(0)},
	}}
	a, _ := newRetryAgent(t, p, 5)

	err := a.Run(context.Background(), "hi")
	if err == nil {
		t.Fatal("Run succeeded, want the provider error")
	}
	if _, ok := transient(err); !ok {
		t.Fatalf("Run = %v, want the transient error", err)
	}
	if len(p.reqs) != a.opts.maxRetries+1 {
		t.Fatalf("requests = %d, want %d", len(p.reqs), a.opts.maxRetries+1)
	}
}

func TestNonTransientFailureIsNotRetried(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{streamErr: errors.New("provider: 401: bad key")}}}
	a, events := newRetryAgent(t, p, 5)

	if err := a.Run(context.Background(), "hi"); err == nil {
		t.Fatal("Run succeeded, want the provider error")
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want none after a non-transient failure", len(p.reqs))
	}
	if retryNoticed(*events) {
		t.Fatalf("events = %+v, want no retry notice", *events)
	}
}

func TestTransientFailureAfterTextIsNotRetried(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{{
		chunks:  []openai.Chunk{{Text: "par"}},
		failAt:  1,
		recvErr: &openai.TransientError{Err: errors.New("connection reset")},
	}}}
	a, _ := newRetryAgent(t, p, 5)

	if err := a.Run(context.Background(), "hi"); err == nil {
		t.Fatal("Run succeeded, want the provider error")
	}
	// Retrying would repeat text the user already saw.
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want no retry after the stream produced text", len(p.reqs))
	}
}

func TestRetryStopsWhenTheRunIsCancelled(t *testing.T) {
	p := &fakeProvider{steps: []fakeStep{
		{streamErr: rateLimited(time.Hour)},
		{chunks: []openai.Chunk{{Text: "ok"}}},
	}}
	a, _ := newRetryAgent(t, p, 5)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(20*time.Millisecond, cancel)

	start := time.Now()
	err := a.Run(ctx, "hi")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("Run took %s, want the pause cut short by the cancel", elapsed)
	}
	if len(p.reqs) != 1 {
		t.Fatalf("requests = %d, want no request after the cancel", len(p.reqs))
	}
}

func TestRetryWait(t *testing.T) {
	if got := retryWait(time.Second, 2, 5*time.Second); got != 5*time.Second {
		t.Fatalf("retryWait with a hint = %s, want 5s", got)
	}
	if got := retryWait(time.Second, 0, time.Hour); got != maxRetryWait {
		t.Fatalf("retryWait caps a hint at %s, got %s", maxRetryWait, got)
	}

	for attempt := 0; attempt < 4; attempt++ {
		step := time.Second << attempt
		for i := 0; i < 100; i++ {
			got := retryWait(time.Second, attempt, 0)
			if got < step/2 || got > step {
				t.Fatalf("retryWait(attempt %d) = %s, want within [%s, %s]", attempt, got, step/2, step)
			}
		}
	}
}

func retryNoticed(events []Event) bool {
	for _, e := range events {
		if e.Kind == EventNotice && e.Notice.Kind == NoticeRetry && strings.Contains(e.Notice.Text, "retrying in") {
			return true
		}
	}

	return false
}
