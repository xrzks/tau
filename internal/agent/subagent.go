package agent

import (
	"context"
	_ "embed"
	"errors"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/tool"
)

//go:embed subagent.md
var subagentMD string // the subagent's system prompt

// subagentMaxSteps bounds one task. A question that takes more steps than this
// is a job for the main agent, which the user is watching.
const subagentMaxSteps = 50

// NewDelegate returns what the task tool runs: each task gets a fresh agent with
// cfg's provider, model and tools, its own messages and its own copy of the
// project guidance under cwd, and only its final reply comes back. cfg.Tools
// must not offer task, so a subagent cannot start another one.
func NewDelegate(cfg Config, cwd string) tool.Delegate {
	return func(ctx context.Context, prompt string) (string, error) {
		c := cfg
		c.System = subagentMD
		c.Skills = nil
		// A subagent never writes, so the posture it would be told about is moot.
		c.Mode = nil
		c.Instructions = LoadInstructions(cwd)
		// Nothing a subagent does reaches the front end or the transcript: the
		// caller records the call and its report.
		c.Events = nil
		a := New(c)
		a.opts.maxSteps = subagentMaxSteps

		err := a.Run(ctx, prompt)
		report := finalText(a.messages)
		if err == nil && report == "" {
			err = errors.New("the subagent ended without a report")
		}

		return report, err
	}
}

// finalText is the text of the newest assistant message, which is the reply a
// run ends on.
func finalText(msgs []openai.Message) string {
	if i := lastAssistantIndex(msgs); i >= 0 {
		return msgs[i].Text
	}

	return ""
}
