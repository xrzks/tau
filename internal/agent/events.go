package agent

import "github.com/xrzks/tau/internal/core"

// EventKind is one of the event kinds the loop emits.
type EventKind string

const (
	EventTextDelta EventKind = "text_delta"
	EventCallStart EventKind = "call_start"
	EventCallEnd   EventKind = "call_end"
	EventUsage     EventKind = "usage"
	EventError     EventKind = "error"
	// EventCompacted marks a rewritten transcript. It fires whether the
	// compaction was automatic, a recovery from a rejection, or /compact.
	EventCompacted EventKind = "compacted"
)

// Event is the only thing the loop emits.
type Event struct {
	Kind EventKind
	Text string
	// Call is set on EventCallStart and EventCallEnd. It carries the call, not
	// just its arguments, so a sink can pair a result with its call by id:
	// closeCalls emits a start and an end for calls that never ran, so starts
	// and ends do not alternate and ordering alone is not enough.
	Call *core.CallPart
	Err  error
	// IsError marks an EventCallEnd whose tool call failed. Text then holds
	// the error result the model received.
	IsError bool
	// Usage is set on EventUsage, which a provider reports once per step. In
	// counts the whole prompt for that step, so the values are not additive.
	Usage *core.Usage
	// Compaction is set on EventCompacted, and on EventError when a compaction
	// failed: the Compaction is then empty.
	Compaction *Compaction
}

// Events is the loop's single output. It is called synchronously from the run
// goroutine, so a sink that blocks stalls the run.
type Events func(Event)
