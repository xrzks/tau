package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/xrzks/tau/internal/openai"
)

// ErrNothingToCompact means /compact found no conversation to summarize.
var ErrNothingToCompact = errors.New("nothing to compact yet")

// errNoSummary means the model answered a compaction with no text.
var errNoSummary = errors.New("compact: the model returned no summary; the conversation is unchanged")

// CompactNote opens a compacted conversation: the user's side of it, ahead of
// the summary the model wrote. It tells the model what the summary stands for
// and that the tool results behind it are gone, and a front end that finds it
// in a history shows the boundary it is rather than a question.
const CompactNote = "[compact] The conversation so far was compacted at my request. " +
	"Your next message is the summary it continues from. The tool results " +
	"before it are gone: re-read files or rerun commands when you need them."

// compactPrompt asks for the summary that replaces the conversation.
const compactPrompt = `Summarize this conversation for a fresh context that continues from your summary alone: every message above will be dropped. Cover:

- the user's goal and what they asked for, in their words where it matters;
- the decisions made, and why;
- the files read, created or changed, with their paths, and what changed;
- the commands run and the results that still matter;
- what is unfinished: open questions, problems and the next step.

Be specific and brief: keep names, paths, numbers and error messages exact, and leave out what no longer matters. Write the summary only, with no preamble, and do not call tools.`

// HasConversation reports whether there is a conversation to compact or
// start over from. Call it between runs only.
func (a *Agent) HasConversation() bool {
	return len(a.messages) > 0
}

// Compact asks the model, without tools, to summarize the conversation so far,
// steered by focus when it is not empty, and replaces the history with that
// summary, so the next Run continues from it. The transcript records the
// boundary. A failure leaves the conversation as it was. Like Run, it ends
// with a Done event; it does not bracket a turn, since it changes no files.
func (a *Agent) Compact(ctx context.Context, focus string) error {
	err := a.compact(ctx, strings.TrimSpace(focus))
	a.emit(Event{Kind: EventDone, Err: err})

	return err
}

// compact is Compact without the terminal event. A conversation too long to
// summarize whole is offered again with its tool results cut, then with its
// oldest turns dropped, until it fits.
func (a *Agent) compact(ctx context.Context, focus string) error {
	if len(a.messages) == 0 {
		return ErrNothingToCompact
	}
	system := a.system()
	var err error
	for _, view := range compactViews(a.messages) {
		req := openai.Request{
			Model:           a.cfg.Model,
			System:          system,
			Messages:        append(view.messages, openai.Message{Role: openai.RoleUser, Text: compactRequest(focus, view.partial)}),
			ReasoningEffort: a.cfg.ReasoningEffort,
		}
		var (
			text  string
			usage *openai.Usage
		)
		text, _, usage, err = a.read(ctx, req, false)
		if errors.Is(err, openai.ErrContext) || errors.Is(err, openai.ErrRequestTooLarge) {
			continue
		}
		if err != nil {
			return err
		}
		summary := strings.TrimSpace(text)
		if summary == "" {
			return errNoSummary
		}
		a.messages = compactedHistory(summary)
		a.save(func(s *Session) error { return s.recordCompact(focus, summary, usage) })

		return nil
	}

	return err
}

// compactRequest is the message that asks for the summary.
func compactRequest(focus string, partial bool) string {
	req := compactPrompt
	if partial {
		req += "\n\nThe start of the conversation did not fit and is left out above, and long tool results are cut; say so in the summary."
	}
	if focus != "" {
		req += "\n\nThe user asks the summary to focus on: " + focus
	}

	return req
}

// compactedHistory is the conversation a compaction leaves: the note that says
// what happened, then the summary as the model's answer to it.
func compactedHistory(summary string) []openai.Message {
	return []openai.Message{
		{Role: openai.RoleUser, Text: CompactNote},
		{Role: openai.RoleAssistant, Text: summary},
	}
}

// compactView is one form of the conversation offered for a summary.
type compactView struct {
	messages []openai.Message
	// partial reports that the view leaves something out.
	partial bool
}

// compactViews are the forms of messages to try summarizing, largest first:
// the conversation as it is; with every tool result cut to transcriptBytes;
// then, cut that way, from later and later questions on, halving the turns
// kept each time down to the last one. Each view starts at a question, so
// every call in it keeps its result.
func compactViews(messages []openai.Message) []compactView {
	views := []compactView{{messages: messages}}

	cut := make([]openai.Message, len(messages))
	for i, m := range messages {
		cut[i] = m
		if len(m.Results) == 0 {
			continue
		}
		cut[i].Results = make([]openai.ResultPart, len(m.Results))
		for j, r := range m.Results {
			r.Content, _ = clipResult(r.Content, transcriptBytes)
			r.Images = nil
			cut[i].Results[j] = r
		}
	}
	views = append(views, compactView{messages: cut, partial: true})

	var turns []int
	for i, m := range cut {
		if m.Role == openai.RoleUser {
			turns = append(turns, i)
		}
	}
	for keep := len(turns) / 2; keep >= 1; keep /= 2 {
		views = append(views, compactView{messages: cut[turns[len(turns)-keep]:], partial: true})
	}

	return views
}
