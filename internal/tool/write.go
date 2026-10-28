package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/xrzks/tau/internal/core"
)

// Write overwrites a file atomically.
type Write struct {
	mode *Mode
}

// Offered implements gated: read-only mode withholds the writing tools.
func (w Write) Offered() bool { return !w.mode.ReadOnly() }

// Name implements Tool.
func (Write) Name() string { return "write" }

// Schema implements Tool.
func (r Write) Schema() core.Schema {
	return core.Schema{
		Name:        r.Name(),
		Description: "Write a complete file, creating parent directories. Overwrites existing content.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path, absolute or relative to the working directory."},
    "content": {"type": "string", "description": "Complete file content."}
  },
  "required": ["path", "content"]
}`),
	}
}

type writeArgs struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
}

// Run implements Tool.
func (w Write) Run(ctx context.Context, args json.RawMessage) (string, error) {
	if !w.Offered() {
		return "", fmt.Errorf("write: the session is read-only")
	}
	a, err := decode[writeArgs]("write", args)
	if err != nil {
		return "", err
	}
	if a.Path == "" {
		return "", required("write", "path")
	}
	if a.Content == nil {
		return "", required("write", "content")
	}

	mode := os.FileMode(0o644)
	if info, err := os.Stat(a.Path); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("write: %s is a directory", a.Path)
		}
		mode = info.Mode().Perm()
	}

	if err := writeAtomic(a.Path, []byte(*a.Content), mode); err != nil {
		return "", fmt.Errorf("write: %w", err)
	}

	return fmt.Sprintf("wrote %d bytes to %s", len(*a.Content), a.Path), nil
}
