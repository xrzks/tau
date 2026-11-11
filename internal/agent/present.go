package agent

import (
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

// Sink is one front end's view of a run: the forms it draws. Event.Present
// resolves an event into them once, so a front end decides where the forms go,
// not what they say.
type Sink interface {
	Text(text string)
	Call(c Call)
	Notice(n Notice)
	Usage(usage *openai.Usage)
	// Steer is a message the user sent during the run, at the point the model
	// reads it.
	Steer(text string)
	Done(err error)
}

// Recorder is a transcript's view of a run: the facts a front end never draws.
type Recorder interface {
	Message(m openai.Message)
	New()
	Config(c SessionConfig)
	Compacted(c Compaction)
}

// Present routes one event to s. It is the only switch over the kinds a front
// end sees, so a front end implements a sink instead of repeating it.
func (e Event) Present(s Sink) {
	switch e.Kind {
	case EventText:
		s.Text(e.Text)
	case EventCall:
		c := e.Call
		// A result reaches the sink with its status and rows already resolved,
		// so a front end never summarises a result a second time.
		if !c.Started {
			c.Result = tool.Summarise(c.Part.Name, c.Text, c.IsError)
		}
		s.Call(c)
	case EventNotice:
		s.Notice(e.Notice)
	case EventUsage:
		s.Usage(e.Usage)
	case EventSteer:
		s.Steer(e.Text)
	case EventDone:
		s.Done(e.Err)
	}
}

// Record routes one transcript fact to r. A compaction is the one notice a
// transcript keeps: the summary replaces the messages the transcript holds.
func (e Event) Record(r Recorder) {
	switch e.Kind {
	case EventMessage:
		if e.Message != nil {
			r.Message(*e.Message)
		}
	case EventNew:
		r.New()
	case EventConfig:
		if e.Config != nil {
			r.Config(*e.Config)
		}
	case EventNotice:
		if e.Notice.Kind == NoticeCompacted {
			r.Compacted(e.Notice.Compaction)
		}
	}
}
