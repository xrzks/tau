package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xrzks/tau/internal/core"
)

// maxReadLines bounds the lines one read call returns. Longer files are paged
// with offset.
const maxReadLines = 2000

// Read returns numbered lines from a text file.
type Read struct{}

// Name implements Tool.
func (Read) Name() string { return "read" }

// Schema implements Tool.
func (r Read) Schema() core.Schema {
	return core.Schema{
		Name:        r.Name(),
		Description: "Read a text file. Returns numbered lines. Errors on directories and binary content. Long files are paged with offset and limit.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path, absolute or relative to the working directory."},
    "offset": {"type": "integer", "description": "First line to read, 1-based. Default 1. Use to page through long files."},
    "limit": {"type": "integer", "description": "Maximum number of lines to return. Default and maximum 2000."}
  },
  "required": ["path"]
}`),
	}
}

type readArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

// Run implements Tool.
func (Read) Run(ctx context.Context, args json.RawMessage) (string, error) {
	a, err := decode[readArgs]("read", args)
	if err != nil {
		return "", err
	}
	if a.Path == "" {
		return "", required("read", "path")
	}
	if a.Offset < 0 {
		return "", fmt.Errorf("read: offset must not be negative")
	}
	if a.Limit < 0 {
		return "", fmt.Errorf("read: limit must not be negative")
	}

	data, _, err := readFileBounded(a.Path)
	if err != nil {
		return "", fmt.Errorf("read: %w", err)
	}
	if isBinary(data) {
		return "", fmt.Errorf("read: %s is binary", a.Path)
	}

	lines := splitLines(string(data))

	offset := a.Offset
	if offset == 0 {
		offset = 1
	}
	limit := a.Limit
	if limit <= 0 || limit > maxReadLines {
		limit = maxReadLines
	}

	if offset > len(lines) {
		if len(lines) == 0 {
			return fmt.Sprintf("[tau: %s is empty]\n", a.Path), nil
		}

		return fmt.Sprintf("[tau: %s has %d lines; offset=%d is past the end]\n", a.Path, len(lines), offset), nil
	}

	end := min(offset-1+limit, len(lines))

	var b strings.Builder
	for i := offset - 1; i < end; i++ {
		fmt.Fprintf(&b, "%d\t%s\n", i+1, lines[i])
	}
	if end < len(lines) {
		fmt.Fprintf(&b, "[tau: showing lines %d-%d; use offset=%d for more]\n", offset, end, end+1)
	}

	return b.String(), nil
}

// splitLines splits text into lines, dropping one trailing newline so a file
// that ends with a newline does not gain an empty last line. A CRLF checkout
// keeps its \r on every line; it is stripped here so the model never reads an
// invisible byte it would then have to reproduce.
func splitLines(s string) []string {
	s = strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r")
	if s == "" {
		return nil
	}

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}

	return lines
}

func isBinary(data []byte) bool {
	if len(data) > sniffBytes {
		data = data[:sniffBytes]
	}

	return bytes.IndexByte(data, 0) >= 0
}
