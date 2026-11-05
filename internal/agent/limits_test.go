package agent

import (
	"testing"
	"time"
)

// tune replaces the bounds a test shrinks. A bound the test does not name keeps
// the default New would have given it.
func tune(a *Agent, o agentOpts) {
	d := defaultOpts()
	if o.maxSteps > 0 {
		d.maxSteps = o.maxSteps
	}
	if o.toolBudget > 0 {
		d.toolBudget = o.toolBudget
	}
	if o.toolTimeout > 0 {
		d.toolTimeout = o.toolTimeout
	}
	if o.maxRetries > 0 {
		d.maxRetries = o.maxRetries
	}
	if o.retryWait > 0 {
		d.retryWait = o.retryWait
	}
	if o.keepMessages > 0 {
		d.keepMessages = o.keepMessages
	}
	if o.compactAtTokens > 0 {
		d.compactAtTokens = o.compactAtTokens
	}
	a.opts = d
}

func TestDefaultOpts(t *testing.T) {
	want := agentOpts{
		maxSteps:     200,
		toolBudget:   65536,
		toolTimeout:  120 * time.Second,
		maxRetries:   3,
		retryWait:    500 * time.Millisecond,
		keepMessages: 8,
	}
	if got := defaultOpts(); got != want {
		t.Fatalf("defaultOpts = %+v, want %+v", got, want)
	}
}

func TestTuneKeepsTheBoundsItDoesNotName(t *testing.T) {
	a := New(Config{})
	tune(a, agentOpts{keepMessages: 2})

	want := defaultOpts()
	want.keepMessages = 2
	if a.opts != want {
		t.Fatalf("opts = %+v, want %+v", a.opts, want)
	}
}
