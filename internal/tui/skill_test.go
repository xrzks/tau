package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/xrzks/tau/internal/agent"
)

// testSkills writes one skill into a temp dir and returns the loaded list.
func testSkills(t *testing.T, name, description string) []agent.Skill {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	body := "---\nname: " + name + "\ndescription: " + description + "\n---\n\nDo the thing.\n"
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	return agent.LoadSkills(dir)
}

// skillModel returns a model that owns the given skills and a real agent, so a
// command may start a run.
func skillModel(t *testing.T, skills []agent.Skill) *model {
	t.Helper()

	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.skills = skills
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})

	return m
}

func TestSlashSkillListsSkills(t *testing.T) {
	m := skillModel(t, testSkills(t, "review", "Review a diff."))

	m.input.SetValue("/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.blocks) != 1 || m.blocks[0].kind != blockNotice {
		t.Fatalf("blocks = %+v, want one notice per skill", m.blocks)
	}
	if got, want := m.blocks[0].text, "review: Review a diff."; got != want {
		t.Fatalf("notice = %q, want %q", got, want)
	}
	if m.busy() {
		t.Error("busy after listing skills, want no run started")
	}
}

func TestSlashSkillWithoutSkillsSaysWhereToLook(t *testing.T) {
	m := skillModel(t, nil)

	m.input.SetValue("/skill")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(m.blocks) != 1 || !strings.Contains(m.blocks[0].text, ".agents/skills") {
		t.Fatalf("blocks = %+v, want one notice naming the skills directory", m.blocks)
	}
}

func TestSlashSkillStartsARun(t *testing.T) {
	m := skillModel(t, testSkills(t, "review", "Review a diff."))

	m.input.SetValue("/skill review the last commit")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.busy() {
		t.Fatal("not busy, want the skill to start a run")
	}
	// The transcript shows the turn itself, not just the command that caused
	// it, so the screen and the request agree.
	if len(m.blocks) != 1 || m.blocks[0].kind != blockUserText {
		t.Fatalf("blocks = %+v, want one user turn", m.blocks)
	}
	for _, want := range []string{"Skill: review", "Do the thing.", "Task: the last commit"} {
		if !strings.Contains(m.blocks[0].text, want) {
			t.Fatalf("turn missing %q: %s", want, m.blocks[0].text)
		}
	}
	if got := m.input.Value(); got != "" {
		t.Fatalf("input = %q, want the command consumed", got)
	}
}

func TestSlashSkillUnknownName(t *testing.T) {
	m := skillModel(t, testSkills(t, "review", "Review a diff."))

	m.input.SetValue("/skill reviewx")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.busy() {
		t.Fatal("busy after an unknown skill, want no run started")
	}
	if len(m.blocks) != 1 || m.blocks[0].kind != blockNotice {
		t.Fatalf("blocks = %+v, want one notice", m.blocks)
	}
	if got := m.blocks[0].text; !strings.HasPrefix(got, "unknown skill: reviewx") || !strings.Contains(got, "review") {
		t.Fatalf("notice = %q, want the unknown name and the known ones", got)
	}
}

func TestSlashSkillUnreadableFileIsANotice(t *testing.T) {
	m := skillModel(t, []agent.Skill{{Name: "gone", Path: filepath.Join(t.TempDir(), "SKILL.md")}})

	m.input.SetValue("/skill gone")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.busy() {
		t.Fatal("busy after an unreadable skill, want no run started")
	}
	if len(m.blocks) != 1 || !strings.HasPrefix(m.blocks[0].text, "skill gone: ") {
		t.Fatalf("blocks = %+v, want a notice naming the skill", m.blocks)
	}
}

// The typed name is matched in another case, since the menu is not the only
// way to reach a skill.
func TestSlashSkillMatchesCaseInsensitively(t *testing.T) {
	m := skillModel(t, testSkills(t, "review", "Review a diff."))

	m.input.SetValue("/skill REVIEW")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if !m.busy() {
		t.Fatalf("blocks = %+v, want the run started", m.blocks)
	}
}

func TestSkillMenuOffersNames(t *testing.T) {
	m := skillModel(t, testSkills(t, "review", "Review a diff."))

	m.input.SetValue("/skill ")
	if got := m.completions(); len(got) != 1 || got[0].name != "review" || got[0].kind != completionSkill {
		t.Fatalf("completions = %+v, want the skill", got)
	}

	m.input.SetValue("/skill re")
	if lines := m.completionLines(80); len(lines) != 1 || !strings.Contains(ansi.Strip(lines[0]), "review") {
		t.Fatalf("menu = %q, want the skill row", lines)
	}

	// Tab fills the name in; Enter then runs it.
	m.Update(tea.KeyPressMsg(tab()))
	if got := m.input.Value(); got != "/skill review" {
		t.Fatalf("input = %q, want the skill name filled in", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.busy() {
		t.Fatal("not busy, want the completed skill to run")
	}
}

// The menu stays closed once the name is followed by a task.
func TestSkillMenuClosesAfterTheName(t *testing.T) {
	m := skillModel(t, testSkills(t, "review", "Review a diff."))
	m.input.SetValue("/skill review the diff")

	if got := m.completions(); len(got) != 0 {
		t.Fatalf("completions = %+v, want the menu closed", got)
	}
}

func TestSkillPrompt(t *testing.T) {
	s := agent.Skill{Name: "review", Path: "/skills/review/SKILL.md"}

	got := skillPrompt(s, "---\nname: review\n---\n\nReview it.\n", "the diff")
	for _, want := range []string{"Skill: review", "File: /skills/review/SKILL.md", "Review it.", "Task: the diff"} {
		if !strings.Contains(got, want) {
			t.Fatalf("skillPrompt missing %q in:\n%s", want, got)
		}
	}
	if strings.HasSuffix(got, "\n") {
		t.Fatalf("skillPrompt = %q, want no trailing newline", got)
	}
	if withTask, without := got, skillPrompt(s, "Review it.", ""); withTask == without || strings.Contains(without, "Task:") {
		t.Fatalf("skillPrompt without a task = %q, want no Task line", without)
	}
}
