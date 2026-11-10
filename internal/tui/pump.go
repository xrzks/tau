package tui

import (
	"sync"

	"github.com/xrzks/tau/internal/agent"
)

// eventPump forwards the agent's events to the program from its own goroutine.
// The agent emits some events synchronously, from inside Update — a reset and a
// config change — and a Program.Send from there would block the event loop that
// has to read the message. A goroutine owns the send instead, and the queue
// keeps the order the agent emitted in.
type eventPump struct {
	mu      sync.Mutex
	pending []agent.Event
	wake    chan struct{}
}

func newEventPump() *eventPump {
	return &eventPump{wake: make(chan struct{}, 1)}
}

// push queues one event. It never blocks, so an emitter inside Update cannot
// stall the loop.
func (p *eventPump) push(e agent.Event) {
	p.mu.Lock()
	p.pending = append(p.pending, e)
	p.mu.Unlock()

	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// run forwards queued events to send until done is closed.
func (p *eventPump) run(done <-chan struct{}, send func(agent.Event)) {
	for {
		select {
		case <-done:
			return
		case <-p.wake:
		}
		for {
			e, ok := p.pop()
			if !ok {
				break
			}
			select {
			case <-done:
				return
			default:
				send(e)
			}
		}
	}
}

// pop removes the oldest event.
func (p *eventPump) pop() (agent.Event, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.pending) == 0 {
		return agent.Event{}, false
	}
	e := p.pending[0]
	p.pending = p.pending[1:]
	if len(p.pending) == 0 {
		p.pending = nil
	}

	return e, true
}
