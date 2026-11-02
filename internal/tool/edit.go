package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/xrzks/tau/internal/core"
)

// Edit replaces one exact, unique occurrence in a file.
type Edit struct {
	mode *Mode
}

// Name implements Tool.
func (Edit) Name() string { return "edit" }

// Meta implements Tool: read-only mode withholds the writing tools.
func (e Edit) Meta(args json.RawMessage) Meta {
	return Meta{Offered: !e.mode.ReadOnly(), Summary: pathSummary(args)}
}

// Schema implements Tool.
func (r Edit) Schema() core.Schema {
	return core.Schema{
		Name:        r.Name(),
		Description: "Replace one exact occurrence of old with new in a file. old must match exactly once.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path, absolute or relative to the working directory."},
    "old": {"type": "string", "description": "Exact text to replace. Must be unique in the file."},
    "new": {"type": "string", "description": "Replacement text. May be empty."}
  },
  "required": ["path", "old", "new"]
}`),
	}
}

type editArgs struct {
	Path string  `json:"path"`
	Old  string  `json:"old"`
	New  *string `json:"new"`
}

// Run implements Tool.
func (e Edit) Run(ctx context.Context, args json.RawMessage) (core.ToolOutput, error) {
	if !e.Meta(nil).Offered {
		return core.ToolOutput{}, fmt.Errorf("edit: the session is read-only")
	}
	a, err := decode[editArgs]("edit", args)
	if err != nil {
		return core.ToolOutput{}, err
	}
	if a.Path == "" {
		return core.ToolOutput{}, required("edit", "path")
	}
	if a.Old == "" {
		return core.ToolOutput{}, fmt.Errorf("edit: old must not be empty")
	}
	if a.New == nil {
		return core.ToolOutput{}, fmt.Errorf("edit: new is required (use an empty string to delete)")
	}

	data, info, err := readFileBounded(a.Path)
	if err != nil {
		return core.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}
	if isBinary(data) {
		return core.ToolOutput{}, fmt.Errorf("edit: %s is binary", a.Path)
	}

	content := string(data)
	old, newText := a.Old, *a.New
	positions := matchPositions(content, old)
	if len(positions) == 0 && strings.Contains(content, "\r\n") && !strings.Contains(old, "\r") {
		// CRLF checkout: read hands the model LF lines, so match and write the
		// CRLF form rather than failing on an invisible carriage return.
		old = strings.ReplaceAll(old, "\n", "\r\n")
		newText = strings.ReplaceAll(newText, "\n", "\r\n")
		positions = matchPositions(content, old)
	}
	switch len(positions) {
	case 0:
		return core.ToolOutput{}, fmt.Errorf("edit: old text not found in %s", a.Path)
	case 1:
	default:
		lines := make([]string, len(positions))
		for i, pos := range positions {
			lines[i] = strconv.Itoa(lineAt(content, pos))
		}
		return core.ToolOutput{}, fmt.Errorf(
			"edit: old text matched %d times at lines %s in %s; include more context to make it unique",
			len(positions), strings.Join(lines, ", "), a.Path,
		)
	}

	updated := content[:positions[0]] + newText + content[positions[0]+len(old):]
	if err := writeAtomic(a.Path, []byte(updated), info.Mode().Perm()); err != nil {
		return core.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}

	return core.ToolOutput{Text: fmt.Sprintf("replaced 1 occurrence in %s", a.Path)}, nil
}

// matchPositions returns every start offset of old in content, including
// overlapping ones, so ambiguous matches such as "aa" in "aaa" are reported
// as ambiguous instead of silently accepted.
func matchPositions(content, old string) []int {
	var out []int
	for off := 0; off <= len(content)-len(old); {
		i := strings.Index(content[off:], old)
		if i < 0 {
			break
		}
		out = append(out, off+i)
		off += i + 1
	}

	return out
}

func lineAt(content string, pos int) int {
	return strings.Count(content[:pos], "\n") + 1
}
