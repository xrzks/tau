package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
)

// Write writes a whole file: directly in the scratch directory, and anywhere
// else as a change staged for the user to approve.
type Write struct {
	// scratch is the directory written directly; empty withholds the tool.
	scratch string
	edits
}

// Name implements Tool.
func (Write) Name() string { return "write" }

// Meta implements Tool: a session with no scratch directory has nowhere to
// write.
func (w Write) Meta(args json.RawMessage) Meta {
	return Meta{Offered: w.scratch != "", Unbounded: w.changes != nil && w.review != nil, Summary: pathSummary(args)}
}

// target resolves a path. A relative path is relative to the working directory
// when the session can edit it, and to the scratch directory when it cannot.
// It reports whether the path is a scratch file, written directly.
func (w Write) target(path string) (string, bool, error) {
	if !filepath.IsAbs(path) {
		base := w.scratch
		if w.changes != nil {
			base = w.changes.Root()
		}
		path = filepath.Join(base, path)
	}
	path = filepath.Clean(path)
	if fsutil.Within(path, w.scratch) {
		if path == filepath.Clean(w.scratch) {
			return "", false, fmt.Errorf("write: %s is the scratch directory itself", path)
		}
		return path, true, nil
	}
	if w.changes == nil {
		return "", false, fmt.Errorf("write: %s is outside the scratch directory %s; only scratch files can be written", path, w.scratch)
	}
	path, err := w.resolve("write", path)

	return path, false, err
}

// Schema implements Tool.
func (w Write) Schema() openai.Schema {
	if w.changes == nil {
		return openai.Schema{
			Name:        w.Name(),
			Description: "Write a complete file in the scratch directory, creating parent directories. Overwrites existing content.",
			Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path inside the scratch directory, absolute or relative to it."},
    "content": {"type": "string", "description": "Complete file content."},
    "from": {"type": "string", "description": "Instead of content, copy this file's bytes."}
  },
  "required": ["path"]
}`),
		}
	}

	return openai.Schema{
		Name:        w.Name(),
		Description: "Write a complete file. A file in the scratch directory is written at once. Any other file is created or overwritten as a change staged for the user to approve. Give content, or from to copy another file's bytes, such as one a command produced in scratch.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path, absolute or relative to the working directory."},
    "content": {"type": "string", "description": "Complete file content."},
    "from": {"type": "string", "description": "Instead of content, copy this file's bytes, e.g. a formatted copy in scratch."}
  },
  "required": ["path"]
}`),
	}
}

type writeArgs struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
	From    string  `json:"from"`
}

// Run implements Tool.
func (w Write) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	if !w.Meta(nil).Offered {
		return openai.ToolOutput{}, fmt.Errorf("write: the session has no scratch directory")
	}
	a, err := decode[writeArgs]("write", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Path == "" {
		return openai.ToolOutput{}, required("write", "path")
	}
	if (a.Content == nil) == (a.From == "") {
		return openai.ToolOutput{}, fmt.Errorf("write: give exactly one of content and from")
	}
	path, scratch, err := w.target(a.Path)
	if err != nil {
		return openai.ToolOutput{}, err
	}

	var data []byte
	if a.Content != nil {
		data = []byte(*a.Content)
	} else if data, err = readFileBounded(a.From); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("write: from: %w", err)
	}
	if len(data) > maxFileBytes {
		return openai.ToolOutput{}, fmt.Errorf("write: content is %d bytes; the limit is %d bytes", len(data), maxFileBytes)
	}
	if !scratch {
		return w.stageWrite(ctx, path, data, a.Path, a.Content != nil)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("write: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("write: %w", err)
	}

	return openai.ToolOutput{Text: fmt.Sprintf("wrote %d bytes to %s", len(data), path)}, nil
}
