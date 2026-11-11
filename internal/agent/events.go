package agent

import (
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// EventKind is one of the event kinds the loop emits.
type EventKind string

const (
	// EventText is a chunk of streamed answer text.
	EventText EventKind = "text"
	// EventCall announces a tool call when its Call is marked started, and
	// reports the call's result when it is not.
	EventCall EventKind = "call"
	// EventNotice carries a harness-facing note about a step, such as a
	// response truncated by the provider's output limit.
	EventNotice EventKind = "notice"
	// EventUsage is the token accounting a provider reports once per step.
	EventUsage EventKind = "usage"
	// EventSteer reports that a message the user sent during the run, carried
	// in Text, was just added to the transcript.
	EventSteer EventKind = "steer"
	// EventDone is the last event a run or a compaction emits, and it carries
	// the terminal error in Err.
	EventDone EventKind = "done"
	// EventMessage, EventNew and EventConfig carry the transcript's own facts:
	// one message the loop added, a new conversation boundary, and a runtime
	// configuration change. Only a Recorder receives them; a front end draws
	// the streamed events instead.
	EventMessage EventKind = "message"
	EventNew     EventKind = "new"
	EventConfig  EventKind = "config"
)

// NoticeKind tags a notice, so a front end can tell the ones it styles apart
// from a plain note.
type NoticeKind string

const (
	// NoticeRetry marks a transient provider failure the loop is waiting out
	// before it sends the same request again.
	NoticeRetry NoticeKind = "retry"
	// NoticeCompacted marks a rewritten transcript.
	NoticeCompacted NoticeKind = "compacted"
	// NoticeInfo marks a note about how the session runs rather than a step
	// that failed, such as the project guidance a turn brought in.
	NoticeInfo NoticeKind = "info"
)

// Notice is one harness-facing note about a step.
type Notice struct {
	Kind NoticeKind
	Text string
	// Compaction is the rewrite a NoticeCompacted announces.
	Compaction Compaction
}

// Call is one tool call: the announcement of it, or its result.
type Call struct {
	Part openai.CallPart
	// Summary is the one-line description of the call, set on the
	// announcement so a front end does not have to decode the call's args.
	Summary string
	// Started marks the announcement; without it the call carries its result.
	Started bool
	// Text is the call's raw output, which Present condenses into Result.
	Text string
	// Result is the outcome Present derived from Text.
	Result tool.Result
	// IsError marks a call whose tool failed.
	IsError bool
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
	// Usage is set on EventUsage, which a provider reports once per step.
	Usage *openai.Usage
	// Err is the terminal error, set on EventDone.
	Err error
	// Message is set on EventMessage.
	Message *openai.Message
	// Config is set on EventConfig.
	Config *SessionConfig
}

// Events is the loop's single output.
type Events func(Event)
