package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/xrzks/tau/internal/openai"
)

// Write writes a whole file, in the launch directory or the scratch directory.
type Write struct{ files }

// Name implements Tool.
func (Write) Name() string { return "write" }

// Meta implements Tool: a session with no scratch directory has nowhere to
// write.
func (w Write) Meta(args json.RawMessage) Meta {
	return Meta{Offered: w.scratch != "", Summary: pathSummary(args)}
}

// Schema implements Tool.
func (w Write) Schema() openai.Schema {
	where := `"File path, absolute or relative to the working directory."`
	if w.root == "" {
		where = `"File path inside the scratch directory, absolute or relative to it."`
	}

	return openai.Schema{
		Name:        w.Name(),
		Description: "Write a complete file, creating parent directories. Overwrites existing content.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": ` + where + `},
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
func (w Write) Run(_ context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	if !w.Meta(nil).Offered {
		return openai.ToolOutput{}, fmt.Errorf("write: the session has no scratch directory")
	}
	a, err := decode[writeArgs]("write", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Content == nil {
		return openai.ToolOutput{}, required("write", "content")
	}
	path, err := w.resolve("write", a.Path)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return openai.ToolOutput{}, fmt.Errorf("write: %s is a directory", a.Path)
	}

	data := []byte(*a.Content)
	old, err := readFileBounded(path)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return openai.ToolOutput{}, fmt.Errorf("failed to write: %w", err)
	}
	// A file that uses \r\n keeps it.
	if existed {
		data = []byte(matchEndings(string(old), string(data)))
	}
	if existed && bytes.Equal(old, data) {
		return openai.ToolOutput{Text: a.Path + ": unchanged"}, nil
	}
	stat, err := writeText(path, old, existed, data)
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to write: %w", err)
	}

	return openai.ToolOutput{Text: fmt.Sprintf("%s: %s", a.Path, stat)}, nil
}
