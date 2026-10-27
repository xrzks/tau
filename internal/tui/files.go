package tui

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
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
	matches := matchFiles(query, m.projectFiles())
	out := make([]completion, len(matches))
	for i, path := range matches {
		out[i] = completion{name: path, kind: completionFile}
	}

	return out
}

// projectFiles is the working directory's file list, walked once per mention.
func (m *model) projectFiles() []string {
	if m.filesLoaded {
		return m.files
	}
	m.filesLoaded = true
	m.files = listFiles(".")

	return m.files
}

// refreshFileList drops the cached walk when a bare @ opens the picker, so a
// file the run just wrote shows up. Typing inside the mention keeps the list
// it was opened with.
func (m *model) refreshFileList() {
	if mt, ok := m.mention(); ok && mt.query == "" {
		m.filesLoaded = false
	}
}

// listFiles walks root and returns the regular files under it as slash paths.
// Hidden directories and node_modules are skipped: they are mostly noise, and
// .git is large enough to make the walk noticeable.
func listFiles(root string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if name := d.Name(); strings.HasPrefix(name, ".") || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))

		return nil
	})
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
