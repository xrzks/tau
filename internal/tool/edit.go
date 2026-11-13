package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// maxReplaceFiles bounds the files one replace call reads.
const maxReplaceFiles = 20000

// Reviewer puts changes to the user as soon as they are staged, applies or
// drops each one as the user decides, and returns what became of them for the
// model to read. Nil leaves changes staged for review after the turn.
type Reviewer func(ctx context.Context, paths []string) (string, error)

// edits is what the editing tools share: the staged changes, and the reviewer
// that sees them as they are made.
type edits struct {
	changes *change.Set
	review  Reviewer
}

// meta describes one editing call: offered when the session can edit, and
// waiting on the user when every change is reviewed as it is made.
func (e edits) meta(summary string) Meta {
	return Meta{Offered: e.changes != nil, Unbounded: e.review != nil, Summary: summary}
}

// staged reports changes the call made: reviewed now, or left for the user to
// review after the turn.
func (e edits) staged(ctx context.Context, report string, paths []string) (openai.ToolOutput, error) {
	if len(paths) == 0 {
		return openai.ToolOutput{Text: report}, nil
	}
	if e.review == nil {
		return openai.ToolOutput{Text: report + "\nStaged; after your turn the user reviews pending changes with /apply."}, nil
	}
	verdict, err := e.review(ctx, paths)
	if err != nil {
		return openai.ToolOutput{Text: report}, err
	}

	return openai.ToolOutput{Text: report + "\nReview:\n" + verdict}, nil
}

// resolve checks a path the model may edit.
func (e edits) resolve(name, path string) (string, error) {
	if e.changes == nil {
		return "", fmt.Errorf("%s: this session is read-only", name)
	}
	p, err := e.changes.Resolve(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}

	return p, nil
}

// stat is a change's size as +added -removed.
func (e edits) stat(path string) string {
	c, ok := e.changes.Get(path)
	if !ok {
		return "no change"
	}
	added, removed := change.Stat(c)

	return fmt.Sprintf("+%d -%d", added, removed)
}

// Edit replaces text in one file.
type Edit struct{ edits }

// Name implements Tool.
func (Edit) Name() string { return "edit" }

type editArgs struct {
	Path       string  `json:"path"`
	Old        string  `json:"old"`
	New        *string `json:"new"`
	ReplaceAll bool    `json:"replace_all"`
}

// Meta implements Tool.
func (e Edit) Meta(args json.RawMessage) Meta {
	return e.meta(pathSummary(args))
}

// Schema implements Tool.
func (e Edit) Schema() openai.Schema {
	return openai.Schema{
		Name:        e.Name(),
		Description: "Replace an exact piece of text in one file. old must match once, including whitespace, unless replace_all is set. The change is staged for the user to approve, not written.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File to change, absolute or relative to the working directory."},
    "old": {"type": "string", "description": "Exact text to replace. Include enough surrounding lines to make it unique."},
    "new": {"type": "string", "description": "Replacement text."},
    "replace_all": {"type": "boolean", "description": "Replace every occurrence of old. Default false."}
  },
  "required": ["path", "old", "new"]
}`),
	}
}

// Run implements Tool.
func (e Edit) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[editArgs]("edit", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Path == "" {
		return openai.ToolOutput{}, required("edit", "path")
	}
	if a.Old == "" {
		return openai.ToolOutput{}, required("edit", "old")
	}
	if a.New == nil {
		return openai.ToolOutput{}, required("edit", "new")
	}
	path, err := e.resolve("edit", a.Path)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	data, exists, err := e.changes.Content(path)
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}
	if !exists {
		return openai.ToolOutput{}, fmt.Errorf("edit: %s does not exist; use write to create it", a.Path)
	}

	content := string(data)
	old, replacement := matchEndings(content, a.Old), matchEndings(content, *a.New)
	n := strings.Count(content, old)
	switch {
	case n == 0:
		return openai.ToolOutput{}, fmt.Errorf("edit: old was not found in %s%s; read the file and copy the text exactly", a.Path, whitespaceHint(content, old))
	case n > 1 && !a.ReplaceAll:
		return openai.ToolOutput{}, fmt.Errorf("edit: old occurs %d times in %s; add surrounding lines to make it unique, or set replace_all", n, a.Path)
	}
	if err := e.changes.Stage(path, []byte(strings.ReplaceAll(content, old, replacement))); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("edit: %w", err)
	}

	return e.staged(ctx, fmt.Sprintf("%s: %d replaced (%s)", a.Path, n, e.stat(path)), []string{path})
}

// matchEndings gives s the file's line endings, so text the model wrote with
// \n matches and fits a file that uses \r\n.
func matchEndings(content, s string) string {
	if !strings.Contains(content, "\r\n") || strings.Contains(s, "\r\n") {
		return s
	}

	return strings.ReplaceAll(s, "\n", "\r\n")
}

// whitespaceHint says so when old differs from the file only in whitespace.
func whitespaceHint(content, old string) string {
	squash := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if strings.Contains(squash(content), squash(old)) {
		return " (it matches if whitespace is ignored: check indentation and tabs)"
	}

	return ""
}

// Replace rewrites every match of a pattern across files.
type Replace struct {
	edits
	// rg overrides the ripgrep binary; empty means rgPath.
	rg string
}

// Name implements Tool.
func (Replace) Name() string { return "replace" }

type replaceArgs struct {
	Find       string  `json:"find"`
	Replace    *string `json:"replace"`
	Regex      bool    `json:"regex"`
	IgnoreCase bool    `json:"ignore_case"`
	Path       string  `json:"path"`
	Glob       string  `json:"glob"`
}

// Meta implements Tool.
func (r Replace) Meta(args json.RawMessage) Meta {
	a, _ := decode[replaceArgs]("replace", args)
	summary := a.Find
	if a.Replace != nil {
		summary += " → " + *a.Replace
	}
	if a.Path != "" {
		summary += " in " + a.Path
	}
	if a.Glob != "" {
		summary += " (" + a.Glob + ")"
	}

	return r.meta(text.OneLine(summary))
}

// Schema implements Tool.
func (r Replace) Schema() openai.Schema {
	return openai.Schema{
		Name:        r.Name(),
		Description: "Replace every match of a string or regular expression across files in one step. Searches like grep: respects .gitignore and skips hidden and binary files. The changes are staged for the user to approve, not written.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "find": {"type": "string", "description": "Text to find, or a Go RE2 regular expression when regex is true."},
    "replace": {"type": "string", "description": "Replacement. With regex, $1 or ${name} insert groups; write $$ for a literal $."},
    "regex": {"type": "boolean", "description": "Treat find as a regular expression. Default false."},
    "ignore_case": {"type": "boolean", "description": "Match case-insensitively. Default false."},
    "path": {"type": "string", "description": "File or directory to change. Default the working directory."},
    "glob": {"type": "string", "description": "Only change files whose path matches this glob, e.g. *.go or src/**/*.ts."}
  },
  "required": ["find", "replace"]
}`),
	}
}

// Run implements Tool.
func (r Replace) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[replaceArgs]("replace", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Find == "" {
		return openai.ToolOutput{}, required("replace", "find")
	}
	if a.Replace == nil {
		return openai.ToolOutput{}, required("replace", "replace")
	}
	re, err := replacePattern(a)
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("replace: %w", err)
	}
	replacement := *a.Replace
	if !a.Regex {
		replacement = strings.ReplaceAll(replacement, "$", "$$")
	}

	root := a.Path
	if root == "" {
		root = "."
	}
	resolved, err := r.resolve("replace", root)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	files, err := r.files(ctx, resolved, a.Glob)
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("replace: %w", err)
	}

	var (
		report  strings.Builder
		changed []string
		total   int
		skipped int
	)
	for _, path := range files {
		if ctx.Err() != nil {
			return openai.ToolOutput{}, ctx.Err()
		}
		if _, err := r.changes.Resolve(path); err != nil {
			skipped++
			continue
		}
		data, exists, err := r.changes.Content(path)
		if err != nil || !exists {
			skipped++
			continue
		}
		n := len(re.FindAllIndex(data, -1))
		if n == 0 {
			continue
		}
		if err := r.changes.Stage(path, re.ReplaceAll(data, []byte(replacement))); err != nil {
			return openai.ToolOutput{}, fmt.Errorf("replace: %s: %w", path, err)
		}
		total += n
		changed = append(changed, path)
		_, _ = fmt.Fprintf(&report, "%s: %d (%s)\n", r.changes.Display(path), n, r.stat(path))
	}

	if len(changed) == 0 {
		return openai.ToolOutput{Text: fmt.Sprintf("no matches in %d files", len(files))}, nil
	}
	summary := fmt.Sprintf("%d replacements in %d files", total, len(changed))
	if skipped > 0 {
		summary += fmt.Sprintf(" (%d binary, unreadable or out-of-scope files skipped)", skipped)
	}

	return r.staged(ctx, summary+"\n"+strings.TrimRight(report.String(), "\n"), changed)
}

// replacePattern compiles what find means.
func replacePattern(a replaceArgs) (*regexp.Regexp, error) {
	pattern := a.Find
	if !a.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if a.IgnoreCase {
		pattern = "(?i)" + pattern
	}

	return regexp.Compile(pattern)
}

// files lists the files a replace covers: root itself when it is a file, the
// files ripgrep finds under it otherwise, plus files staged there that do not
// exist on disk yet.
func (r Replace) files(ctx context.Context, root, glob string) ([]string, error) {
	if _, exists, err := r.changes.Content(root); err == nil && exists {
		return []string{root}, nil
	}

	var out []string
	seen := map[string]bool{}
	add := func(path string) {
		if !seen[path] {
			seen[path] = true
			out = append(out, path)
		}
	}
	argv := []string{"--files", "--sort", "path"}
	if glob != "" {
		argv = append(argv, "--glob", glob)
	}
	var tooMany bool
	stderr, err := runRg(ctx, r.binary(), argv, root, func(line []byte) bool {
		if len(out) >= maxReplaceFiles {
			tooMany = true
			return false
		}
		add(filepath.Clean(string(line)))
		return true
	})
	if err != nil {
		return nil, err
	}
	if tooMany {
		return nil, fmt.Errorf("more than %d files under %s; narrow path or glob", maxReplaceFiles, root)
	}
	if len(out) == 0 && stderr != "" {
		return nil, errors.New("rg: " + stderr)
	}

	for _, c := range r.changes.Pending() {
		if c.Existed || c.Deleted || !strings.HasPrefix(c.Path, root+string(filepath.Separator)) {
			continue
		}
		if glob == "" || globMatch(glob, c.Path, root) {
			add(c.Path)
		}
	}

	return out, nil
}

// globMatch approximates ripgrep's glob for a staged file: the pattern matches
// the base name or the path below root.
func globMatch(glob, path, root string) bool {
	if ok, _ := filepath.Match(glob, filepath.Base(path)); ok {
		return true
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	ok, _ := filepath.Match(glob, rel)

	return ok
}

func (r Replace) binary() string {
	if r.rg != "" {
		return r.rg
	}

	return rgPath()
}

// Delete removes a file.
type Delete struct{ edits }

// Name implements Tool.
func (Delete) Name() string { return "delete" }

// Meta implements Tool.
func (d Delete) Meta(args json.RawMessage) Meta {
	return d.meta(pathSummary(args))
}

// Schema implements Tool.
func (d Delete) Schema() openai.Schema {
	return openai.Schema{
		Name:        d.Name(),
		Description: "Delete a file. The removal is staged for the user to approve, not done.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "File to delete, absolute or relative to the working directory."}
  },
  "required": ["path"]
}`),
	}
}

// Run implements Tool.
func (d Delete) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[struct {
		Path string `json:"path"`
	}]("delete", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Path == "" {
		return openai.ToolOutput{}, required("delete", "path")
	}
	path, err := d.resolve("delete", a.Path)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if err := d.changes.Delete(path); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("delete: %w", err)
	}
	if _, pending := d.changes.Get(path); !pending {
		// Deleting a file the model had only created leaves nothing to review.
		return openai.ToolOutput{Text: a.Path + ": the staged file was dropped"}, nil
	}

	return d.staged(ctx, a.Path+": delete", []string{path})
}

// Move renames a file.
type Move struct{ edits }

// Name implements Tool.
func (Move) Name() string { return "move" }

type moveArgs struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Meta implements Tool.
func (m Move) Meta(args json.RawMessage) Meta {
	a, _ := decode[moveArgs]("move", args)

	return m.meta(a.From + " → " + a.To)
}

// Schema implements Tool.
func (m Move) Schema() openai.Schema {
	return openai.Schema{
		Name:        m.Name(),
		Description: "Move or rename a file. The destination must not exist. The move is staged for the user to approve, not done.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "from": {"type": "string", "description": "File to move."},
    "to": {"type": "string", "description": "New path; missing parent directories are created."}
  },
  "required": ["from", "to"]
}`),
	}
}

// Run implements Tool.
func (m Move) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[moveArgs]("move", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.From == "" {
		return openai.ToolOutput{}, required("move", "from")
	}
	if a.To == "" {
		return openai.ToolOutput{}, required("move", "to")
	}
	from, err := m.resolve("move", a.From)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	to, err := m.resolve("move", a.To)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if err := m.changes.Move(from, to); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("move: %w", err)
	}

	return m.staged(ctx, a.From+" → "+a.To, []string{to})
}

// stageWrite stages a whole file's content, giving text the file's line
// endings.
func (e edits) stageWrite(ctx context.Context, path string, data []byte, display string, keepEndings bool) (openai.ToolOutput, error) {
	if fsutil.IsBinary(data) {
		return openai.ToolOutput{}, fmt.Errorf("write: %s: binary content cannot be staged", display)
	}
	if keepEndings {
		if old, exists, err := e.changes.Content(path); err == nil && exists && bytes.Contains(old, []byte("\r\n")) {
			data = []byte(matchEndings(string(old), string(data)))
		}
	}
	if err := e.changes.Stage(path, data); err != nil {
		return openai.ToolOutput{}, fmt.Errorf("write: %w", err)
	}
	if _, pending := e.changes.Get(path); !pending {
		return openai.ToolOutput{Text: display + ": unchanged"}, nil
	}

	return e.staged(ctx, fmt.Sprintf("%s: %s", display, e.stat(path)), []string{path})
}
