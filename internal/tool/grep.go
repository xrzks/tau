package tool

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/xrzks/tau/internal/openai"
	"github.com/xrzks/tau/internal/text"
)

// Bounds on what one search returns. A match line is clipped because a minified
// file is one line, and the model needs the place, not the whole bundle.
const (
	defaultGrepMatches = 100
	maxGrepMatches     = 1000
	defaultGlobPaths   = 500
	maxGlobPaths       = 5000
	grepLineChars      = 300
	// maxRgRecord bounds one JSON record ripgrep prints, which carries one whole
	// matching line.
	maxRgRecord = 16 << 20
)

// rgPath is ripgrep's location, or "" when it is not installed; grep and glob
// are only offered when it is.
var rgPath = sync.OnceValue(func() string {
	p, err := exec.LookPath("rg")
	if err != nil {
		return ""
	}

	return p
})

// Grep searches file contents with ripgrep and returns path:line:col matches.
type Grep struct {
	// rg overrides the ripgrep binary; empty means rgPath.
	rg string
}

// Name implements Tool.
func (Grep) Name() string { return "grep" }

type grepArgs struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path"`
	Glob       string `json:"glob"`
	IgnoreCase bool   `json:"ignore_case"`
	Literal    bool   `json:"literal"`
	Limit      int    `json:"limit"`
}

// Meta implements Tool.
func (g Grep) Meta(args json.RawMessage) Meta {
	a, _ := decode[grepArgs]("grep", args)
	summary := a.Pattern
	if a.Path != "" {
		summary += " in " + a.Path
	}

	return Meta{Offered: g.binary() != "", Parallel: true, Summary: text.OneLine(summary)}
}

// Schema implements Tool.
func (g Grep) Schema() openai.Schema {
	return openai.Schema{
		Name:        g.Name(),
		Description: "Search file contents with ripgrep. Returns one `path:line:col: text` row per matching line, sorted by path. Respects .gitignore and skips hidden and binary files.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "description": "Regular expression (Rust regex syntax), or a fixed string when literal is true."},
    "path": {"type": "string", "description": "File or directory to search. Default the working directory."},
    "glob": {"type": "string", "description": "Only search files whose path matches this glob, e.g. *.go or src/**/*.ts."},
    "ignore_case": {"type": "boolean", "description": "Match case-insensitively. Default false."},
    "literal": {"type": "boolean", "description": "Treat pattern as a fixed string. Default false."},
    "limit": {"type": "integer", "description": "Maximum matching lines to return, 1 to 1000. Default 100."}
  },
  "required": ["pattern"]
}`),
	}
}

func (g Grep) binary() string {
	if g.rg != "" {
		return g.rg
	}

	return rgPath()
}

// Run implements Tool.
func (g Grep) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[grepArgs]("grep", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Pattern == "" {
		return openai.ToolOutput{}, required("grep", "pattern")
	}
	limit := clampLimit(a.Limit, defaultGrepMatches, maxGrepMatches)

	argv := []string{"--json", "--sort", "path"}
	if a.IgnoreCase {
		argv = append(argv, "--ignore-case")
	}
	if a.Literal {
		argv = append(argv, "--fixed-strings")
	}
	if a.Glob != "" {
		argv = append(argv, "--glob", a.Glob)
	}
	argv = append(argv, "--regexp", a.Pattern)

	var b strings.Builder
	matches, more := 0, false
	prefix := rgPrefix(a.Path)
	stderr, err := runRg(ctx, g.binary(), argv, a.Path, func(line []byte) bool {
		row, ok := grepRow(line, prefix)
		if !ok {
			return true
		}
		if matches == limit {
			more = true
			return false
		}
		b.WriteString(row)
		matches++

		return true
	})
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to grep: %w", err)
	}

	switch {
	case matches == 0 && stderr != "":
		// Exit 2 with nothing found is a bad pattern or a missing path.
		return openai.ToolOutput{}, fmt.Errorf("grep: %s", stderr)
	case matches == 0:
		return openai.ToolOutput{Text: "[tau: no matches]\n"}, nil
	case more:
		_, _ = fmt.Fprintf(&b, "[tau: stopped at %d matches; narrow the pattern, path or glob, or raise limit]\n", limit)
	}
	if stderr != "" {
		_, _ = fmt.Fprintf(&b, "[tau: rg: %s]\n", stderr)
	}

	return openai.ToolOutput{Text: b.String()}, nil
}

// rgMatch is the part of ripgrep's JSON match record grep reads.
type rgMatch struct {
	Type string `json:"type"`
	Data struct {
		Path       rgText `json:"path"`
		Lines      rgText `json:"lines"`
		LineNumber int    `json:"line_number"`
		Submatches []struct {
			Start int `json:"start"`
		} `json:"submatches"`
	} `json:"data"`
}

// rgText is ripgrep's string: text when it is valid UTF-8, base64 bytes when not.
type rgText struct {
	Text  string `json:"text"`
	Bytes string `json:"bytes"`
}

func (t rgText) String() string {
	return strings.ToValidUTF8(t.raw(), "�")
}

// raw is the string's bytes as ripgrep read them, so byte offsets into it hold.
func (t rgText) raw() string {
	if t.Bytes == "" {
		return t.Text
	}
	raw, err := base64.StdEncoding.DecodeString(t.Bytes)
	if err != nil {
		return ""
	}

	return string(raw)
}

// grepRow renders one match record, and reports false for every other record.
// The file is named with prefix, as rgName does.
func grepRow(record []byte, prefix string) (string, bool) {
	var m rgMatch
	if err := json.Unmarshal(record, &m); err != nil || m.Type != "match" {
		return "", false
	}
	raw := strings.TrimRight(m.Data.Lines.raw(), "\r\n")
	col := 1
	if len(m.Data.Submatches) > 0 {
		start := min(m.Data.Submatches[0].Start, len(raw))
		col = utf8.RuneCountInString(raw[:start]) + 1
	}
	line := strings.ToValidUTF8(raw, "�")

	return fmt.Sprintf("%s:%d:%d: %s\n", rgName(prefix, m.Data.Path.String()), m.Data.LineNumber, col, text.Clip(line, grepLineChars)), true
}

// Glob lists the files whose path matches a glob, using ripgrep's file walk.
type Glob struct {
	// rg overrides the ripgrep binary; empty means rgPath.
	rg string
}

// Name implements Tool.
func (Glob) Name() string { return "glob" }

type globArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
	Limit   int    `json:"limit"`
}

// Meta implements Tool.
func (g Glob) Meta(args json.RawMessage) Meta {
	a, _ := decode[globArgs]("glob", args)
	summary := a.Pattern
	if a.Path != "" {
		summary += " in " + a.Path
	}

	return Meta{Offered: Grep(g).binary() != "", Parallel: true, Summary: text.OneLine(summary)}
}

// Schema implements Tool.
func (g Glob) Schema() openai.Schema {
	return openai.Schema{
		Name:        g.Name(),
		Description: "List files whose path matches a glob, one per line, sorted by path. Respects .gitignore and skips hidden files.",
		Params: json.RawMessage(`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "description": "Glob in .gitignore syntax, relative to path: *.go matches at any depth, src/**/*.ts under src, {a,b} alternatives."},
    "path": {"type": "string", "description": "Directory to list. Default the working directory."},
    "limit": {"type": "integer", "description": "Maximum paths to return, 1 to 5000. Default 500."}
  },
  "required": ["pattern"]
}`),
	}
}

// Run implements Tool.
func (g Glob) Run(ctx context.Context, args json.RawMessage) (openai.ToolOutput, error) {
	a, err := decode[globArgs]("glob", args)
	if err != nil {
		return openai.ToolOutput{}, err
	}
	if a.Pattern == "" {
		return openai.ToolOutput{}, required("glob", "pattern")
	}
	limit := clampLimit(a.Limit, defaultGlobPaths, maxGlobPaths)

	var b strings.Builder
	paths, more := 0, false
	prefix := rgPrefix(a.Path)
	stderr, err := runRg(ctx, Grep(g).binary(), []string{"--files", "--sort", "path", "--glob", a.Pattern}, a.Path, func(line []byte) bool {
		if paths == limit {
			more = true
			return false
		}
		b.WriteString(rgName(prefix, string(line)))
		b.WriteByte('\n')
		paths++

		return true
	})
	if err != nil {
		return openai.ToolOutput{}, fmt.Errorf("failed to glob: %w", err)
	}

	switch {
	case paths == 0 && stderr != "":
		return openai.ToolOutput{}, fmt.Errorf("glob: %s", stderr)
	case paths == 0:
		return openai.ToolOutput{Text: "[tau: no files match]\n"}, nil
	case more:
		_, _ = fmt.Fprintf(&b, "[tau: stopped at %d paths; narrow the pattern or path, or raise limit]\n", limit)
	}
	if stderr != "" {
		_, _ = fmt.Fprintf(&b, "[tau: rg: %s]\n", stderr)
	}

	return openai.ToolOutput{Text: b.String()}, nil
}

// clampLimit applies a default and a ceiling to a count the model chose.
func clampLimit(n, def, max int) int {
	if n <= 0 {
		return def
	}

	return min(n, max)
}

// rgDir reports whether path names a directory, which ripgrep is run inside: a
// glob with a slash is matched against the path ripgrep prints, so it is only
// relative to path when ripgrep starts there.
func rgDir(path string) bool {
	info, err := os.Stat(expandHome(path))

	return path != "" && err == nil && info.IsDir()
}

// rgPrefix is what names the files ripgrep prints the way the model gave the
// search path: path itself when ripgrep runs inside it, else nothing.
func rgPrefix(path string) string {
	if !rgDir(path) {
		return ""
	}

	return path
}

// rgName joins a printed file name to its rgPrefix.
func rgName(prefix, name string) string {
	if prefix == "" {
		return name
	}

	return filepath.Join(prefix, name)
}

// runRg runs ripgrep and hands each stdout line to row until row returns false,
// which stops the search. It returns what ripgrep printed on stderr, trimmed:
// exit 1 means nothing matched and exit 2 a partial failure, so the exit code
// alone is not an error. A directory is searched from inside, and rgPrefix names
// its rows back the way the model gave it.
func runRg(ctx context.Context, rg string, argv []string, path string, row func([]byte) bool) (string, error) {
	if rg == "" {
		return "", errors.New("rg is not installed")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// --no-config keeps a user's RIPGREP_CONFIG_PATH from changing the output
	// this parses.
	argv = append([]string{"--no-config"}, argv...)
	dir := ""
	switch {
	case rgDir(path):
		dir = expandHome(path)
	case path != "":
		argv = append(argv, "--", expandHome(path))
	}
	cmd := exec.CommandContext(ctx, rg, argv...)
	cmd.Dir = dir
	cmd.Env = childEnv(os.Environ())
	errBuf := text.NewBuffer(1024, 1024)
	cmd.Stderr = errBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}

	stopped := false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxRgRecord)
	for sc.Scan() {
		if !row(sc.Bytes()) {
			stopped = true
			break
		}
	}
	scanErr := sc.Err()
	if stopped || scanErr != nil {
		// Enough rows, or one too long to hold: the rest is not read.
		cancel()
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()

	if err := ctx.Err(); err != nil && !stopped && scanErr == nil {
		return "", err
	}
	if scanErr != nil {
		return "", fmt.Errorf("failed to read rg output: %w", scanErr)
	}
	cut, _ := errBuf.Cut()
	stderr := strings.TrimSpace(cut.Head + cut.Tail)
	var exit *exec.ExitError
	if waitErr != nil && !stopped && !errors.As(waitErr, &exit) {
		return "", waitErr
	}

	return stderr, nil
}
