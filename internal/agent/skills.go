package agent

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill is one user-level skill: a directory under ~/.agents/skills holding a
// SKILL.md whose frontmatter names it and says when to use it.
type Skill struct {
	Name        string
	Description string
	Path        string // absolute path to the SKILL.md
}

// SkillsDir returns the cross-client user skill directory, ~/.agents/skills.
// It is empty when the home directory cannot be found, which LoadSkills treats
// as no skills.
func SkillsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}

	return filepath.Join(home, ".agents", "skills")
}

// LoadSkills reads the skills directly under dir. A missing directory yields no
// skills and is not an error. A subdirectory without a readable SKILL.md is
// skipped: a broken skill must not stop a run. The directory name stands in for
// a missing frontmatter name.
func LoadSkills(dir string) []Skill {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var skills []Skill
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name(), "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		name, description := frontmatter(string(data))
		if name == "" {
			name = entry.Name()
		}
		skills = append(skills, Skill{Name: name, Description: description, Path: path})
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })

	return skills
}

// frontmatter returns the name and description from the leading YAML block of
// a SKILL.md, each collapsed onto one line. Only those two scalar keys are
// read; lists, other keys and the prose body are ignored.
func frontmatter(doc string) (name, description string) {
	lines := strings.Split(doc, "\n")
	if strings.TrimSpace(lines[0]) != "---" {
		return "", ""
	}

	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			break
		}
		key, value, ok := strings.Cut(lines[i], ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == ">" || value == "|" {
			// A folded or literal block: gather the indented lines that
			// follow and collapse them like any other scalar.
			var block []string
			for i+1 < len(lines) && indented(lines[i+1]) {
				i++
				block = append(block, strings.TrimSpace(lines[i]))
			}
			value = strings.Join(block, " ")
		}
		value = scalar(value)

		switch strings.TrimSpace(key) {
		case "name":
			name = value
		case "description":
			description = value
		}
	}

	return name, description
}

// indented reports whether line belongs to a block scalar that started on the
// line before it.
func indented(line string) bool {
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

// scalar drops the quotes around a quoted frontmatter value and collapses
// whitespace so the value fits on one line.
func scalar(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}

	return strings.Join(strings.Fields(value), " ")
}

// skillSection renders the skills as system prompt text. It returns "" when
// there are none, so a run without skills carries no extra instructions.
func skillSection(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("\n\n# Skills\n\n")
	b.WriteString("Task-specific instructions live in these files. When a request matches a\n")
	b.WriteString("description, read the file and follow it before acting.\n")
	for _, s := range skills {
		b.WriteString("\n- ")
		b.WriteString(s.Name)
		if s.Description != "" {
			b.WriteString(": ")
			b.WriteString(s.Description)
		}
		b.WriteString("\n  ")
		b.WriteString(s.Path)
	}

	return b.String()
}

// FindSkill matches a name exactly, or in another case: a skill named review is
// easier to reach than to spell.
func FindSkill(skills []Skill, name string) (Skill, bool) {
	for _, s := range skills {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}

	return Skill{}, false
}

// SkillPrompt is the turn a skill sends: where the skill lives, its
// instructions, and the user's own task when one followed the name. Every front
// end builds the same turn, so /skill means one thing.
func SkillPrompt(s Skill, body, task string) string {
	var b strings.Builder
	b.WriteString("Skill: " + s.Name + "\n")
	b.WriteString("File: " + s.Path + "\n")
	b.WriteString("Follow these instructions. Files they name sit next to that SKILL.md.\n\n")
	b.WriteString(strings.TrimSpace(body))
	if task != "" {
		b.WriteString("\n\nTask: " + task)
	}

	return b.String()
}

// SkillNames returns the names of skills, for an error hint that costs a typo
// one turn rather than a trip to the filesystem.
func SkillNames(skills []Skill) []string {
	names := make([]string, len(skills))
	for i, s := range skills {
		names[i] = s.Name
	}

	return names
}

// SkillHint names the skills that do exist, so a typo costs one turn rather
// than a trip to the filesystem.
func SkillHint(skills []Skill) string {
	if len(skills) == 0 {
		return " (no skills in " + SkillsDir() + ")"
	}

	return " (skills: " + strings.Join(SkillNames(skills), ", ") + ")"
}

// SkillTurn resolves a skill name and its task into the turn to send. A name
// that does not exist or cannot be read yields a notice instead, so the front
// ends report the same thing and neither is a turn. ok is false when there is
// nothing to run; an empty notice means the caller should list the skills,
// which is what a bare /skill does.
func SkillTurn(skills []Skill, name, task string) (prompt, notice string, ok bool) {
	name = strings.TrimSpace(name)
	task = strings.TrimSpace(task)
	if name == "" {
		return "", "", false
	}

	s, found := FindSkill(skills, name)
	if !found {
		return "", "unknown skill: " + name + SkillHint(skills), false
	}

	body, err := os.ReadFile(s.Path)
	if err != nil {
		return "", "skill " + s.Name + ": " + err.Error(), false
	}

	return SkillPrompt(s, string(body), task), "", true
}
