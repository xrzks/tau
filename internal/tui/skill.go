package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
)

// skillCommand handles /skill. Bare, it lists the skills; /skill:<name> reads
// that skill's SKILL.md and sends it as the turn, so the instructions are the
// task rather than a description the model may decide to read later. Words
// after the name are appended as the task to apply the skill to.
func (m *model) skillCommand(name, task string) tea.Cmd {
	if name == "" {
		if task != "" {
			m.transcript.add(block{kind: blockNotice, text: "usage: /skill:<name> [task]"})
			return nil
		}
		m.listSkills()

		return nil
	}

	prompt, notice, ok := agent.SkillTurn(m.skills, name, task)
	if !ok {
		m.transcript.add(block{kind: blockNotice, text: notice})

		return nil
	}

	return m.startRun(prompt)
}

// listSkills writes one notice per skill, so the names are readable whether or
// not the menu was used.
func (m *model) listSkills() {
	if len(m.skills) == 0 {
		m.transcript.add(block{kind: blockNotice, text: "no skills in " + agent.SkillsDir()})
		return
	}

	for _, s := range m.skills {
		text := s.Name
		if s.Description != "" {
			text += ": " + s.Description
		}
		m.transcript.add(block{kind: blockNotice, text: text})
	}
}
