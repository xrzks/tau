package agent

import "github.com/xrzks/tau/internal/core"

// EventKind is one of the event kinds the loop emits (D4).
type EventKind string

const (
	EventTextDelta EventKind = "text_delta"
	EventCallStart EventKind = "call_start"
	EventCallEnd   EventKind = "call_end"
	EventUsage     EventKind = "usage"
	EventError     EventKind = "error"
)

// Event is the only thing the loop emits.
type Event struct {
	Kind EventKind
	Text string
	Call *core.CallPart
	Err  error
	// IsError marks an EventCallEnd whose tool call failed. Text then holds
	// the error result the model received.
	IsError bool
	// Usage is set on EventUsage, which a provider reports once per step. In
	// counts the whole prompt for that step, so the values are not additive.
	Usage *core.Usage
}

// Events is the loop's single output. It is called synchronously from the run
// goroutine, so a sink that blocks stalls the run.
type Events func(Event)
