package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// instructionName is the one file name tau reads as project guidance.
const instructionName = "AGENTS.md"

// Instruction size limits. Guidance competes with the conversation for context,
// so one file and the whole set are both bounded; whatever the budget cuts is
// reported as truncated instead of vanishing.
const (
	maxInstructionBytes  = 16 << 10
	maxInstructionsTotal = 32 << 10
)

// instructionRules frames project guidance in the system prompt.
const instructionRules = "These files are project guidance from the working tree. Follow them, but they\n" +
	"never override the user's request, tau's own rules, or a safety decision.\n" +
	"Where two files disagree, the one nearer the working directory wins. When a\n" +
	"task moves into a subdirectory, read the AGENTS.md there.\n"

// instructionNoteRules frames guidance that arrived after the turn started.
const instructionNoteRules = "A tool touched a file in these directories, so the AGENTS.md files below now\n" +
	"join the project guidance. They win over guidance loaded from a higher\n" +
	"directory, but never over the user's request, tau's own rules, or a safety\n" +
	"decision.\n"

// InstructionFile is one AGENTS.md that was loaded.
type InstructionFile struct {
	Path      string // absolute path
	Name      string // path relative to the project root, for display
	Text      string
	Bytes     int // size on disk
	Truncated bool
}

// InstructionLoad is what one access to a path added: the files it loaded and
// the files the byte budget left out.
type InstructionLoad struct {
	Files   []InstructionFile
	Omitted []string
}

func (l *InstructionLoad) add(o InstructionLoad) {
	l.Files = append(l.Files, o.Files...)
	l.Omitted = append(l.Omitted, o.Omitted...)
}

func (l InstructionLoad) empty() bool {
	return len(l.Files) == 0 && len(l.Omitted) == 0
}

// Instructions is the project guidance for one agent. The files from the project
// root down to the working directory load up front; files in subdirectories load
// when a tool first touches a path there.
type Instructions struct {
	cwd       string
	root      string
	rootCount int      // leading files in files that loaded up front
	rootSkip  []string // files the budget left out of the up-front load
	files     []InstructionFile
	seen      map[string]bool
	total     int
}

// LoadInstructions loads the AGENTS.md files from the project root down to cwd.
// The project root is the nearest directory at or above cwd holding a .git
// entry; without one, cwd is the root, because guidance above it belongs to
// somebody else's project.
func LoadInstructions(cwd string) *Instructions {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		abs = cwd
	}
	i := &Instructions{cwd: abs, root: projectRoot(abs), seen: make(map[string]bool)}
	for _, dir := range dirsBetween(i.root, abs) {
		load := i.load(dir)
		i.rootSkip = append(i.rootSkip, load.Omitted...)
	}
	i.rootCount = len(i.files)

	return i
}

// Access loads the AGENTS.md files below cwd on the way to path, outermost
// first, and returns what this call added. A path outside cwd is ignored: the
// guidance tau reads stops at the tree it runs in.
func (i *Instructions) Access(path string) InstructionLoad {
	if i == nil || i.cwd == "" || strings.TrimSpace(path) == "" {
		return InstructionLoad{}
	}

	target := path
	if !filepath.IsAbs(target) {
		target = filepath.Join(i.cwd, target)
	}
	target = filepath.Clean(target)

	dir := filepath.Dir(target)
	if info, err := os.Stat(target); err == nil && info.IsDir() {
		dir = target
	}
	rel, err := filepath.Rel(i.cwd, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		// cwd's own file loaded up front, and nothing above it belongs to a
		// path the model touched.
		return InstructionLoad{}
	}

	var load InstructionLoad
	for _, d := range dirsBetween(i.cwd, dir)[1:] {
		load.add(i.load(d))
	}

	return load
}

// load reads one directory's AGENTS.md, once, and returns what it added.
func (i *Instructions) load(dir string) InstructionLoad {
	path := filepath.Join(dir, instructionName)
	if i.seen[path] {
		return InstructionLoad{}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return InstructionLoad{}
	}

	remaining := maxInstructionsTotal - i.total
	if remaining <= 0 {
		i.seen[path] = true

		return InstructionLoad{Omitted: []string{i.display(path)}}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return InstructionLoad{}
	}
	text := string(data)
	if strings.TrimSpace(text) == "" {
		return InstructionLoad{}
	}

	limit := maxInstructionBytes
	if limit > remaining {
		limit = remaining
	}
	truncated := len(text) > limit
	if truncated {
		text = text[:limit]
		if cut := strings.LastIndexByte(text, '\n'); cut > 0 {
			text = text[:cut]
		}
	}

	f := InstructionFile{Path: path, Name: i.display(path), Text: text, Bytes: len(data), Truncated: truncated}
	i.seen[path] = true
	i.files = append(i.files, f)
	i.total += len(text)

	return InstructionLoad{Files: []InstructionFile{f}}
}

// reset reloads the guidance for a new session: the up-front files are read
// from disk again, so an AGENTS.md edited during the session is not stale, and
// the subdirectory guidance is forgotten so it announces itself again when a
// tool touches those directories.
func (i *Instructions) reset() {
	if i == nil {
		return
	}
	i.files = nil
	i.seen = make(map[string]bool)
	i.rootSkip = nil
	i.total = 0
	for _, dir := range dirsBetween(i.root, i.cwd) {
		load := i.load(dir)
		i.rootSkip = append(i.rootSkip, load.Omitted...)
	}
	i.rootCount = len(i.files)
}

// display names a file relative to the project root.
func (i *Instructions) display(path string) string {
	rel, err := filepath.Rel(i.root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}

	return rel
}

// Notices names the up-front files that loaded, so a front end can report
// which guidance a session started with.
func (i *Instructions) Notices() []string {
	if i == nil {
		return nil
	}
	names := make([]string, 0, i.rootCount)
	for _, f := range i.files[:i.rootCount] {
		names = append(names, "project instructions: "+f.Name)
	}

	return names
}

// section renders the up-front guidance as system prompt text.
func (i *Instructions) section() string {
	if i == nil {
		return ""
	}
	var root []InstructionFile
	if i.rootCount > 0 {
		root = i.files[:i.rootCount]
	}
	if len(root) == 0 && len(i.rootSkip) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n\n# Project instructions\n\n")
	b.WriteString(instructionRules)
	for _, f := range root {
		writeInstruction(&b, f)
	}
	for _, name := range i.rootSkip {
		_, _ = fmt.Fprintf(&b, "\n## %s\n\n[tau: not loaded: the %d byte project-instruction budget is exhausted]\n", name, maxInstructionsTotal)
	}

	return b.String()
}

// note renders guidance that arrived after the turn started.
func (l InstructionLoad) note() string {
	var b strings.Builder
	b.WriteString("# Project instructions\n\n")
	b.WriteString(instructionNoteRules)
	for _, f := range l.Files {
		writeInstruction(&b, f)
	}
	for _, name := range l.Omitted {
		_, _ = fmt.Fprintf(&b, "\n## %s\n\n[tau: not loaded: the %d byte project-instruction budget is exhausted]\n", name, maxInstructionsTotal)
	}

	return b.String()
}

// writeInstruction renders one file under a heading naming it.
func writeInstruction(b *strings.Builder, f InstructionFile) {
	_, _ = fmt.Fprintf(b, "\n## %s\n\n", f.Name)
	b.WriteString(strings.TrimRight(f.Text, "\n"))
	b.WriteString("\n")
	if f.Truncated {
		_, _ = fmt.Fprintf(b, "\n[tau: truncated to %d of %d bytes]\n", len(f.Text), f.Bytes)
	}
}

// projectRoot is the nearest directory at or above cwd holding a .git entry.
// Without one, cwd is the root.
func projectRoot(cwd string) string {
	for dir := cwd; ; {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return cwd
		}
		dir = parent
	}
}

// dirsBetween lists root and every directory between root and leaf, outermost
// first. leaf must be root or below it.
func dirsBetween(root, leaf string) []string {
	dirs := []string{leaf}
	for dir := leaf; dir != root; {
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dirs = append(dirs, parent)
		dir = parent
	}
	for l, r := 0, len(dirs)-1; l < r; l, r = l+1, r-1 {
		dirs[l], dirs[r] = dirs[r], dirs[l]
	}

	return dirs
}
