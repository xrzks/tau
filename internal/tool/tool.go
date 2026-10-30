// Package tool implements tau's tools. Truncation lives in the agent loop, not
// here.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/xrzks/tau/internal/core"
)

// Tool is one capability offered to the model.
type Tool interface {
	Name() string
	Schema() core.Schema
	Run(ctx context.Context, args json.RawMessage) (string, error)
}

// Tools is the tool set tau offers, in schema order.
type Tools []Tool

// gated is implemented by a tool the session's mode can withhold.
type gated interface{ Offered() bool }

// Default returns the built-in tools. The web tools call the DeepSeek Search and
// Fetch APIs with the configured key. The mode is the session's write posture:
// it decides whether bash is sandboxed and whether the tools that write the
// working tree are offered at all. Ask is offered only when the front end
// supplied a way to reach the user.
func Default(cfg Config) Tools {
	return Tools{
		Read{},
		Write{mode: cfg.Mode},
		Edit{mode: cfg.Mode},
		Bash{mode: cfg.Mode},
		Search{cfg},
		Fetch{cfg},
		Ask{ask: cfg.Ask},
	}
}

// Schemas returns the tool schemas in the order they were declared, leaving out
// the tools the session withholds: the model is not offered what it cannot run.
func (ts Tools) Schemas() []core.Schema {
	out := make([]core.Schema, 0, len(ts))
	for _, t := range ts {
		if g, ok := t.(gated); ok && !g.Offered() {
			continue
		}
		out = append(out, t.Schema())
	}

	return out
}

// Run dispatches one call. Unknown tool names are errors for the model, not
// for the run.
func (ts Tools) Run(ctx context.Context, name string, args json.RawMessage) (string, error) {
	for _, t := range ts {
		if t.Name() == name {
			return t.Run(ctx, args)
		}
	}

	return "", fmt.Errorf("unknown tool %q", name)
}

// timedTool is implemented by a tool whose arguments may carry a timeout
// override, keeping the parsing next to the tool that has one.
type timedTool interface {
	Timeout(args json.RawMessage) time.Duration
}

// unbounded is implemented by a tool whose call waits on a person rather than
// on the clock, so the agent's per-call timeout does not apply to it.
type unbounded interface{ Unbounded() bool }

// Timeout returns the effective timeout for a call: the default unless the
// call carries an override. Bash is the one tool with one.
func (ts Tools) Timeout(name string, args json.RawMessage, def time.Duration) time.Duration {
	for _, t := range ts {
		if t.Name() != name {
			continue
		}
		if o, ok := t.(timedTool); ok {
			if d := o.Timeout(args); d > 0 {
				return d
			}
		}

		return def
	}

	return def
}

// Unbounded reports whether a call waits on the user, which is what decides
// between a deadline and a plain cancellation.
func (ts Tools) Unbounded(name string) bool {
	for _, t := range ts {
		if t.Name() == name {
			_, ok := t.(unbounded)

			return ok
		}
	}

	return false
}

// decode unmarshals one tool's arguments, naming the tool when they are
// malformed. Each tool validates its own required fields.
func decode[T any](name string, args json.RawMessage) (T, error) {
	var a T
	if err := json.Unmarshal(args, &a); err != nil {
		return a, fmt.Errorf("%s: invalid arguments: %w", name, err)
	}

	return a, nil
}

// required names the tool and the missing field in an argument error.
func required(name, field string) error {
	return fmt.Errorf("%s: %s is required", name, field)
}

// Summary is the one-line description of a call, shared by the TUI and the
// headless sink. Values that are not paths are collapsed onto one line.
func Summary(name string, args json.RawMessage) string {
	switch name {
	case "read", "write", "edit":
		// The three tools share the `path` argument but nothing else, so decode
		// only that field rather than borrowing one tool's struct.
		var a struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(args, &a)
		return a.Path
	case "bash":
		var a bashArgs
		_ = json.Unmarshal(args, &a)
		return oneLine(a.Command)
	case "ask":
		var a askArgs
		_ = json.Unmarshal(args, &a)
		if len(a.Questions) == 0 {
			return ""
		}
		summary := oneLine(a.Questions[0].Question)
		if rest := len(a.Questions) - 1; rest > 0 {
			summary += fmt.Sprintf(" (+%d more)", rest)
		}

		return summary
	case "search":
		var a searchArgs
		_ = json.Unmarshal(args, &a)
		return oneLine(a.Query)
	case "fetch":
		var a fetchArgs
		_ = json.Unmarshal(args, &a)
		return oneLine(a.URL)
	default:
		return oneLine(string(args))
	}
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = s[:runeCutPrefix(s, 120)] + "..."
	}

	return s
}
