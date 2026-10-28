package tui

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// filePhase is the discovery snapshot's lifecycle, independent of request identity.
type filePhase uint8

const (
	filesUnloaded filePhase = iota
	filesLoading
	filesLoaded
)

// mention is the @token the cursor sits in: a path being typed at the prompt.
// start and end are rune offsets into the token's line, end exclusive.
type mention struct {
	line       int
	start, end int
	query      string
}

// mention finds the @token around the cursor. A token starts at the beginning
// of the line or after whitespace, so an address like a@b is left alone, and
// the query is what has been typed after the @ up to the cursor.
func (m *model) mention() (mention, bool) {
	lines := strings.Split(m.input.Value(), "\n")
	line := m.input.Line()
	if line < 0 || line >= len(lines) {
		return mention{}, false
	}

	runes := []rune(lines[line])
	col := clamp(m.input.Column(), 0, len(runes))

	start := col
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	end := col
	for end < len(runes) && !unicode.IsSpace(runes[end]) {
		end++
	}
	if col <= start || start >= end || runes[start] != '@' {
		return mention{}, false
	}

	return mention{line: line, start: start, end: end, query: string(runes[start+1 : col])}, true
}

// fileCompletions is the menu's contents inside an @mention.
func (m *model) fileCompletions(query string) []completion {
	if m.filesPhase != filesLoaded {
		return nil
	}
	matches := matchFiles(query, m.files)
	out := make([]completion, len(matches))
	for i, path := range matches {
		out[i] = completion{name: path, kind: completionFile}
	}

	return out
}

// filesListedMsg is applied only if it belongs to the current picker request.
// A closed or reopened picker must not receive an older scan's results.
type filesListedMsg struct {
	request uint64
	files   []string
}

// refreshFileList schedules discovery when entering a mention or editing it
// back to a bare @. Query edits reuse the in-flight request or loaded snapshot.
// No filesystem work happens here or while rendering the menu.
func (m *model) refreshFileList(previousValue string, wasMention bool) tea.Cmd {
	mt, ok := m.mention()
	if !ok || m.busy() || m.quitting {
		m.cancelFileList()
		return nil
	}
	refresh := !wasMention || (m.input.Value() != previousValue && mt.query == "")
	if !refresh && m.filesPhase != filesUnloaded {
		return nil
	}

	m.cancelFileList()
	m.filesRequest++
	m.filesPhase = filesLoading
	m.files = nil
	ctx, cancel := context.WithCancel(m.ctx)
	m.filesCancel = cancel
	request := m.filesRequest
	return func() tea.Msg {
		defer cancel()
		return filesListedMsg{request: request, files: listFiles(ctx, ".")}
	}
}

func (m *model) cancelFileList() {
	if m.filesCancel != nil {
		m.filesCancel()
		m.filesCancel = nil
	}
	if m.filesPhase == filesLoading {
		m.filesRequest++
		m.filesPhase = filesUnloaded
	}
}

func (m *model) filePickerLoading() bool {
	_, ok := m.mention()
	return ok && !m.busy() && m.filesPhase == filesLoading
}

// listFiles returns existing regular files as sorted, working-directory-relative
// slash paths. Git supplies tracked and untracked paths with standard ignore
// rules; a failed/unavailable Git command falls back to a filesystem walk.
func listFiles(ctx context.Context, root string) []string {
	// Prune noisy untracked trees inside Git too, rather than enumerating
	// them only to discard their paths below. Tracked paths are filtered below.
	cmd := exec.CommandContext(ctx, "git", "-C", root, "ls-files",
		"--cached", "--others", "--exclude-standard",
		"--exclude=.*/", "--exclude=node_modules/", "-z", "--", ".")
	if data, err := cmd.Output(); err == nil {
		var out []string
		seen := make(map[string]bool)
		for path := range strings.SplitSeq(string(data), "\x00") {
			if ctx.Err() != nil {
				return nil
			}
			if path == "" || seen[path] || excludedFilePath(path) {
				continue
			}
			// The index may contain deleted files, symlinks or submodules.
			info, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path)))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			seen[path] = true
			out = append(out, path)
		}
		sort.Strings(out)
		return out
	}
	if ctx.Err() != nil {
		return nil
	}
	return walkFiles(ctx, root)
}

func excludedFileDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

func excludedFilePath(path string) bool {
	for {
		dir, rest, ok := strings.Cut(path, "/")
		if !ok {
			return false // Hidden files, unlike hidden directories, remain visible.
		}
		if excludedFileDir(dir) {
			return true
		}
		path = rest
	}
}

// walkFiles is the non-Git fallback. Hidden directories and node_modules are
// still pruned; ignore rules are left to Git rather than approximated here.
func walkFiles(ctx context.Context, root string) []string {
	root = filepath.Clean(root)
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && excludedFileDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	sort.Strings(out)
	return out
}

// matchFiles ranks files against a fuzzy query. An empty query lists every
// file alphabetically; otherwise only subsequence matches survive, ordered by
// how tightly and where the query matched.
func matchFiles(query string, files []string) []string {
	if query == "" {
		out := append([]string(nil), files...)
		sort.Strings(out)
		return out
	}

	type scored struct {
		path  string
		score int
	}
	var hits []scored
	for _, path := range files {
		if score, ok := fuzzyScore(query, path); ok {
			hits = append(hits, scored{path: path, score: score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if len(hits[i].path) != len(hits[j].path) {
			return len(hits[i].path) < len(hits[j].path)
		}
		return hits[i].path < hits[j].path
	})

	out := make([]string, len(hits))
	for i, hit := range hits {
		out[i] = hit.path
	}

	return out
}

// fuzzyScore matches query against target as an ordered subsequence,
// case-insensitively. Matches at a path boundary and consecutive matches score
// higher, and a match in the file name outranks one scattered through the
// directories, which puts tui.go ahead of a path that merely contains the
// letters.
func fuzzyScore(query, target string) (int, bool) {
	score, ok := subsequenceScore(query, target)
	if !ok {
		return 0, false
	}
	if slash := strings.LastIndex(target, "/"); slash >= 0 {
		if baseScore, ok := subsequenceScore(query, target[slash+1:]); ok {
			score = max(score, baseScore)
		}
	}

	return score, true
}

// subsequenceScore is the match quality of query in target.
func subsequenceScore(query, target string) (int, bool) {
	q := []rune(strings.ToLower(query))
	t := []rune(strings.ToLower(target))

	const (
		matchScore       = 10
		boundaryScore    = 20
		consecutiveScore = 15
	)
	score, next, prev := 0, 0, -2
	for _, qr := range q {
		found := -1
		for ; next < len(t); next++ {
			if t[next] == qr {
				found = next
				break
			}
		}
		if found < 0 {
			return 0, false
		}
		score += matchScore
		if found == 0 || isPathBoundary(t[found-1]) {
			score += boundaryScore
		}
		if found == prev+1 {
			score += consecutiveScore
		}
		prev, next = found, found+1
	}
	// Length only breaks ties, so the penalty is small enough not to beat a
	// match-quality difference.
	score -= len(t) / 10

	return score, true
}

func isPathBoundary(r rune) bool {
	return r == '/' || r == '-' || r == '_' || r == '.' || r == ' '
}

// replaceMention puts text in place of an @token and leaves the cursor after
// it. A mention at the end of the line gains a space, so typing continues in
// prose instead of extending the path.
func (m *model) replaceMention(mt mention, text string) {
	lines := strings.Split(m.input.Value(), "\n")
	if mt.line < 0 || mt.line >= len(lines) {
		return
	}
	runes := []rune(lines[mt.line])
	if mt.start > len(runes) || mt.end > len(runes) || mt.start > mt.end {
		return
	}
	if mt.end == len(runes) {
		text += " "
	}

	lines[mt.line] = string(runes[:mt.start]) + text + string(runes[mt.end:])
	m.setInput(strings.Join(lines, "\n"), mt.line, mt.start+len([]rune(text)))
}

// setInput replaces the prompt's value and puts the cursor at line and column.
// SetValue leaves the cursor at the end, and the textarea only moves it by
// line, so the position is restored from the top.
func (m *model) setInput(value string, line, col int) {
	m.input.SetValue(value)
	for m.input.Line() > 0 {
		m.input.CursorUp()
	}
	m.input.CursorStart()
	for m.input.Line() < line {
		m.input.CursorDown()
	}
	m.input.SetCursorColumn(col)
}
