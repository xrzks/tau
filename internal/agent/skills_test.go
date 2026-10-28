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

	got := buildSystem("base", "/work", "sh", now, skills, false)
	if !strings.HasPrefix(got, "cwd: /work\nos/arch: ") {
		t.Fatalf("buildSystem = %q, want the run preamble", got)
	}
	if !strings.HasSuffix(got, "base"+skillSection(skills)) {
		t.Fatalf("buildSystem = %q, want base followed by the skill section", got)
	}
	if strings.Contains(buildSystem("base", "/work", "sh", now, nil, false), "# Skills") {
		t.Fatalf("buildSystem without skills mentions skills")
	}
}
