package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/xrzks/tau/internal/change"
	"github.com/xrzks/tau/internal/fsutil"
	"github.com/xrzks/tau/internal/openai"
)

// files is where the editing tools may write: the launch directory, when the
// session can edit it, and the scratch directory. The sandbox fences writes
// too; this is what makes a stray path an error the model can read.
type files struct {
	// root is the launch directory, or empty in a read-only session.
	root    string
	scratch string
}

// resolve turns a path the model gave into an absolute one it may write. A
// relative path is relative to the launch directory, or to scratch in a
// read-only session.
func (f files) resolve(name, path string) (string, error) {
	if path == "" {
		return "", required(name, "path")
	}
	path = expandHome(path)
	if !filepath.IsAbs(path) {
		base := f.root
		if base == "" {
			base = f.scratch
		}
		path = filepath.Join(base, path)
	}
	path = filepath.Clean(path)

	// A symlink must not carry a write somewhere else, so the path is checked as
	// it resolves. The launch directory may be reached through a symlink of its
	// own (/tmp is /private/tmp), so the path as written need not be below it.
	real := realPath(path)
	within := func(dir string) bool {
		return dir != "" && fsutil.Within(real, realPath(dir))
	}
	switch {
	case f.scratch != "" && (path == filepath.Clean(f.scratch) || real == realPath(f.scratch)):
		return "", fmt.Errorf("%s: %s is the scratch directory itself", name, path)
	case within(f.scratch):
		return path, nil
	case f.root == "":
		return "", fmt.Errorf("%s: %s is outside the scratch directory %s; this session is read-only", name, path, f.scratch)
	case !within(f.root):
		return "", fmt.Errorf("%s: %s is outside %s; only the launch directory and scratch can be written", name, path, f.root)
	case inGitDir(path, f.root) || inGitDir(real, realPath(f.root)):
		return "", fmt.Errorf("%s: %s is in a .git directory, which tau does not write", name, path)
	case isEnvFile(path) || isEnvFile(real):
		return "", fmt.Errorf("%s: %s is a .env file, which tau does not write", name, path)
	}

	return path, nil
}

// expandHome turns a leading ~ into the home directory.
func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[1:])
		}
	}

	return path
}

// inGitDir reports whether path is a .git directory below root or inside one.
// The name is compared without case, as APFS resolves it.
func inGitDir(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}

	return false
}

// isEnvFile reports whether path names a .env* file, which the sandbox keeps
// closed too.
func isEnvFile(path string) bool {
	return len(filepath.Base(path)) >= 4 && strings.EqualFold(filepath.Base(path)[:4], ".env")
}

// realPath resolves the symlinks in path as far as it exists.
func realPath(path string) string {
	rest := ""
	for dir := path; ; dir = filepath.Dir(dir) {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		if dir == filepath.Dir(dir) {
			return path
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

// writeText writes a file, creating its parent directories, and reports the
// change as +added -removed.
func writeText(path string, old []byte, existed bool, data []byte) (string, error) {
	if len(data) > fsutil.MaxFileBytes {
		return "", fmt.Errorf("content is %d bytes; the limit is %d bytes", len(data), fsutil.MaxFileBytes)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// Opening a FIFO or a device for writing can block for good, so only a
	// regular file is overwritten.
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	// An existing file keeps its permissions: WriteFile only applies the mode
	// to a file it creates.
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	added, removed := change.Stat(change.Change{Old: old, New: data, Existed: existed, Exists: true})

	return fmt.Sprintf("+%d -%d", added, removed), nil
}

// Edit replaces text in one file.
type Edit struct{ files }

// Name implements Tool.
func (Edit) Name() string { return "edit" }

type editArgs struct {
	Path       string  `json:"path"`
	Old        string  `json:"old"`
	New        *string `json:"new"`
	ReplaceAll bool    `json:"replace_all"`
}

// Meta implements Tool: a read-only session has nothing to edit.
func (e Edit) Meta(args json.RawMessage) Meta {
	return Meta{Offered: e.root != "", Summary: pathSummary(args)}
}

// Schema implements Tool.
func (e Edit) Schema() openai.Schema {
	return openai.Schema{
		Name:        e.Name(),
		Description: "Replace an exact piece of text in one file. old must match once, including whitespace, unless replace_all is set.",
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
func (e Edit) Run(_ context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[editArgs]("edit", args)
	if err != nil {
		return openai.ToolOutput{}, err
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
	data, err := readFileBounded(path)
	if errors.Is(err, fs.ErrNotExist) {
		return openai.ToolOutput{}, fmt.Errorf("edit: %s does not exist; use write to create it", a.Path)
	}
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to edit: %w", err)
	}
	if fsutil.IsBinary(data) {
		return openai.ToolOutput{}, fmt.Errorf("edit: %s is binary", a.Path)
	}

	content := string(data)
	old, replacement := a.Old, *a.New
	n := strings.Count(content, old)
	if n == 0 {
		old, replacement = matchEndings(content, old), matchEndings(content, replacement)
		n = strings.Count(content, old)
	}
	switch {
	case n == 0:
		return openai.ToolOutput{}, fmt.Errorf("edit: old was not found in %s%s; read the file and copy the text exactly", a.Path, whitespaceHint(content, old))
	case n > 1 && !a.ReplaceAll:
		return openai.ToolOutput{}, fmt.Errorf("edit: old occurs %d times in %s; add surrounding lines to make it unique, or set replace_all", n, a.Path)
	}
	stat, err := writeText(path, data, true, []byte(strings.ReplaceAll(content, old, replacement)))
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to edit: %w", err)
	}

	return openai.ToolOutput{Text: fmt.Sprintf("%s: %d replaced (%s)", a.Path, n, stat)}, nil
}

// matchEndings gives s the file's line endings, so text the model wrote with
// \n matches and fits a file that uses \r\n throughout. A file that mixes the
// two is left to the text as written.
func matchEndings(content, s string) string {
	crlf := strings.Count(content, "\r\n")
	if crlf == 0 || crlf != strings.Count(content, "\n") || strings.Contains(s, "\r\n") {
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
