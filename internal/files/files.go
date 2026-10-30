// Package files discovers the working directory's files and matches them
// against the @mention being typed in the TUI.
package files

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Mention is the @token the cursor sits in: a path being typed at the prompt.
// Start and End are rune offsets into Line, End exclusive.
type Mention struct {
	Line       int
	Start, End int
	Query      string
}

// At finds the @token around col on line. A token starts at the beginning of
// the line or after whitespace, so an address like a@b is left alone, and the
// query is what has been typed after the @ up to the cursor.
func At(value string, line, col int) (Mention, bool) {
	lines := strings.Split(value, "\n")
	if line < 0 || line >= len(lines) {
		return Mention{}, false
	}

	runes := []rune(lines[line])
	if col < 0 {
		col = 0
	}
	if col > len(runes) {
		col = len(runes)
	}

	start := col
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	end := col
	for end < len(runes) && !unicode.IsSpace(runes[end]) {
		end++
	}
	if col <= start || start >= end || runes[start] != '@' {
		return Mention{}, false
	}

	return Mention{Line: line, Start: start, End: end, Query: string(runes[start+1 : col])}, true
}

// Replace puts text in place of a mention and returns the new value plus the
// cursor, as a line and a rune column. A mention at the end of the line gains a
// space, so typing continues in prose instead of extending the path.
func Replace(value string, mt Mention, text string) (string, int, int) {
	lines := strings.Split(value, "\n")
	if mt.Line < 0 || mt.Line >= len(lines) {
		return value, mt.Line, mt.Start
	}
	runes := []rune(lines[mt.Line])
	if mt.Start > len(runes) || mt.End > len(runes) || mt.Start > mt.End {
		return value, mt.Line, mt.Start
	}
	if mt.End == len(runes) {
		text += " "
	}

	lines[mt.Line] = string(runes[:mt.Start]) + text + string(runes[mt.End:])

	return strings.Join(lines, "\n"), mt.Line, mt.Start + len([]rune(text))
}

// List returns existing regular files as sorted, working-directory-relative
// slash paths. Git supplies tracked and untracked paths with standard ignore
// rules; a failed or unavailable Git command falls back to a filesystem walk.
func List(ctx context.Context, root string) []string {
	// Prune noisy untracked trees inside Git too, rather than enumerating them
	// only to discard their paths below. Tracked paths are filtered below.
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
			if path == "" || seen[path] || excludedPath(path) {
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

	return Walk(ctx, root)
}

func excludedDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

func excludedPath(path string) bool {
	for {
		dir, rest, ok := strings.Cut(path, "/")
		if !ok {
			return false // Hidden files, unlike hidden directories, remain visible.
		}
		if excludedDir(dir) {
			return true
		}
		path = rest
	}
}

// Walk is the non-Git fallback. Hidden directories and node_modules are still
// pruned; ignore rules are left to Git rather than approximated here.
func Walk(ctx context.Context, root string) []string {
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
			if path != root && excludedDir(d.Name()) {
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

// Match ranks files against a fuzzy query. files must be sorted, as List and
// Walk return them. An empty query lists every file in that order; otherwise
// only subsequence matches survive, ordered by how tightly and where the query
// matched.
func Match(query string, files []string) []string {
	if query == "" {
		return files
	}

	q := []rune(strings.ToLower(query))
	type scored struct {
		path  string
		score int
	}
	var hits []scored
	for _, path := range files {
		if score, ok := scoreRunes(q, path); ok {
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

// Score matches query against target as an ordered subsequence,
// case-insensitively. Matches at a path boundary and consecutive matches score
// higher, and a match in the file name outranks one scattered through the
// directories, which puts tui.go ahead of a path that merely contains the
// letters.
func Score(query, target string) (int, bool) {
	return scoreRunes([]rune(strings.ToLower(query)), target)
}

// scoreRunes is Score with an already-lowercased query, so ranking a whole list
// pays that cost once.
func scoreRunes(q []rune, target string) (int, bool) {
	score, ok := subsequenceScore(q, target)
	if !ok {
		return 0, false
	}
	if slash := strings.LastIndex(target, "/"); slash >= 0 {
		if baseScore, ok := subsequenceScore(q, target[slash+1:]); ok {
			score = max(score, baseScore)
		}
	}

	return score, true
}

// subsequenceScore is the match quality of q in target.
func subsequenceScore(q []rune, target string) (int, bool) {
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
		if found == 0 || isBoundary(t[found-1]) {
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

func isBoundary(r rune) bool {
	return r == '/' || r == '-' || r == '_' || r == '.' || r == ' '
}
