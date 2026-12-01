// Package catalog loads the user's own commands and skills from the
// cross-client .agents directories: a command is a prompt template typed as
// /name, and a skill is a SKILL.md the model reads when a question matches it,
// or that /name sends as the turn.
package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Kind tells a command from a skill.
type Kind int

const (
	// Command is a prompt template: <dir>/commands/<name>.md.
	Command Kind = iota
	// Skill is a directory of instructions: <dir>/skills/<name>/SKILL.md.
	Skill
)

// Entry is one command or skill.
type Entry struct {
	Kind        Kind
	Name        string
	Description string
	// Path is the command's file or the skill's SKILL.md, absolute.
	Path string
}

// Catalog is what /name can run, and the skills the model is told about. A
// nil Catalog is empty.
type Catalog struct {
	// entries are the names /name runs, sorted: a command shadows a skill of
	// the same name.
	entries []Entry
	// skills are every skill, shadowed or not, for the system prompt.
	skills []Entry
	// hidden are the skills a command of the same name shadows, sorted.
	hidden []string
	// overridden are the entries a later directory's entry of the same name
	// and kind replaced, sorted by name.
	overridden []Entry
}

// Dirs are the directories a catalog is read from, in rising precedence: the
// user's ~/.agents, then the project's .agents when there is a project.
func Dirs(home, root string) []string {
	var dirs []string
	if home != "" {
		dirs = append(dirs, filepath.Join(home, ".agents"))
	}
	if root != "" {
		project := filepath.Join(root, ".agents")
		if len(dirs) == 0 || dirs[0] != project {
			dirs = append(dirs, project)
		}
	}

	return dirs
}

// Root is the project cwd belongs to: the nearest directory at or above it
// holding a .git entry, or cwd itself outside a repository.
func Root(cwd string) string {
	for dir := cwd; ; {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return cwd
		}
		dir = parent
	}
}

// Load reads the commands and skills under dirs. A later directory overrides
// an earlier one's entry of the same name. Missing directories and unreadable
// or unnamed entries are skipped.
func Load(dirs ...string) *Catalog {
	c := &Catalog{}
	commands := map[string]Entry{}
	skills := map[string]Entry{}
	// from is the directory each kept entry came from, by path.
	from := map[string]int{}
	// add keeps e, noting the entry of an earlier directory it replaces: a
	// project's /review that silently runs instead of your own is a surprise.
	add := func(entries map[string]Entry, e Entry, dir int) {
		if old, ok := entries[e.Name]; ok && from[old.Path] != dir {
			c.overridden = append(c.overridden, old)
		}
		entries[e.Name] = e
		from[e.Path] = dir
	}
	for i, dir := range dirs {
		for _, e := range loadCommands(filepath.Join(dir, "commands")) {
			add(commands, e, i)
		}
		for _, e := range loadSkills(filepath.Join(dir, "skills")) {
			add(skills, e, i)
		}
	}

	for name, e := range skills {
		c.skills = append(c.skills, e)
		if _, shadowed := commands[name]; shadowed {
			c.hidden = append(c.hidden, name)
		} else {
			c.entries = append(c.entries, e)
		}
	}
	for _, e := range commands {
		c.entries = append(c.entries, e)
	}
	sortByName(c.entries)
	sortByName(c.skills)
	sort.Strings(c.hidden)
	sort.Slice(c.overridden, func(i, j int) bool {
		a, b := c.overridden[i], c.overridden[j]
		return a.Name < b.Name || a.Name == b.Name && a.Kind < b.Kind
	})

	return c
}

func sortByName(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
}

// loadCommands reads the .md files directly in dir.
func loadCommands(dir string) []Entry {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Entry
	for _, d := range dirEntries {
		name, ok := strings.CutSuffix(d.Name(), ".md")
		if !ok || d.IsDir() || !validName(name) {
			continue
		}
		path := filepath.Join(dir, d.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		meta, body := parse(string(data))
		description := meta["description"]
		if description == "" {
			description = firstLine(body)
		}
		out = append(out, Entry{Kind: Command, Name: name, Description: description, Path: path})
	}

	return out
}

// loadSkills reads the skills directly under dir, each a directory with a
// SKILL.md whose frontmatter may rename it.
func loadSkills(dir string) []Entry {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []Entry
	for _, d := range dirEntries {
		path := filepath.Join(dir, d.Name(), "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		meta, _ := parse(string(data))
		name := meta["name"]
		if name == "" {
			name = d.Name()
		}
		if !validName(name) {
			continue
		}
		out = append(out, Entry{Kind: Skill, Name: name, Description: meta["description"], Path: path})
	}

	return out
}

// validName reports whether /name can be typed: one word, no slash.
func validName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool { return r == '/' || unicode.IsSpace(r) })
}

// Entries are the names /name runs, sorted.
func (c *Catalog) Entries() []Entry {
	if c == nil {
		return nil
	}

	return c.entries
}

// Hidden are the skills /name cannot reach because a command has their name.
// The model still sees them.
func (c *Catalog) Hidden() []string {
	if c == nil {
		return nil
	}

	return c.hidden
}

// Overridden are the entries a later directory replaced with one of the same
// name and kind: your own commands and skills a project's take the place of.
// Neither /name nor the model reaches them.
func (c *Catalog) Overridden() []Entry {
	if c == nil {
		return nil
	}

	return c.overridden
}

// Lookup finds the entry /name runs.
func (c *Catalog) Lookup(name string) (Entry, bool) {
	for _, e := range c.Entries() {
		if e.Name == name {
			return e, true
		}
	}

	return Entry{}, false
}

// Expand turns text that starts with /name into the prompt it stands for. ok
// is false when the first word names nothing in the catalog; err reports an
// entry whose file can no longer be read.
func (c *Catalog) Expand(text string) (prompt string, ok bool, err error) {
	word, args := split(strings.TrimSpace(text))
	name, slash := strings.CutPrefix(word, "/")
	if !slash {
		return "", false, nil
	}
	e, found := c.Lookup(name)
	if !found {
		return "", false, nil
	}
	data, err := os.ReadFile(e.Path)
	if err != nil {
		return "", true, fmt.Errorf("failed to expand /%s: %w", name, err)
	}
	_, body := parse(string(data))
	if e.Kind == Skill {
		return skillPrompt(e, body, args), true, nil
	}

	return commandPrompt(body, args), true, nil
}

// commandPrompt fills a command's template: $ARGUMENTS takes what followed the
// name, and without it the arguments follow the template.
func commandPrompt(body, args string) string {
	body = strings.TrimSpace(body)
	if strings.Contains(body, "$ARGUMENTS") {
		return strings.ReplaceAll(body, "$ARGUMENTS", args)
	}
	if args == "" {
		return body
	}

	return body + "\n\n" + args
}

// skillPrompt is the turn a skill sends: where it lives, its instructions, and
// the task that followed its name.
func skillPrompt(e Entry, body, task string) string {
	var b strings.Builder
	b.WriteString("Skill: " + e.Name + "\n")
	b.WriteString("File: " + e.Path + "\n")
	b.WriteString("Follow these instructions. Files they name sit next to that SKILL.md.\n\n")
	b.WriteString(strings.TrimSpace(body))
	if task != "" {
		b.WriteString("\n\nTask: " + task)
	}

	return b.String()
}

// Section is the system prompt's list of skills, or empty without any.
func (c *Catalog) Section() string {
	if c == nil || len(c.skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Skills:\n\n")
	b.WriteString("Instructions for particular tasks live in these files. When a question\n")
	b.WriteString("matches a description, `read` the file and follow it before answering. Files\n")
	b.WriteString("it names sit next to it.\n")
	for _, s := range c.skills {
		b.WriteString("\n- " + s.Name)
		if s.Description != "" {
			b.WriteString(": " + s.Description)
		}
		b.WriteString("\n  " + s.Path)
	}

	return b.String() + "\n"
}

// split cuts text at its first space or line break.
func split(text string) (word, rest string) {
	i := strings.IndexFunc(text, unicode.IsSpace)
	if i < 0 {
		return text, ""
	}

	return text[:i], strings.TrimSpace(text[i:])
}

// firstLine is the first non-empty line of body, for a command without a
// description.
func firstLine(body string) string {
	for line := range strings.Lines(body) {
		if line = strings.TrimSpace(strings.TrimLeft(line, "# ")); line != "" {
			return line
		}
	}

	return ""
}

// parse splits a document into its leading YAML frontmatter, read as flat
// one-line scalars, and the body after it.
func parse(doc string) (map[string]string, string) {
	meta := map[string]string{}
	lines := strings.Split(doc, "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return meta, doc
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return meta, strings.Join(lines[i+1:], "\n")
		}
		key, value, ok := strings.Cut(lines[i], ":")
		if !ok || indented(lines[i]) {
			continue
		}
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, ">") || strings.HasPrefix(value, "|") {
			// A folded or literal block: gather the indented lines that follow
			// and collapse them like any other scalar.
			var block []string
			for i+1 < len(lines) && indented(lines[i+1]) {
				i++
				block = append(block, strings.TrimSpace(lines[i]))
			}
			value = strings.Join(block, " ")
		}
		meta[strings.TrimSpace(key)] = scalar(value)
	}

	// An unclosed block is not frontmatter.
	return map[string]string{}, doc
}

// indented reports whether line belongs to a block that started above it.
func indented(line string) bool {
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

// scalar drops the quotes around a quoted value and collapses whitespace, so
// the value fits on one line.
func scalar(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}

	return strings.Join(strings.Fields(value), " ")
}
