package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/xrzks/tau/internal/core"
)

// Edit applies a set of exact replacements to one file in a single write.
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
		Description: "Replace text in a file. Every replacement is validated against the original content first, and either all of them are applied or none. Each old must match exactly once, and replacements must not overlap.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File path, absolute or relative to the working directory."},
    "edits": {
      "type": "array",
      "description": "Replacements to apply, in any order. Each old is matched against the original file, not against the result of an earlier replacement.",
      "items": {
        "type": "object",
        "properties": {
          "old": {"type": "string", "description": "Exact text to replace. Must be unique in the file."},
          "new": {"type": "string", "description": "Replacement text. May be empty."}
        },
        "required": ["old", "new"]
      }
    }
  },
  "required": ["path", "edits"]
}`),
	}
}

type editArgs struct {
	Path  string     `json:"path"`
	Edits []editPair `json:"edits"`
}

type editPair struct {
	Old string  `json:"old"`
	New *string `json:"new"`
}

// replacement is one validated replacement, located in the original content.
type replacement struct {
	n          int // 0-based position in the arguments, for error messages
	start, end int
	text       string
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
	if len(a.Edits) == 0 {
		return core.ToolOutput{}, required("edit", "edits")
	}

	data, info, err := readFileBounded(a.Path)
	if err != nil {
		return core.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}
	if isBinary(data) {
		return core.ToolOutput{}, fmt.Errorf("edit: %s is binary", a.Path)
	}

	content := string(data)
	reps := make([]replacement, 0, len(a.Edits))
	for i, pair := range a.Edits {
		r, msg := locate(content, a.Path, pair)
		if msg != "" {
			if label := a.label(i); label != "" {
				msg = label + ": " + msg
			}

			return core.ToolOutput{}, fmt.Errorf("edit: %s", msg)
		}
		r.n = i
		reps = append(reps, r)
	}

	// Every replacement was matched against the original content, so two of them
	// can claim the same bytes. Rejecting that is what lets the batch be applied
	// as a whole instead of one call at a time.
	if msg := overlapping(content, a.Path, reps); msg != "" {
		return core.ToolOutput{}, fmt.Errorf("edit: %s", msg)
	}

	// Applying from the end keeps every earlier offset valid, so the content is
	// rewritten once, in memory, before the single write below.
	sort.Slice(reps, func(i, j int) bool { return reps[i].start > reps[j].start })
	updated := content
	for _, r := range reps {
		updated = updated[:r.start] + r.text + updated[r.end:]
	}

	if err := writeAtomic(a.Path, []byte(updated), info.Mode().Perm()); err != nil {
		return core.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}

	noun := "occurrences"
	if len(reps) == 1 {
		noun = "occurrence"
	}

	return core.ToolOutput{Text: fmt.Sprintf("replaced %d %s in %s", len(reps), noun, a.Path)}, nil
}

// label names one replacement in an error, counting from one so the model can
// find it in the arguments it sent. A lone replacement needs no label.
func (a editArgs) label(i int) string {
	if len(a.Edits) == 1 {
		return ""
	}

	return fmt.Sprintf("replacement %d of %d", i+1, len(a.Edits))
}

// locate finds one replacement in content, validating it as it goes. It returns
// an error message rather than an error so the caller can label it.
func locate(content, path string, pair editPair) (replacement, string) {
	if pair.Old == "" {
		return replacement{}, "old must not be empty"
	}
	if pair.New == nil {
		return replacement{}, "new is required (use an empty string to delete)"
	}

	old, newText := pair.Old, *pair.New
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
		return replacement{}, fmt.Sprintf("old text not found in %s", path)
	case 1:
	default:
		lines := make([]string, len(positions))
		for i, pos := range positions {
			lines[i] = strconv.Itoa(lineAt(content, pos))
		}

		return replacement{}, fmt.Sprintf(
			"old text matched %d times at lines %s in %s; include more context to make it unique",
			len(positions), strings.Join(lines, ", "), path,
		)
	}

	return replacement{start: positions[0], end: positions[0] + len(old), text: newText}, ""
}

// overlapping names the first pair of replacements that claim the same bytes.
func overlapping(content, path string, reps []replacement) string {
	sorted := make([]replacement, len(reps))
	copy(sorted, reps)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].start < sorted[j].start })

	for i := 1; i < len(sorted); i++ {
		if sorted[i].start < sorted[i-1].end {
			first, second := sorted[i-1].n+1, sorted[i].n+1
			if first > second {
				first, second = second, first
			}

			return fmt.Sprintf(
				"replacements %d and %d overlap at line %d in %s; each one must match text the others leave alone",
				first, second, lineAt(content, sorted[i].start), path,
			)
		}
	}

	return ""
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
