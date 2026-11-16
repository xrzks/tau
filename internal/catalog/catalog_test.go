package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func names(entries []Entry) string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}

	return strings.Join(out, ",")
}

func TestLoadReadsCommandsAndSkills(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "commands", "review.md"), "---\ndescription: review a change\n---\nReview it.\n")
	write(t, filepath.Join(dir, "commands", "fix.md"), "# Fix the bug\n\nFind it, then fix it.\n")
	write(t, filepath.Join(dir, "commands", "notes.txt"), "not a command")
	write(t, filepath.Join(dir, "skills", "rel", "SKILL.md"), "---\nname: release\ndescription: >\n  Cut a\n  release.\n---\nTag it.\n")
	write(t, filepath.Join(dir, "skills", "empty", "README.md"), "no SKILL.md here")
	write(t, filepath.Join(dir, "skills", "bad", "SKILL.md"), "---\nname: two words\n---\n")

	c := Load(dir)
	if got := names(c.Entries()); got != "fix,release,review" {
		t.Fatalf("entries = %s", got)
	}
	want := map[string]string{"fix": "Fix the bug", "release": "Cut a release.", "review": "review a change"}
	for _, e := range c.Entries() {
		if e.Description != want[e.Name] {
			t.Errorf("%s description = %q, want %q", e.Name, e.Description, want[e.Name])
		}
	}
}

// The project's .agents overrides the user's, and a command shadows a skill
// of the same name for /name while the model still hears of the skill.
func TestLoadPrecedence(t *testing.T) {
	user, project := t.TempDir(), t.TempDir()
	write(t, filepath.Join(user, "commands", "review.md"), "user review")
	write(t, filepath.Join(project, "commands", "review.md"), "project review")
	write(t, filepath.Join(user, "skills", "deploy", "SKILL.md"), "deploy skill")
	write(t, filepath.Join(project, "commands", "deploy.md"), "deploy command")

	c := Load(user, project)
	if got, _, _ := c.Expand("/review"); got != "project review" {
		t.Fatalf("/review = %q, want the project's", got)
	}
	if e, _ := c.Lookup("deploy"); e.Kind != Command {
		t.Fatal("/deploy runs the skill; the command should shadow it")
	}
	if got := strings.Join(c.Hidden(), ","); got != "deploy" {
		t.Fatalf("hidden = %s, want the shadowed skill", got)
	}
	if !strings.Contains(c.Section(), "- deploy\n") {
		t.Fatalf("section = %q, want the shadowed skill listed", c.Section())
	}
	over := c.Overridden()
	if len(over) != 1 || over[0].Name != "review" || over[0].Kind != Command || !strings.HasPrefix(over[0].Path, user) {
		t.Fatalf("overridden = %+v, want the user's review command", over)
	}
}

// Two skills of one directory that claim the same name are not a project
// overriding the user: nothing is noted.
func TestOverriddenOnlyAcrossDirectories(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "skills", "a", "SKILL.md"), "---\nname: same\n---\nA.\n")
	write(t, filepath.Join(dir, "skills", "b", "SKILL.md"), "---\nname: same\n---\nB.\n")

	if got := Load(dir).Overridden(); len(got) != 0 {
		t.Fatalf("overridden = %+v, want none", got)
	}
}

func TestExpandFillsTheTemplate(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "commands", "review.md"), "---\ndescription: x\n---\nReview $ARGUMENTS, all of $ARGUMENTS.\n")
	write(t, filepath.Join(dir, "commands", "plain.md"), "Explain this.\n")
	c := Load(dir)

	for text, want := range map[string]string{
		"/review a.go":       "Review a.go, all of a.go.",
		"/plain":             "Explain this.",
		"/plain\n\nthe diff": "Explain this.\n\nthe diff",
	} {
		got, ok, err := c.Expand(text)
		if !ok || err != nil || got != want {
			t.Errorf("Expand(%q) = %q, %v, %v; want %q", text, got, ok, err, want)
		}
	}
	for _, text := range []string{"/unknown x", "review", "/tmp/review", ""} {
		if _, ok, _ := c.Expand(text); ok {
			t.Errorf("Expand(%q) matched; want it left alone", text)
		}
	}
}

func TestExpandReportsAVanishedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "commands", "gone.md")
	write(t, path, "soon gone")
	c := Load(dir)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if _, ok, err := c.Expand("/gone"); !ok || err == nil {
		t.Fatalf("Expand = %v, %v; want a match that fails", ok, err)
	}
}

func TestSkillPromptCarriesThePathAndTask(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "skills", "release", "SKILL.md"), "---\nname: release\n---\nTag it.\n")

	got, _, _ := Load(dir).Expand("/release v1.2")
	want := "Skill: release\nFile: " + filepath.Join(dir, "skills", "release", "SKILL.md") +
		"\nFollow these instructions. Files they name sit next to that SKILL.md.\n\nTag it.\n\nTask: v1.2"
	if got != want {
		t.Fatalf("prompt =\n%s\nwant\n%s", got, want)
	}
}

func TestEmptyCatalog(t *testing.T) {
	var c *Catalog
	if c.Section() != "" || len(c.Entries()) != 0 {
		t.Fatal("a nil catalog is not empty")
	}
	if _, ok, _ := c.Expand("/x"); ok {
		t.Fatal("a nil catalog expanded /x")
	}
	if Load(filepath.Join(t.TempDir(), "missing")).Section() != "" {
		t.Fatal("a missing directory listed skills")
	}
}

func TestRootFindsTheRepository(t *testing.T) {
	repo := t.TempDir()
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Root(sub); got != repo {
		t.Fatalf("Root = %s, want %s", got, repo)
	}

	plain := t.TempDir()
	if got := Root(plain); got != plain {
		t.Fatalf("Root outside a repository = %s, want %s", got, plain)
	}
}

func TestDirs(t *testing.T) {
	if got := Dirs("/h", "/p"); strings.Join(got, ",") != "/h/.agents,/p/.agents" {
		t.Fatalf("Dirs = %v", got)
	}
	if got := Dirs("/h", "/h"); len(got) != 1 {
		t.Fatalf("Dirs at home = %v, want it once", got)
	}
	if got := Dirs("/h", ""); len(got) != 1 {
		t.Fatalf("Dirs without a project = %v", got)
	}
}
