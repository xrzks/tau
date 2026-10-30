package agent

import "github.com/xrzks/tau/internal/core"

// EventKind is one of the event kinds the loop emits.
type EventKind string

const (
	EventTextDelta EventKind = "text_delta"
	EventCallStart EventKind = "call_start"
	EventCallEnd   EventKind = "call_end"
	EventUsage     EventKind = "usage"
	// EventRetry marks a transient provider failure the loop is waiting out before it
	// sends the same request again.
	EventRetry EventKind = "retry"
	// EventCompacted marks a rewritten transcript.
	EventCompacted EventKind = "compacted"
	// EventNotice carries a harness-facing note about a step, such as a
	// response truncated by the provider's output limit.
	EventNotice EventKind = "notice"
	// EventDone is the last event a run or a compaction emits, and it carries
	// the terminal error in Err.
	EventDone EventKind = "done"
)

// Event is the only thing the loop emits.
type Event struct {
	Kind EventKind
	Text string
	// Call is set on EventCallStart and EventCallEnd.
	Call *core.CallPart
	// Summary is the one-line description of the call, set on EventCallStart so
	// a front end does not have to decode the call's args.
	Summary string
	// Err is the terminal error, set on EventDone.
	Err error
	// IsError marks an EventCallEnd whose tool call failed.
	IsError bool
	// Usage is set on EventUsage, which a provider reports once per step.
	Usage *core.Usage
	// Compaction is set on EventCompacted.
	Compaction *Compaction
}

// Events is the loop's single output.
type Events func(Event)
