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

// printer prints into the scrollback from its own goroutine. Program.Println
// blocks until the event loop takes the line, so it cannot be called from
// Update, and a tea.Println command per line would let two lines race: one
// goroutine sending them in the order Update queued them keeps the question
// ahead of its answer. Quitting goes through the same queue, so nothing queued
// before it is lost.
type printer struct {
	mu      sync.Mutex
	pending []string
	quitAt  int // pending entries to print before quitting; -1 means stay
	wake    chan struct{}
}

func newPrinter() *printer {
	return &printer{quitAt: -1, wake: make(chan struct{}, 1)}
}

// push queues one block of lines.
func (p *printer) push(text string) {
	p.mu.Lock()
	p.pending = append(p.pending, text)
	p.mu.Unlock()
	p.signal()
}

// quit asks the printer to quit once what is queued now is printed.
func (p *printer) quit() {
	p.mu.Lock()
	if p.quitAt < 0 {
		p.quitAt = len(p.pending)
	}
	p.mu.Unlock()
	p.signal()
}

func (p *printer) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// run prints queued blocks with println and calls quit when asked to, until
// done is closed.
func (p *printer) run(done <-chan struct{}, println func(...any), quit func()) {
	for {
		select {
		case <-done:
			return
		case <-p.wake:
		}
		for {
			text, ok, stop := p.pop()
			if stop {
				quit()

				return
			}
			if !ok {
				break
			}
			select {
			case <-done:
				return
			default:
				println(text)
			}
		}
	}
}

// pop removes the oldest block, or reports that it is time to quit.
func (p *printer) pop() (text string, ok, stop bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.quitAt == 0 {
		return "", false, true
	}
	if len(p.pending) == 0 {
		return "", false, false
	}
	text = p.pending[0]
	p.pending = p.pending[1:]
	if p.quitAt > 0 {
		p.quitAt--
	}

	return text, true, false
}
