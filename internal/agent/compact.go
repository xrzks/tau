package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/xrzks/tau/internal/core"
	"github.com/xrzks/tau/internal/tool"
)

// ErrNothingToCompact means the transcript holds nothing a compaction may
// drop: it is short enough already, or every cut it could take would separate
// an assistant call from its result.
var ErrNothingToCompact = errors.New("nothing to compact")

// Compaction defaults. The budget is the provider's context window in tokens;
// the trigger is the fraction of it that compacts before the next request, so
// the provider's own rejection stays the exception rather than the mechanism.
const (
	DefaultContextBudget = 128_000
	DefaultKeepMessages  = 8
	compactNumerator     = 3
	compactDenominator   = 4

	// maxContextRetries is how often one step is re-streamed after the provider
	// rejected the prompt. One is enough: the retry either fits or the summary
	// bought nothing, and a second attempt would only cost another request.
	maxContextRetries = 1

	// maxSummaryInput caps the characters one summarization request receives. A
	// larger head is folded in windows, so the summarizer never runs into the
	// limit it was called to relieve.
	maxSummaryInput    = 120_000
	summaryTextLimit   = 2_000
	summaryResultLimit = 500
	summaryArgsLimit   = 300
)

// summarySystem instructs the summarizer. It has to survive repeated
// compactions, hence the instruction to merge an earlier summary rather than
// repeat it: the second compaction summarizes the first one's output.
const summarySystem = `You summarize a conversation between a user and a coding agent so the agent can carry on with less context. Keep the user's goals and constraints, the decisions made and why, files and paths read or changed, commands run and their outcomes, failing tests and open errors, and work still pending. If the transcript starts with an earlier summary, merge its facts into yours instead of repeating them. Drop pleasantries, repeated tool output, and anything the transcript does not say. Reply with the summary alone.`

// Compaction reports what one compaction did. Before is the prompt size the
// provider last reported, or zero when it never reported one.
type Compaction struct {
	Removed int
	Kept    int
	Before  int
}

// Compact summarizes the older part of the transcript and keeps the recent
// messages verbatim, so a long session continues in the same conversation
// instead of ending at the context limit. It is atomic: a failed summary leaves
// the transcript exactly as it was. Errors are reported as an event too,
// because the caller is a command with nowhere else to show them.
func (a *Agent) Compact(ctx context.Context) (Compaction, error) {
	c, err := a.compact(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		a.emit(Event{Kind: EventError, Err: err})
	}

	return c, err
}

// compact is Compact without the reporting, so the run loop can compact as a
// best effort and carry on when it fails.
func (a *Agent) compact(ctx context.Context) (Compaction, error) {
	cut, ok := cutIndex(a.messages, a.cfg.KeepMessages)
	if !ok {
		return Compaction{}, ErrNothingToCompact
	}

	summary, err := a.summarise(ctx, a.messages[:cut])
	if err != nil {
		return Compaction{}, err
	}

	c := Compaction{Removed: cut, Kept: len(a.messages) - cut, Before: a.promptTokens}
	next := make([]core.Message, 0, c.Kept+1)
	next = append(next, core.Message{Role: core.RoleSystem, Text: summaryNote(summary, c.Removed)})
	next = append(next, a.messages[cut:]...)
	a.messages = next
	// The size the provider last reported described the prompt that just went
	// away, so the next step's report is the first one worth acting on.
	a.promptTokens = 0

	if a.cfg.Session != nil {
		if err := a.cfg.Session.RecordCompaction(SessionCompaction{Removed: c.Removed, Kept: c.Kept}); err != nil && a.cfg.Log != nil {
			a.cfg.Log.Printf("session: %v", err)
		}
	}
	a.emit(Event{Kind: EventCompacted, Compaction: &c})

	return c, nil
}

// cutIndex picks where a compaction may split the transcript, and reports false
// when it may not split it at all. The cut lands on a user message at or before
// the point that keeps keep messages: a user message starts a turn, so the kept
// tail never opens with an assistant half-answer, and callsPaired is what stops
// a cut from landing between an assistant call and its result.
func cutIndex(msgs []core.Message, keep int) (int, bool) {
	for i := len(msgs) - keep; i > 0; i-- {
		if msgs[i].Role == core.RoleUser && callsPaired(msgs[:i]) {
			return i, true
		}
	}

	return 0, false
}

// callsPaired reports whether every call in msgs got its result inside msgs. The
// transcript as a whole holds that property (invariant 5), so checking the part
// that stays behind is what makes a cut safe.
func callsPaired(msgs []core.Message) bool {
	open := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		for _, c := range m.Calls {
			open[c.ID] = true
		}
		for _, r := range m.Results {
			delete(open, r.CallID)
		}
	}

	return len(open) == 0
}

// summaryNote is how the model meets a compaction. It is a system message: the
// text is the harness's, neither the user's words nor the model's own, and the
// next real turn must not read as a second consecutive user message.
func summaryNote(summary string, removed int) string {
	return fmt.Sprintf("Summary of the %d messages compacted to make room (tau wrote this; the messages themselves are gone):\n\n%s", removed, summary)
}

// summarise folds the head into one summary. A head too large for a single
// request is folded in windows, each one updating the summary before it.
func (a *Agent) summarise(ctx context.Context, head []core.Message) (string, error) {
	var summary string

	for _, window := range summaryWindows(head, maxSummaryInput) {
		text, err := a.summariseWindow(ctx, summary, window)
		if err != nil {
			return "", err
		}
		summary = text
	}

	return summary, nil
}

// summariseWindow asks for one summary, given what the earlier windows already
// produced.
func (a *Agent) summariseWindow(ctx context.Context, before, window string) (string, error) {
	var b strings.Builder
	if before != "" {
		b.WriteString("Summary so far:\n\n")
		b.WriteString(before)
		b.WriteString("\n\nContinue it with the next part of the transcript.\n\n")
	}
	b.WriteString("Transcript:\n\n")
	b.WriteString(window)

	summary, err := a.collect(ctx, core.Request{
		Model:    a.cfg.Model,
		System:   summarySystem,
		Messages: []core.Message{{Role: core.RoleUser, Text: b.String()}},
		// Summarizing is not a reasoning task, and a tool-calling summarizer
		// could loop. Both are pinned here rather than inherited from the
		// session.
		ReasoningEffort: "low",
	})
	if err != nil {
		return "", fmt.Errorf("summarize: %w", err)
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return "", errors.New("summarize: the model returned no summary")
	}

	return summary, nil
}

// summaryWindows renders the head for the summarizer in chunks of at most max
// characters, split between messages so no message is cut in half.
func summaryWindows(msgs []core.Message, max int) []string {
	var (
		windows []string
		cur     strings.Builder
	)

	for _, m := range msgs {
		line := renderForSummary(m)
		if line == "" {
			continue
		}
		if cur.Len() > 0 && cur.Len()+len(line) > max {
			windows = append(windows, cur.String())
			cur.Reset()
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
	}
	if cur.Len() > 0 {
		windows = append(windows, cur.String())
	}

	return windows
}

// renderForSummary is one message as the summarizer reads it. Every part is
// capped: the point is to keep what happened and what was decided, not to hand
// the summarizer the same wall of output that filled the context.
func renderForSummary(m core.Message) string {
	var b strings.Builder

	switch m.Role {
	case core.RoleUser:
		fmt.Fprintf(&b, "user: %s", clip(m.Text, summaryTextLimit))

	case core.RoleAssistant:
		if m.Text != "" {
			fmt.Fprintf(&b, "assistant: %s", clip(m.Text, summaryTextLimit))
		}
		for _, c := range m.Calls {
			fmt.Fprintf(&b, "\n  call %s %s %s", c.Name, c.ID, clip(string(c.Args), summaryArgsLimit))
		}

	case core.RoleSystem:
		fmt.Fprintf(&b, "note: %s", clip(m.Text, summaryTextLimit))

	case core.RoleTool:
		for _, r := range m.Results {
			out, _ := tool.Truncate(r.Content, summaryResultLimit, r.IsError)
			kind := "result"
			if r.IsError {
				kind = "error"
			}
			fmt.Fprintf(&b, "  %s %s: %s", kind, r.CallID, out)
		}
	}

	return strings.TrimSpace(b.String())
}

// clip shortens text to n bytes, marking the cut so the summarizer knows
// something is missing.
func clip(text string, n int) string {
	if len(text) <= n {
		return text
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}

	return text[:cut] + "…"
}
