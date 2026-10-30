package tui

import (
	"strings"
	"time"

	"github.com/xrzks/tau/internal/tool"
)

// transcript is the conversation on screen: its blocks, the streamed text not
// yet released into them, and the cache that joins the blocks into viewport
// lines. Every mutation invalidates that cache itself, so no caller has to
// remember it exists.
type transcript struct {
	blocks []block
	cache  transcriptCache

	// pending collects streamed deltas until the next flush; flushArmed says a
	// flush is already scheduled.
	pending    strings.Builder
	flushArmed bool
}

// maxBlocks bounds the number of retained blocks, not their byte size. The
// alt screen has no scrollback, and the oldest blocks are the least likely to
// be read again, so they are dropped. Individual replies remain untruncated.
const maxBlocks = 500

// add appends a block and bounds the transcript.
func (t *transcript) add(b block) {
	t.blocks = append(t.blocks, b)
	if drop := len(t.blocks) - maxBlocks; drop > 0 {
		n := copy(t.blocks, t.blocks[drop:])
		clear(t.blocks[n:]) // Release discarded text.
		t.blocks = t.blocks[:n]
	}
	t.invalidate()
}

// reset starts a new conversation.
func (t *transcript) reset() {
	t.blocks = nil
	t.cache = transcriptCache{}
}

// invalidate marks the joined lines stale; the next render rebuilds them.
func (t *transcript) invalidate() {
	t.cache.dirty = true
}

// finishCall applies a finished call to the block its start created. Blocks are
// paired by call id, not by position: closeCalls emits a start and an end for
// calls that never ran, so starts and ends do not alternate. res is the zero
// Result when the session does not show output, which leaves the call with its
// failure marker alone.
func (t *transcript) finishCall(id string, isErr bool, res tool.Result, dur time.Duration) {
	i := t.lastCallFor(id)
	if i < 0 {
		return
	}

	b := &t.blocks[i]
	b.failed = isErr
	if res.Meta != "" {
		b.meta = res.Meta
		// A call that returns in an instant has no duration worth reading, and
		// "0s" next to every fast tool is noise.
		if dur >= 100*time.Millisecond {
			b.meta += " · " + dur.Round(100*time.Millisecond).String()
		}
		b.preview = strings.Join(res.Preview, "\n")
		b.more = res.More
		// The result's own rows, not the raw text: a tab or a carriage return
		// has no cell width but the terminal acts on it, so a row measured from
		// the raw text can be wider on screen than the pane it has to fit.
		b.output = strings.Join(res.Lines, "\n")
	}
	t.invalidate()
}

// lastCallFor is the newest call block with this id, or the newest call at all
// when the result carries no id.
func (t *transcript) lastCallFor(id string) int {
	for i := len(t.blocks) - 1; i >= 0; i-- {
		b := &t.blocks[i]
		if b.kind != blockToolCall {
			continue
		}
		if id == "" || b.id == id {
			return i
		}
	}

	return -1
}

// lastResult is the newest call carrying output, which is what ctrl+o reveals.
func (t *transcript) lastResult() int {
	for i := len(t.blocks) - 1; i >= 0; i-- {
		if b := &t.blocks[i]; b.kind == blockToolCall && b.meta != "" {
			return i
		}
	}

	return -1
}

// lastToolName is the newest tool call's name, for the busy indicator.
func (t *transcript) lastToolName() string {
	for i := len(t.blocks) - 1; i >= 0; i-- {
		if t.blocks[i].kind == blockToolCall {
			return t.blocks[i].name
		}
	}

	return ""
}

// queue collects a streamed delta and reports whether the flush timer must be
// armed. An outstanding timer serves the next batch too.
func (t *transcript) queue(text string) bool {
	if text == "" {
		return false
	}
	t.pending.WriteString(text)
	if t.flushArmed {
		return false
	}
	t.flushArmed = true

	return true
}

// flush releases queued text into the transcript.
func (t *transcript) flush() {
	if t.pending.Len() == 0 {
		return
	}
	text := t.pending.String()
	t.pending.Reset()
	t.appendText(text)
}

// flushTick releases a batch and retires the timer that scheduled it.
func (t *transcript) flushTick() {
	t.flushArmed = false
	t.flush()
}

// complete releases the last batch as final text and invalidates the joined
// lines, so the reply is re-rendered as Markdown rather than the literal text
// it streamed as.
func (t *transcript) complete() {
	t.flush()
	t.invalidate()
}

// appendText extends the reply in progress, or starts a new one when the last
// block is something else.
func (t *transcript) appendText(text string) {
	if text == "" {
		return
	}
	if n := len(t.blocks); n > 0 && t.blocks[n-1].kind == blockAssistantText {
		t.blocks[n-1].text += text
		t.invalidate()
		return
	}
	t.add(block{kind: blockAssistantText, text: text})
}
