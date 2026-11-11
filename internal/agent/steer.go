package agent

import (
	"sync"

	"github.com/xrzks/tau/internal/openai"
)

// steering holds the messages the user sent while a run was going. It is the
// one piece of the agent another goroutine touches during a run.
type steering struct {
	mu      sync.Mutex
	pending []string
}

// Steer queues text the user sent during a run. The loop adds it as a user
// message once the current step's calls are all answered, so a call and its
// results stay together, and the model reads it before its next step. It is
// safe to call from any goroutine.
func (a *Agent) Steer(text string) {
	a.steer.mu.Lock()
	defer a.steer.mu.Unlock()

	a.steer.pending = append(a.steer.pending, text)
}

// Unsteer removes and returns the queued text no run has added yet, so a front
// end can hand back what a finished or interrupted run never read.
func (a *Agent) Unsteer() []string {
	a.steer.mu.Lock()
	defer a.steer.mu.Unlock()

	pending := a.steer.pending
	a.steer.pending = nil

	return pending
}

// takeSteered adds every queued message to the transcript, oldest first, and
// reports whether there was one.
func (a *Agent) takeSteered() bool {
	pending := a.Unsteer()
	for _, text := range pending {
		a.append(openai.Message{Role: openai.RoleUser, Text: text})
		a.emit(Event{Kind: EventSteer, Text: text})
	}

	return len(pending) > 0
}
