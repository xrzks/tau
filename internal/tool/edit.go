package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/xrzks/tau/internal/openai"
)

// Edit applies a set of exact replacements to one file in a single write.
type Edit struct {
	mode  *Mode
	reads *Reads
}

// Name implements Tool.
func (Edit) Name() string { return "edit" }

// Meta implements Tool: read-only mode withholds the writing tools.
func (e Edit) Meta(args json.RawMessage) Meta {
	return Meta{Offered: !e.mode.ReadOnly(), Summary: pathSummary(args)}
}

// Schema implements Tool.
func (r Edit) Schema() openai.Schema {
	return openai.Schema{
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
func (e Edit) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	if !e.Meta(nil).Offered {
		return openai.ToolOutput{}, fmt.Errorf("edit: the session is read-only")
	}
	a, err := decode[editArgs]("edit", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Path == "" {
		return openai.ToolOutput{}, required("edit", "path")
	}
	if len(a.Edits) == 0 {
		return openai.ToolOutput{}, required("edit", "edits")
	}

	data, info, err := readFileBounded(a.Path)
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}
	if isBinary(data) {
		return openai.ToolOutput{}, fmt.Errorf("edit: %s is binary", a.Path)
	}
	// Exact matching already guards the replaced text, so a file never read may
	// be edited; one that changed after a read may not.
	if err := e.reads.check("edit", a.Path, info, false); err != nil {
		return openai.ToolOutput{}, err
	}

	content := string(data)
	// Decided once: every replacement in the batch writes into the same file.
	crlfFile := allCRLF(data)
	reps := make([]replacement, 0, len(a.Edits))
	for i, pair := range a.Edits {
		r, msg := locate(content, a.Path, crlfFile, pair)
		if msg != "" {
			if label := a.label(i); label != "" {
				msg = label + ": " + msg
			}

			return openai.ToolOutput{}, fmt.Errorf("edit: %s", msg)
		}
		r.n = i
		reps = append(reps, r)
	}

	// Every replacement was matched against the original content, so two of them
	// can claim the same bytes. Rejecting that is what lets the batch be applied
	// as a whole instead of one call at a time.
	if msg := overlapping(content, a.Path, reps); msg != "" {
		return openai.ToolOutput{}, fmt.Errorf("edit: %s", msg)
	}

	// Applying from the end keeps every earlier offset valid, so the content is
	// rewritten once, in memory, before the single write below.
	sort.Slice(reps, func(i, j int) bool { return reps[i].start > reps[j].start })
	updated := content
	for _, r := range reps {
		updated = updated[:r.start] + r.text + updated[r.end:]
	}

	if err := writeAtomic(a.Path, []byte(updated), info.Mode().Perm()); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}
	e.reads.recordPath(a.Path)

	noun := "occurrences"
	if len(reps) == 1 {
		noun = "occurrence"
	}

	return openai.ToolOutput{Text: fmt.Sprintf("replaced %d %s in %s", len(reps), noun, a.Path)}, nil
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
func locate(content, path string, crlfFile bool, pair editPair) (replacement, string) {
	if pair.Old == "" {
		return replacement{}, "old must not be empty"
	}
	if pair.New == nil {
		return replacement{}, "new is required (use an empty string to delete)"
	}

	old, newText := pair.Old, *pair.New
	if crlfFile {
		// An all-CRLF file stays all CRLF, so inserted text has to be CRLF too,
		// whichever form of old matches below.
		newText = crlf(newText)
	}

	positions, total := matchPositions(content, old)
	if total == 0 && strings.Contains(content, "\r\n") && !strings.Contains(old, "\r") {
		// CRLF checkout: read hands the model LF lines, so match and write the
		// CRLF form rather than failing on an invisible carriage return.
		old = crlf(old)
		newText = crlf(newText)
		positions, total = matchPositions(content, old)
	}
	switch total {
	case 0:
		return replacement{}, fmt.Sprintf("old text not found in %s", path) + looseHint(content, pair.Old)
	case 1:
	default:
		return replacement{}, fmt.Sprintf(
			"old text matched %d times %s in %s; include more context to make it unique",
			total, matchLines(content, positions, total), path,
		)
	}

	return replacement{start: positions[0], end: positions[0] + len(old), text: newText}, ""
}

// maxHintLines bounds the file text one whitespace hint quotes.
const maxHintLines = 20

// looseHint explains a missed old that matches once whitespace is ignored, which
// is how most misses happen: indentation, trailing spaces, tabs for spaces. It
// quotes the file's real text so the next attempt can copy it, but never applies
// the loose match itself. It is empty when old does not match even loosely.
func looseHint(content, old string) string {
	want := strings.Split(strings.Trim(old, "\r\n"), "\n")
	for i, l := range want {
		want[i] = squash(l)
	}
	if strings.Join(want, "") == "" {
		return ""
	}

	lines := strings.Split(content, "\n")
	have := make([]string, len(lines))
	for i, l := range lines {
		have[i] = squash(l)
	}

	var starts []int
	for i := 0; i+len(want) <= len(have); i++ {
		if looseAt(have[i:i+len(want)], want) {
			starts = append(starts, i)
		}
	}

	switch len(starts) {
	case 0:
		return ""
	case 1:
	default:
		shown := starts[:min(len(starts), maxMatchLines)]
		nums := make([]string, len(shown))
		for i, s := range shown {
			nums[i] = strconv.Itoa(s + 1)
		}
		list := strings.Join(nums, ", ")
		if more := len(starts) - len(shown); more > 0 {
			list += fmt.Sprintf(" and %d more", more)
		}

		return fmt.Sprintf("; ignoring whitespace it would match %d places, at lines %s, so read those lines and copy the text exactly", len(starts), list)
	}

	first := starts[0]
	end := min(first+len(want), first+maxHintLines)
	var b strings.Builder
	fmt.Fprintf(&b, "; it matches line %d if whitespace (indentation, trailing spaces, tabs) is ignored, but nothing was changed. The file has:\n", first+1)
	for i := first; i < end; i++ {
		fmt.Fprintf(&b, "%d\t%s\n", i+1, strings.TrimSuffix(lines[i], "\r"))
	}
	if end < first+len(want) {
		fmt.Fprintf(&b, "[tau: %d more lines]\n", first+len(want)-end)
	}
	b.WriteString("Copy old from these lines exactly, keeping their whitespace.")

	return b.String()
}

// looseAt reports whether the squashed file lines have match the squashed old
// lines want. The first line of old may start mid-line and the last may end
// mid-line, so those are matched as a suffix and a prefix.
func looseAt(have, want []string) bool {
	if len(want) == 1 {
		return strings.Contains(have[0], want[0])
	}
	last := len(want) - 1
	if !strings.HasSuffix(have[0], want[0]) || !strings.HasPrefix(have[last], want[last]) {
		return false
	}
	for i := 1; i < last; i++ {
		if have[i] != want[i] {
			return false
		}
	}

	return true
}

// squash collapses every run of whitespace in a line to one space and trims the
// ends, so lines that differ only in whitespace compare equal.
func squash(line string) string {
	return strings.Join(strings.Fields(line), " ")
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

// crlf normalises every line ending in s to CRLF, so text read handed the model
// as LF goes back into an all-CRLF file intact.
func crlf(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}

// maxMatchLines bounds how many matched lines one error names, so an ambiguous
// one-character old in a large file cannot produce a huge message.
const maxMatchLines = 10

// matchPositions returns the start offsets of the first maxMatchLines matches of
// old in content, plus how many there are in total. Overlapping matches count, so
// "aa" in "aaa" is reported as ambiguous instead of silently accepted.
func matchPositions(content, old string) ([]int, int) {
	var out []int
	total := 0
	for off := 0; off <= len(content)-len(old); {
		i := strings.Index(content[off:], old)
		if i < 0 {
			break
		}
		total++
		if len(out) < maxMatchLines {
			out = append(out, off+i)
		}
		off += i + 1
	}

	return out, total
}

// matchLines names the lines the recorded matches start on, in one pass over
// content, and says how many further matches were left out.
func matchLines(content string, positions []int, total int) string {
	lines := make([]string, len(positions))
	line, at := 1, 0
	for i, pos := range positions {
		line += strings.Count(content[at:pos], "\n")
		at = pos
		lines[i] = strconv.Itoa(line)
	}

	list := "at lines " + strings.Join(lines, ", ")
	if more := total - len(positions); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}

	return list
}

func lineAt(content string, pos int) int {
	return strings.Count(content[:pos], "\n") + 1
}
