package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSkill(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func TestLoadSkills(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "review/SKILL.md", "---\nname: review\ndescription: \"Review a diff.\"\n---\n\nbody\n")
	writeSkill(t, dir, "docs/SKILL.md", "---\r\nname: docs\r\ndescription: >\r\n  Write\r\n  docs.\r\n---\r\n")
	writeSkill(t, dir, "deploy/SKILL.md", "---\ndescription: Deploy it.\n---\n")
	writeSkill(t, dir, "broken/README.md", "no skill here")
	writeSkill(t, dir, "flat.md", "---\nname: flat\n---\n")

	got := LoadSkills(dir)
	want := []Skill{
		{Name: "deploy", Description: "Deploy it.", Path: filepath.Join(dir, "deploy", "SKILL.md")},
		{Name: "docs", Description: "Write docs.", Path: filepath.Join(dir, "docs", "SKILL.md")},
		{Name: "review", Description: "Review a diff.", Path: filepath.Join(dir, "review", "SKILL.md")},
	}
	if len(got) != len(want) {
		t.Fatalf("LoadSkills = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("skill %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}

func TestLoadSkillsMissingDir(t *testing.T) {
	if got := LoadSkills(filepath.Join(t.TempDir(), "missing")); len(got) != 0 {
		t.Fatalf("LoadSkills = %#v, want none", got)
	}
}

func TestSkillSection(t *testing.T) {
	skills := []Skill{
		{Name: "review", Description: "Review a diff.", Path: "/home/u/.agents/skills/review/SKILL.md"},
		{Name: "deploy", Path: "/home/u/.agents/skills/deploy/SKILL.md"},
	}

	got := skillSection(skills)
	for _, want := range []string{
		"# Skills",
		"- review: Review a diff.\n  /home/u/.agents/skills/review/SKILL.md",
		"- deploy\n  /home/u/.agents/skills/deploy/SKILL.md",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("skillSection missing %q in:\n%s", want, got)
		}
	}
	if got := skillSection(nil); got != "" {
		t.Fatalf("skillSection(nil) = %q, want empty", got)
	}
}

func TestBuildSystemAppendsSkills(t *testing.T) {
	now := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
	skills := []Skill{{Name: "review", Description: "Review a diff.", Path: "/skills/review/SKILL.md"}}

	got := buildSystem("base", "/work", "sh", now, skills, false, nil)
	if !strings.HasPrefix(got, "cwd: /work\nos/arch: ") {
		t.Fatalf("buildSystem = %q, want the run preamble", got)
	}
	if !strings.HasSuffix(got, "base"+skillSection(skills)) {
		t.Fatalf("buildSystem = %q, want base followed by the skill section", got)
	}
	if strings.Contains(buildSystem("base", "/work", "sh", now, nil, false, nil), "# Skills") {
		t.Fatalf("buildSystem without skills mentions skills")
	}
}

// skillFixture writes one SKILL.md and returns the loaded skill.
func skillFixture(t *testing.T, body string) Skill {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "review")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	skills := LoadSkills(dir)
	if len(skills) != 1 {
		t.Fatalf("loaded %d skills, want one", len(skills))
	}

	return skills[0]
}

func TestSkillTurnResolvesTheCommandArgument(t *testing.T) {
	skill := skillFixture(t, "---\nname: review\n---\n\nReview the diff.\n")

	prompt, notice, ok := SkillTurn([]Skill{skill}, "review", "the last commit")
	if !ok || notice != "" {
		t.Fatalf("SkillTurn = %q, %q, %v; want a turn", prompt, notice, ok)
	}
	for _, want := range []string{"Skill: review", "File: " + skill.Path, "Review the diff.", "Task: the last commit"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}

	// A name alone is a turn with no task.
	if prompt, _, ok := SkillTurn([]Skill{skill}, "REVIEW", ""); !ok || strings.Contains(prompt, "Task:") {
		t.Fatalf("SkillTurn(name only) = %q, %v; want the instructions without a task", prompt, ok)
	}

	// No argument is the caller's cue to list the skills.
	if _, notice, ok := SkillTurn([]Skill{skill}, "  ", "  "); ok || notice != "" {
		t.Fatalf("SkillTurn(empty) = %q, %v; want it left to the caller", notice, ok)
	}

	// An unknown name reports the ones that exist.
	if _, notice, ok := SkillTurn([]Skill{skill}, "nope", ""); ok || !strings.Contains(notice, "unknown skill: nope (skills: review)") {
		t.Fatalf("SkillTurn(unknown) = %q, %v", notice, ok)
	}
	if _, notice, ok := SkillTurn(nil, "nope", ""); ok || !strings.Contains(notice, "no skills in") {
		t.Fatalf("SkillTurn(no skills) = %q, %v", notice, ok)
	}

	// An unreadable SKILL.md is a notice, not a failed run.
	missing := Skill{Name: "gone", Path: filepath.Join(t.TempDir(), "missing.md")}
	if _, notice, ok := SkillTurn([]Skill{missing}, "gone", ""); ok || !strings.Contains(notice, "skill gone:") {
		t.Fatalf("SkillTurn(unreadable) = %q, %v", notice, ok)
	}
}
