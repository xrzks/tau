package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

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
		Description: "Write a complete file, creating parent directories. Overwrites existing content. An existing CRLF file keeps its CRLF line endings; new files are written with LF.",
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
	content := *a.Content
	if info, err := os.Stat(a.Path); err == nil {
		if info.IsDir() {
			return "", fmt.Errorf("write: %s is a directory", a.Path)
		}
		mode = info.Mode().Perm()
		content = keepCRLF(a.Path, content)
	}

	if err := writeAtomic(a.Path, []byte(content), mode); err != nil {
		return "", fmt.Errorf("write: %w", err)
	}

	return fmt.Sprintf("wrote %d bytes to %s", len(content), a.Path), nil
}

// keepCRLF restores the line endings of an existing CRLF file. read strips \r,
// so a model that reads and rewrites a CRLF checkout would otherwise turn the
// whole file into LF and produce a file-wide diff. New files, content that
// already carries carriage returns, and files with LF or mixed endings are
// written unchanged.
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
