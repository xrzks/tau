// Package tool implements tau's tools.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// Tool is one capability offered to the model.
type Tool interface {
	Name() string
	Schema() openai.Schema
	Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error)
	// Meta describes one call: how to label it, whether the session offers it, and
	// how it is bounded in time. args is nil when only the tool is described.
	Meta(args json.RawMessage) Meta
}

// Meta is what a tool tells the agent about one call.
type Meta struct {
	// Summary is the one-line description of the call.
	Summary string
	// Offered reports whether the session offers the tool to the model.
	Offered bool
	// Timeout overrides the agent's default for this call; 0 keeps the default.
	Timeout time.Duration
	// Unbounded marks a call that waits on a person rather than on the clock, so
	// the per-call timeout does not apply to it.
	Unbounded bool
	// Parallel marks a call that changes nothing, so the agent may run it at the
	// same time as the parallel calls next to it.
	Parallel bool
}

// Tools is the tool set tau offers, in schema order.
type Tools []Tool

// Default returns the built-in tools.
func Default(cfg Config) Tools {
	f := files{root: cfg.Root, scratch: cfg.Scratch}
	dir := cfg.Root
	if dir == "" {
		dir = cfg.Scratch
	}

	return Tools{
		Read{},
		Edit{f},
		Write{f},
		Bash{dir: dir},
		Grep{},
		Glob{},
		Search{cfg},
		Fetch{cfg},
		Ask{ask: cfg.Ask},
	}
}

// Web returns only the tools that look things up on the web.
func Web(cfg Config) Tools {
	return Tools{Search{cfg}, Fetch{cfg}}
}

// Schemas returns the tool schemas in the order they were declared, leaving out
// the tools the session withholds: the model is not offered what it cannot run.
func (ts Tools) Schemas() []openai.Schema {
	out := make([]openai.Schema, 0, len(ts))
	for _, t := range ts {
		if !t.Meta(nil).Offered {
			continue
		}
		out = append(out, t.Schema())
	}

	return out
}

// Run dispatches one call.
func (ts Tools) Run(ctx context.Context, name string, args json.RawMessage) (openai.ToolOutput, error) {
	for _, t := range ts {
		if t.Name() == name {
			return t.Run(ctx, args)
		}
	}

	return openai.ToolOutput{}, fmt.Errorf("unknown tool %q", name)
}

// Meta returns the tool's description of one call. An unknown tool has none, so
// its summary falls back to the arguments.
func (ts Tools) Meta(name string, args json.RawMessage) Meta {
	for _, t := range ts {
		if t.Name() == name {
			return t.Meta(args)
		}
	}

	return Meta{Summary: text.OneLine(string(args))}
}

// decode unmarshals one tool's arguments, naming the tool when they are malformed.
func decode[T any](name string, args json.RawMessage) (T, error) {
	var a T
	if err := json.Unmarshal(args, &a); err != nil {
		return a, fmt.Errorf("failed to parse %s arguments: %w", name, err)
	}

	return a, nil
}

// required names the tool and the missing field in an argument error.
func required(name, field string) error {
	return fmt.Errorf("%s: %s is required", name, field)
}

// pathSummary is the one-line description of the tools whose argument is a path.
func pathSummary(args json.RawMessage) string {
	var a struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(args, &a)

	return a.Path
}
