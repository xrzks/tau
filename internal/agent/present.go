package agent

import "github.com/xrzks/tau/internal/openai"

// Sink is one front end's view of a run. Event.Present routes an event into
// it, so a front end implements a sink instead of switching on event kinds.
type Sink interface {
	Text(text string)
	Call(c Call)
	Notice(n Notice)
	// Usage is the token accounting of a step the model finished.
	Usage(u openai.Usage)
	// Steer is a message the user sent during the run, at the point the model
	// reads it.
	Steer(text string)
	Done(err error)
}

// Present routes one event to s.
func (e Event) Present(s Sink) {
	switch e.Kind {
	case EventText:
		s.Text(e.Text)
	case EventCall:
		s.Call(e.Call)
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
