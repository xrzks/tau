package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// maxReadLines bounds the lines one read call returns.
const maxReadLines = 2000

// maxReadLineBytes bounds one returned line, so a line of minified code or a
// lockfile cannot fill the output budget on its own.
const maxReadLineBytes = 2000

// Read returns a text file's numbered lines, or a PNG/JPEG image's pixels.
type Read struct {
	// changes are the staged edits, which a read sees in place of the file on
	// disk; nil when the session cannot edit.
	changes *change.Set
	// wireLimit bounds one encoded image payload; zero means openai.MaxImageBytes.
	wireLimit int
}

// Name implements Tool.
func (Read) Name() string { return "read" }

// Meta implements Tool.
func (Read) Meta(args json.RawMessage) Meta {
	return Meta{Offered: true, Parallel: true, Summary: pathSummary(args)}
}

// Schema implements Tool.
func (r Read) Schema() openai.Schema {
	return openai.Schema{
		Name:        r.Name(),
		Description: "Read a file. Text files return numbered lines and are paged with offset and limit. PNG and JPEG images return the picture itself plus its dimensions; animated or other image formats are rejected.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path, absolute or relative to the working directory."},
    "offset": {"type": "integer", "description": "First line to read, 1-based. Default 1. Use to page through long files. Not allowed for images."},
    "limit": {"type": "integer", "description": "Maximum number of lines to return. Default and maximum 2000. Not allowed for images."}
  },
  "required": ["path"]
}`),
	}
}

// optInt records whether an optional argument was supplied at all, including as
// zero or null, so paging arguments can be rejected for images.
type optInt struct {
	Set   bool
	Value int
}

func (o *optInt) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		return nil
	}

	return json.Unmarshal(data, &o.Value)
}

type readArgs struct {
	Path   string `json:"path"`
	Offset optInt `json:"offset"`
	Limit  optInt `json:"limit"`
}

// Run implements Tool.
func (r Read) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[readArgs]("read", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Path == "" {
		return openai.ToolOutput{}, required("read", "path")
	}
	// Paging arguments are validated before the file is opened, as they always
	// were; an image then rejects even a supplied zero or null.
	if a.Offset.Value < 0 {
		return openai.ToolOutput{}, fmt.Errorf("read: offset must not be negative")
	}
	if a.Limit.Value < 0 {
		return openai.ToolOutput{}, fmt.Errorf("read: limit must not be negative")
	}

	data, pending, err := r.content(a.Path)
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("read: %w", err)
	}

	// Images are recognized by their bytes, never by their extension, and are
	// decoded from the same bounded buffer that was read once.
	if format, ok, unsupported := detectImage(data); ok {
		if a.Offset.Set || a.Limit.Set {
			return openai.ToolOutput{}, fmt.Errorf("read: %s is a %s image; image reads cannot be paged with offset or limit", a.Path, format)
		}
		out, err := readImage(ctx, a.Path, format, data, r.wireLimit)
		if err != nil {
			return openai.ToolOutput{}, fmt.Errorf("read: %w", err)
		}
		return out, nil
	} else if unsupported != "" {
		return openai.ToolOutput{}, fmt.Errorf("read: %s is a %s image; only PNG and JPEG are supported", a.Path, unsupported)
	}

	if fsutil.IsBinary(data) {
		return openai.ToolOutput{}, fmt.Errorf("read: %s is binary", a.Path)
	}

	lines := splitLines(string(data))

	offset := a.Offset.Value
	if offset == 0 {
		offset = 1
	}
	limit := a.Limit.Value
	if limit <= 0 || limit > maxReadLines {
		limit = maxReadLines
	}

	if offset > len(lines) {
		if len(lines) == 0 {
			return openai.ToolOutput{Text: fmt.Sprintf("[tau: %s is empty]\n", a.Path)}, nil
		}

		return openai.ToolOutput{Text: fmt.Sprintf("[tau: %s has %d lines; offset=%d is past the end]\n", a.Path, len(lines), offset)}, nil
	}

	end := min(offset-1+limit, len(lines))

	var b strings.Builder
	if pending {
		b.WriteString("[tau: showing the pending change, not the file on disk]\n")
	}
	for i := offset - 1; i < end; i++ {
		_, _ = fmt.Fprintf(&b, "%d\t%s\n", i+1, clipLine(lines[i]))
	}
	if end < len(lines) {
		_, _ = fmt.Fprintf(&b, "[tau: showing lines %d-%d; use offset=%d for more]\n", offset, end, end+1)
	}

	return openai.ToolOutput{Text: b.String()}, nil
}

// content is the file as the model's staged edits left it, and whether a
// staged change is what it shows.
func (r Read) content(path string) ([]byte, bool, error) {
	if r.changes != nil {
		if abs, err := filepath.Abs(path); err == nil {
			if data, exists, staged := r.changes.Staged(abs); staged {
				if !exists {
					return nil, true, fmt.Errorf("%s is staged for removal", path)
				}
				return data, true, nil
			}
		}
	}
	data, err := readFileBounded(path)

	return data, false, err
}

// clipLine cuts a line longer than maxReadLineBytes and says how long it was,
// so the model knows the line goes on and can grep or page it another way.
func clipLine(line string) string {
	if len(line) <= maxReadLineBytes {
		return line
	}

	return fmt.Sprintf("%s [tau: line cut at %d of %d bytes]", text.Clip(line, maxReadLineBytes), maxReadLineBytes, len(line))
}

// splitLines splits text into lines, dropping one trailing newline so a file that
// ends with a newline does not gain an empty last line.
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
