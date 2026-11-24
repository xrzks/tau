package agent

import (
	"github.com/xrzks/tau/internal/openai"
)

// EventKind is one of the event kinds the loop emits.
type EventKind string

const (
	// EventText is a chunk of streamed answer text.
	EventText EventKind = "text"
	// EventCall announces a tool call when its Call is marked started, and
	// reports that the call finished when it is not.
	EventCall EventKind = "call"
	// EventNotice carries a harness-facing note about a step, such as a
	// response truncated by the provider's output limit.
	EventNotice EventKind = "notice"
	// EventUsage carries the token accounting of a step the model finished,
	// in Usage, so a front end can say how full the context is.
	EventUsage EventKind = "usage"
	// EventSteer reports that a message the user sent during the run, carried
	// in Text, was just added to the transcript.
	EventSteer EventKind = "steer"
	// EventDone is the last event a run emits, and it carries
	// the terminal error in Err.
	EventDone EventKind = "done"
)

// NoticeKind tags a notice, so a front end can tell the ones it styles apart
// from a plain note.
type NoticeKind string

// NoticeRetry marks a transient provider failure the loop is waiting out
// before it sends the same request again.
const NoticeRetry NoticeKind = "retry"

// Notice is one harness-facing note about a step.
type Notice struct {
	Kind NoticeKind
	Text string
}

// Call is one tool call: the announcement of it, or the news that it finished.
type Call struct {
	Part openai.CallPart
	// Summary is the one-line description of the call, set on the
	// announcement so a front end does not have to decode the call's args.
	Summary string
	// Started marks the announcement.
	Started bool
}

// Event is the only thing the loop emits.
type Event struct {
	Kind EventKind
	// Text is the streamed chunk, set on EventText.
	Text string
	// Call is set on EventCall.
	Call Call
	// Notice is set on EventNotice.
	Notice Notice
	// Usage is set on EventUsage.
	Usage openai.Usage
	// Err is the terminal error, set on EventDone.
	Err error
}

// Events is the loop's single output.
type Events func(Event)
