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
	// EventRetry marks a transient provider failure the loop is waiting out before it
	// sends the same request again.
	EventRetry EventKind = "retry"
	// EventCompacted marks a rewritten transcript.
	EventCompacted EventKind = "compacted"
)

// Event is the only thing the loop emits.
type Event struct {
	Kind EventKind
	Text string
	// Call is set on EventCallStart and EventCallEnd.
	Call *core.CallPart
	Err  error
	// IsError marks an EventCallEnd whose tool call failed.
	IsError bool
	// Usage is set on EventUsage, which a provider reports once per step.
	Usage *core.Usage
	// Compaction is set on EventCompacted, and on EventError when a compaction
	// failed: the Compaction is then empty.
	Compaction *Compaction
}

// Events is the loop's single output.
type Events func(Event)
