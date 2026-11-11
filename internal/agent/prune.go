package agent

import (
	"fmt"
	"strings"

	"github.com/xrzks/tau/internal/openai"
)

// Pruning is compaction's first, free tier: most of a coding context is tool
// output the model already acted on, so dropping old results usually buys the
// room a summary would, without a paid and lossy round trip.
const (
	// prunedPrefix opens every stub, so a pass never stubs a stub.
	prunedPrefix = "[tau: result dropped"
	// pruneMinBytes is the smallest result worth a stub; a shorter one costs
	// about as much as the note that would replace it.
	pruneMinBytes = 1024
	// bytesPerToken turns the bytes a pruning drops into the tokens it saves.
	// The estimate only decides between the tiers; the provider's next report
	// is what the loop acts on.
	bytesPerToken = 4
	// pruneNumerator over pruneDenominator is the share of the context budget a
	// pruning must bring the prompt under to stand alone. Anything less would
	// cross the trigger again within a few steps.
	pruneNumerator   = 1
	pruneDenominator = 2
)

// Stub is one tool result a pruning replaced with a one-line note.
type Stub struct {
	CallID string `json:"call"`
	Text   string `json:"out"`
}

// pruning is what one pruning pass would do.
type pruning struct {
	stubs []Stub
	// bytes is what the stubs save in text, and images and imageBytes the
	// attachments they drop.
	bytes, images, imageBytes int
}

// tokens estimates the prompt tokens a pruning saves. Images count for nothing,
// because their price depends on the provider.
func (p pruning) tokens() int { return p.bytes / bytesPerToken }

// planPrune picks the results a pruning would stub: those the model already
// answered with a later step, outside the kept tail. The results of the step in
// progress are never stubbed, because the model has not read them yet.
func (a *Agent) planPrune() pruning {
	end := min(len(a.messages)-a.opts.keepMessages, lastAssistantIndex(a.messages))

	var p pruning
	for _, m := range a.messages[:max(end, 0)] {
		for _, r := range m.Results {
			if strings.HasPrefix(r.Content, prunedPrefix) {
				continue
			}
			if len(r.Content) < pruneMinBytes && len(r.Images) == 0 {
				continue
			}
			stub := stubText(r)
			p.stubs = append(p.stubs, Stub{CallID: r.CallID, Text: stub})
			p.bytes += max(len(r.Content)-len(stub), 0)
			for _, img := range r.Images {
				p.images++
				p.imageBytes += len(img.Data)
			}
		}
	}

	return p
}

// lastAssistantIndex returns the index of the newest assistant message, or -1.
func lastAssistantIndex(msgs []openai.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == openai.RoleAssistant {
			return i
		}
	}

	return -1
}

// stubText is the note that replaces one dropped result.
func stubText(r openai.ResultPart) string {
	what := fmt.Sprintf("%d bytes", len(r.Content))
	if n := len(r.Images); n > 0 {
		what += fmt.Sprintf(" and %d image", n)
		if n > 1 {
			what += "s"
		}
	}

	return prunedPrefix + " to save context (" + what + "); repeat the call if you need it again]"
}

// pruneEnough reports whether a pruning brings the last reported prompt under
// the share of the budget that lets it stand in for a summary.
func (a *Agent) pruneEnough(p pruning) bool {
	if len(p.stubs) == 0 || a.promptTokens <= 0 {
		return false
	}

	return a.promptTokens-p.tokens() <= a.cfg.ContextBudget*pruneNumerator/pruneDenominator
}

// prune applies a pruning and announces it as a compaction.
func (a *Agent) prune(p pruning) Compaction {
	c := Compaction{Before: a.promptTokens, Stubs: p.stubs, Saved: p.tokens()}
	a.messages, _ = applyStubs(a.messages, p.stubs)
	// Like a summary, a pruning makes the last reported size describe a prompt
	// that is gone.
	a.promptTokens = 0
	a.emit(Event{Kind: EventNotice, Notice: Notice{Kind: NoticeCompacted, Compaction: c}})

	return c
}

// applyStubs replaces the content of every stubbed result and drops its images.
// A message that changes gets a new Results slice, because the old one is shared
// with the copies already handed to the front end and the transcript. It also
// returns the call ids it found no result for, which a replay must not guess at.
func applyStubs(msgs []openai.Message, stubs []Stub) ([]openai.Message, []string) {
	byID := make(map[string]string, len(stubs))
	for _, s := range stubs {
		byID[s.CallID] = s.Text
	}
	found := make(map[string]bool, len(stubs))

	out := make([]openai.Message, len(msgs))
	copy(out, msgs)
	for i, m := range out {
		var results []openai.ResultPart
		for k, r := range m.Results {
			text, ok := byID[r.CallID]
			if !ok {
				continue
			}
			if results == nil {
				results = append([]openai.ResultPart(nil), m.Results...)
			}
			results[k].Content = text
			results[k].Images = nil
			found[r.CallID] = true
		}
		if results != nil {
			out[i].Results = results
		}
	}

	var missing []string
	for _, s := range stubs {
		if !found[s.CallID] {
			missing = append(missing, s.CallID)
		}
	}

	return out, missing
}
