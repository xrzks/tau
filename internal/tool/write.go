package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
)

// Write overwrites a file atomically, inside the scratch directory only.
type Write struct {
	// scratch is the directory every write lands in; empty withholds the tool.
	scratch string
	reads   *Reads
}

// Name implements Tool.
func (Write) Name() string { return "write" }

// Meta implements Tool: a session with no scratch directory has nowhere to
// write.
func (w Write) Meta(args json.RawMessage) Meta {
	return Meta{Offered: w.scratch != "", Summary: pathSummary(args)}
}

// target resolves a path against the scratch directory and refuses one that
// leaves it.
func (w Write) target(path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(w.scratch, path)
	}
	path = filepath.Clean(path)
	if !fsutil.Within(path, w.scratch) || path == filepath.Clean(w.scratch) {
		return "", fmt.Errorf("write: %s is outside the scratch directory %s; only scratch files can be written", path, w.scratch)
	}

	return path, nil
}

// Schema implements Tool.
func (r Write) Schema() openai.Schema {
	return openai.Schema{
		Name:        r.Name(),
		Description: "Write a complete file in the scratch directory, creating parent directories. Overwrites existing content, so an existing file must have been read first and must not have changed since. An existing CRLF file keeps its CRLF line endings; new files are written with LF.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path inside the scratch directory, absolute or relative to it."},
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
	if a.Content == nil {
		return openai.ToolOutput{}, required("write", "content")
	}
	if a.Path, err = w.target(a.Path); err != nil {
		return openai.ToolOutput{}, err
	}

	mode := os.FileMode(0o644)
	content := *a.Content
	if info, err := os.Stat(a.Path); err == nil {
		if info.IsDir() {
			return openai.ToolOutput{}, fmt.Errorf("write: %s is a directory", a.Path)
		}
		if err := w.reads.check("write", a.Path, info, true); err != nil {
			return openai.ToolOutput{}, err
		}
		mode = info.Mode().Perm()
		content = keepCRLF(a.Path, content)
	}

	if err := writeAtomic(a.Path, []byte(content), mode); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("write: %w", err)
	}
	w.reads.recordPath(a.Path)

	return openai.ToolOutput{Text: fmt.Sprintf("wrote %d bytes to %s", len(content), a.Path)}, nil
}

// keepCRLF restores the line endings of an existing CRLF file.
func keepCRLF(path, content string) string {
	if strings.Contains(content, "\r") {
		return content
	}
	data, _, err := readFileBounded(path)
	if err != nil || isBinary(data) || !allCRLF(data) {
		return content
	}

	return strings.ReplaceAll(content, "\n", "\r\n")
}
