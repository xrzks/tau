package tui

import (
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// skillCommand handles /skill. Bare, it lists the skills; with a name it reads
// that skill's SKILL.md and sends it as the turn, so the instructions are the
// task rather than a description the model may decide to read later. Words
// after the name are appended as the task to apply the skill to.
func (m *model) skillCommand(args string) tea.Cmd {
	name, rest, _ := strings.Cut(args, " ")
	name = strings.TrimSpace(name)
	rest = strings.TrimSpace(rest)

	if name == "" {
		m.listSkills()
		return nil
	}

	s, ok := m.findSkill(name)
	if !ok {
		m.addBlock(block{kind: blockNotice, text: "unknown skill: " + name + m.skillHint()})
		return nil
	}

	body, err := os.ReadFile(s.Path)
	if err != nil {
		m.addBlock(block{kind: blockNotice, text: "skill " + s.Name + ": " + err.Error()})
		return nil
	}

	return m.startRun(skillPrompt(s, string(body), rest))
}

// findSkill matches a name exactly, or in another case: a skill named review is
// easier to reach than to spell.
func (m *model) findSkill(name string) (agent.Skill, bool) {
	for _, s := range m.skills {
		if strings.EqualFold(s.Name, name) {
			return s, true
		}
	}

	return agent.Skill{}, false
}

// listSkills writes one notice per skill, so the names are readable whether or
// not the menu was used.
func (m *model) listSkills() {
	if len(m.skills) == 0 {
		m.addBlock(block{kind: blockNotice, text: "no skills in " + agent.SkillsDir()})
		return
	}

	for _, s := range m.skills {
		text := s.Name
		if s.Description != "" {
			text += ": " + s.Description
		}
		m.addBlock(block{kind: blockNotice, text: text})
	}
}

// skillHint names the skills that do exist, so a typo costs one turn rather
// than a trip to the filesystem.
func (m *model) skillHint() string {
	if len(m.skills) == 0 {
		return " (no skills in " + agent.SkillsDir() + ")"
	}

	names := make([]string, len(m.skills))
	for i, s := range m.skills {
		names[i] = s.Name
	}

	return " (skills: " + strings.Join(names, ", ") + ")"
}

// skillPrompt is the turn /skill sends: where the skill lives, its
// instructions, and the user's own task when one followed the name.
func skillPrompt(s agent.Skill, body, task string) string {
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

// skillPrefix returns what has been typed after "/skill " while it is still a
// bare name, so the menu offers skill names the way it offers command names.
// A space ends the name: the rest is the task.
func (m *model) skillPrefix() (string, bool) {
	query, ok := strings.CutPrefix(m.input.Value(), "/skill ")
	if !ok || strings.ContainsAny(query, " \n") {
		return "", false
	}

	return query, true
}

// skillCompletions filters skill names by prefix.
func (m *model) skillCompletions(prefix string) []completion {
	var out []completion
	for _, s := range m.skills {
		if strings.HasPrefix(s.Name, prefix) {
			out = append(out, completion{name: s.Name, desc: s.Description, kind: completionSkill})
		}
	}

	return out
}
