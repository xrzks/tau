// Package files discovers the working directory's paths and matches them
// against the @mention being typed at the prompt, and lists directories for a
// mention that walks a path outside it.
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
type Mention struct {
	Line       int
	Start, End int
	Query      string
}

// At finds the @token around col on line.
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
// cursor, as a line and a rune column. A space follows a mention that ends the
// line, unless text is a directory, whose path goes on.
func Replace(value string, mt Mention, text string) (string, int, int) {
	lines := strings.Split(value, "\n")
	if mt.Line < 0 || mt.Line >= len(lines) {
		return value, mt.Line, mt.Start
	}
	runes := []rune(lines[mt.Line])
	if mt.Start > len(runes) || mt.End > len(runes) || mt.Start > mt.End {
		return value, mt.Line, mt.Start
	}
	if mt.End == len(runes) && !strings.HasSuffix(text, "/") {
		text += " "
	}

	lines[mt.Line] = string(runes[:mt.Start]) + text + string(runes[mt.End:])

	return strings.Join(lines, "\n"), mt.Line, mt.Start + len([]rune(text))
}

// List returns the working directory's files, symlinks and directories as
// sorted, working-directory-relative slash paths; a directory, or a symlink to
// one, ends in a slash.
func List(ctx context.Context, root string) []string {
	// Prune noisy untracked trees inside Git too, rather than enumerating them only
	// to discard their paths below.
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
			// The index may contain deleted files.
			entry, ok := listed(root, path)
			if !ok {
				continue
			}
			seen[path] = true
			out = append(out, entry)
			// Git lists no directories, so each listed path brings its parents.
			for dir := filepath.ToSlash(filepath.Dir(path)); dir != "."; dir = filepath.ToSlash(filepath.Dir(dir)) {
				if seen[dir+"/"] {
					break
				}
				seen[dir+"/"] = true
				out = append(out, dir+"/")
			}
		}
		sort.Strings(out)
		return out
	}
	if ctx.Err() != nil {
		return nil
	}

	return Walk(ctx, root)
}

// listed is how path appears in a list: a regular file as it is, a directory,
// submodule or symlink to a directory with a slash, and any other symlink as it
// is. It reports false for a path that is gone or is a device, pipe or socket.
func listed(root, path string) (string, bool) {
	full := filepath.Join(root, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if err != nil {
		return "", false
	}
	mode := info.Mode()
	if mode&fs.ModeSymlink != 0 {
		if target, err := os.Stat(full); err == nil && target.IsDir() {
			return path + "/", true
		}
		return path, true
	}
	switch {
	case mode.IsRegular():
		return path, true
	case mode.IsDir():
		return path + "/", true
	}

	return "", false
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

// Walk is the non-Git fallback.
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
		if path == root {
			return nil
		}
		if d.IsDir() && excludedDir(d.Name()) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		if entry, ok := listed(root, filepath.ToSlash(rel)); ok {
			out = append(out, entry)
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	sort.Strings(out)

	return out
}

// Match ranks files against a fuzzy query.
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

// Score matches query against target as an ordered subsequence, case-
// insensitively.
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
	// A directory's base is its last name, not what follows its trailing slash.
	if slash := strings.LastIndex(strings.TrimSuffix(target, "/"), "/"); slash >= 0 {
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

// maxBrowse bounds the entries one directory listing returns.
const maxBrowse = 500

// Walks reports whether a mention's query walks a path rather than matching
// the working directory's files: it starts at the home directory, the root or
// a parent.
func Walks(query string) bool {
	return query == "~" || strings.HasPrefix(query, "~/") || strings.HasPrefix(query, "/") ||
		query == ".." || strings.HasPrefix(query, "../")
}

// Browse lists the directory a walking query is in, keeping the entries that
// start with what follows its last slash: "~/.con" lists the home directory's
// entries that start with ".con". Entries keep the query's form, so ~ stays ~,
// and directories end in a slash. Hidden entries show only once the query
// starts one.
func Browse(query string) []string {
	if query == "~" || query == ".." {
		query += "/"
	}
	cut := strings.LastIndex(query, "/")
	dir, base := query[:cut+1], query[cut+1:]

	real := dir
	if strings.HasPrefix(real, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		real = filepath.Join(home, real[2:])
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return nil
	}

	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(base)) {
			continue
		}
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if info, err := os.Stat(filepath.Join(real, name)); err == nil && info.IsDir() {
			name += "/"
		}
		out = append(out, dir+name)
		if len(out) >= maxBrowse {
			break
		}
	}
	sort.Strings(out)

	return out
}
