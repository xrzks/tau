package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// taskTimeout bounds one subagent run. It explores with many calls of its own,
// each bounded by the agent's per-call timeout, so the default would cut it off.
const taskTimeout = 15 * time.Minute

// Delegate runs one task in a fresh agent and returns that agent's final reply.
type Delegate func(ctx context.Context, prompt string) (string, error)

// Task hands a self-contained question to a subagent with read-only tools, so
// the exploration it takes stays out of the caller's context.
type Task struct {
	run Delegate
}

// Name implements Tool.
func (Task) Name() string { return "task" }

type taskArgs struct {
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
}

// Meta implements Tool: a session without a delegate does not offer it.
func (t Task) Meta(args json.RawMessage) Meta {
	a, _ := decode[taskArgs]("task", args)
	summary := a.Description
	if summary == "" {
		summary = a.Prompt
	}

	return Meta{Offered: t.run != nil, Parallel: true, Timeout: taskTimeout, Summary: text.OneLine(summary)}
}

// Schema implements Tool.
func (t Task) Schema() openai.Schema {
	return openai.Schema{
		Name:        t.Name(),
		Description: "Hand a self-contained research task to a subagent that can read files, grep, glob, search and fetch, but cannot change anything or run commands. It does not see this conversation and returns only its final report, so its exploration does not fill your context. Several task calls in one step run at the same time.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "description": {"type": "string", "description": "Three to six words naming the task, shown to the user."},
    "prompt": {"type": "string", "description": "The full task: what to find out, everything the subagent needs to know, and what the report should contain."}
  },
  "required": ["prompt"]
}`),
	}
}

// Run implements Tool.
func (t Task) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[taskArgs]("task", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Prompt == "" {
		return openai.ToolOutput{}, required("task", "prompt")
	}
	if t.run == nil {
		return openai.ToolOutput{}, fmt.Errorf("task: no subagent is available")
	}

	report, err := t.run(ctx, a.Prompt)
	if err != nil {
		// What the subagent managed to say before it failed is still worth reading.
		return openai.ToolOutput{Text: report}, fmt.Errorf("task: %w", err)
	}

	return openai.ToolOutput{Text: report}, nil
}

// Explore returns the tools a subagent works with: everything that reads and
// nothing that writes, runs a command, asks the user or starts another task.
func Explore(cfg Config) Tools {
	return Tools{
		Read{},
		Grep{},
		Glob{},
		Search{cfg},
		Fetch{cfg},
	}
}
