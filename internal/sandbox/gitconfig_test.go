package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setRepoConfig replaces the fixture's repository config and keeps the cleanup
// check in step with it.
func setRepoConfig(t *testing.T, f *fixture, text string) {
	t.Helper()
	path := filepath.Join(f.common, "config")
	putFile(t, path, text)
	f.protected[path] = []byte(text)
}

// Hooks and included config live outside the read-only metadata mount by
// default; when they point into the writable workdir the plan has to pin their
// real paths.
func TestPlanMasksGitConfigTargetsInsideWorkdir(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root", git: true})
	hooks := filepath.Join(f.cwd, ".githooks")
	include := filepath.Join(f.cwd, "extra.gitconfig")
	putFile(t, filepath.Join(hooks, "pre-commit"), "#!/bin/sh\nexit 0\n")
	putFile(t, include, "[core]\n\tpager = cat\n")
	setRepoConfig(t, f, "[core]\n\trepositoryformatversion = 1\n\tbare = false\n\thooksPath = .githooks\n"+
		"[extensions]\n\tworktreeConfig = true\n[include]\n\tpath = ../extra.gitconfig\n")

	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}

	if m, ok := mountFor(p, f.cwd); !ok || m.ro {
		t.Fatalf("workdir mount = %+v, %v; want it writable", m, ok)
	}
	for _, target := range []string{hooks, include} {
		m, ok := mountFor(p, target)
		if !ok {
			t.Fatalf("mounts = %+v, want a read-only overlay at %s", p.Mounts, target)
		}
		if m.src != target || !m.ro {
			t.Fatalf("mount %s = %+v, want src=%s read-only", target, m, target)
		}
		want := "type=bind,src=" + target + ",dst=" + target + ",ro"
		found := false
		for _, arg := range p.argv() {
			if arg == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("argv = %v, want the overlay %q", p.argv(), want)
		}
	}
}

func TestPlanRefusesUnmaskableGitConfigTargets(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config string
		before func(t *testing.T, f *fixture)
		want   []string
	}{
		{
			name: "missing hooks path",
			config: "[core]\n\trepositoryformatversion = 1\n\tbare = false\n\thooksPath = .missing-hooks\n" +
				"[extensions]\n\tworktreeConfig = true\n",
			want: []string{"core.hooksPath", "does not exist"},
		},
		{
			name: "hooks path is the workdir",
			config: "[core]\n\trepositoryformatversion = 1\n\tbare = false\n\thooksPath = .\n" +
				"[extensions]\n\tworktreeConfig = true\n",
			want: []string{"core.hooksPath", "cannot be mounted read-only"},
		},
		{
			name: "missing include",
			config: "[core]\n\trepositoryformatversion = 1\n\tbare = false\n" +
				"[extensions]\n\tworktreeConfig = true\n[include]\n\tpath = ../missing.gitconfig\n",
			want: []string{"include.path", "does not exist"},
		},
		{
			name: "symlinked hooks path inside the workdir",
			config: "[core]\n\trepositoryformatversion = 1\n\tbare = false\n\thooksPath = .githooks\n" +
				"[extensions]\n\tworktreeConfig = true\n",
			// A symlink stays writable whatever it points at, so it could be
			// retargeted at a directory the host's Git then runs hooks from.
			before: func(t *testing.T, f *fixture) {
				putFile(t, filepath.Join(f.base, "outside", "pre-commit"), "#!/bin/sh\nexit 0\n")
				if err := os.Symlink(filepath.Join(f.base, "outside"), filepath.Join(f.cwd, ".githooks")); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			},
			want: []string{"core.hooksPath", "is a symlink inside the writable workdir"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, bubbleCase{name: "ordinary root", git: true})
			setRepoConfig(t, f, tc.config)
			if tc.before != nil {
				tc.before(t, f)
			}
			t.Chdir(f.cwd)

			_, err := newLaunch(Options{}, f.binary)
			if err == nil {
				t.Fatal("newLaunch accepted a target it cannot pin read-only")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error = %v, want it to contain %q", err, want)
				}
			}
		})
	}
}

// Git prints a config path relative to the worktree root, not to the directory
// tau launches from, so resolving one against the working directory would look
// at the wrong file: here it would refuse a launch over a file Git never reads.
func TestPlanResolvesARelativeIncludeAgainstTheWorktreeRoot(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary nested", nested: true, git: true})
	putFile(t, filepath.Join(f.root, "extra.gitconfig"), "[core]\n\tpager = cat\n")
	setRepoConfig(t, f, "[core]\n\trepositoryformatversion = 1\n\tbare = false\n"+
		"[extensions]\n\tworktreeConfig = true\n[include]\n\tpath = ../extra.gitconfig\n")
	t.Chdir(f.cwd)

	if _, err := newLaunch(Options{}, f.binary); err != nil {
		t.Fatalf("newLaunch: %v", err)
	}
}

// The same resolution decides which file gets pinned: from a nested launch this
// include reaches back into the working directory, which stays writable.
func TestPlanMasksARelativeIncludeReachingIntoTheWorkdir(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary nested", nested: true, git: true})
	include := filepath.Join(f.cwd, "extra.gitconfig")
	putFile(t, include, "[core]\n\tpager = cat\n")
	setRepoConfig(t, f, "[core]\n\trepositoryformatversion = 1\n\tbare = false\n"+
		"[extensions]\n\tworktreeConfig = true\n[include]\n\tpath = ../"+filepath.Base(f.cwd)+"/extra.gitconfig\n")
	t.Chdir(f.cwd)

	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}
	if m, ok := mountFor(p, include); !ok || m.src != include || !m.ro {
		t.Fatalf("mount %s = %+v, %v; want a read-only mount of it", include, m, ok)
	}
}

// An includeIf target is read by the host's Git but never appears in a plain
// include.path lookup, so guarding only that lookup leaves the file writable.
func TestPlanMasksAConditionalIncludeInsideTheWorkdir(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root", git: true})
	include := filepath.Join(f.cwd, "cond.gitconfig")
	putFile(t, include, "[core]\n\tpager = cat\n")
	setRepoConfig(t, f, "[core]\n\trepositoryformatversion = 1\n\tbare = false\n"+
		"[extensions]\n\tworktreeConfig = true\n"+
		"[includeIf \"gitdir:"+f.cwd+"/\"]\n\tpath = ../cond.gitconfig\n")

	t.Chdir(f.cwd)
	// The condition has to apply here, or git would never read the file.
	if out := runGit(t, f.cwd, "config", "--includes", "--get", "core.pager"); strings.TrimSpace(out) != "cat" {
		t.Fatalf("core.pager = %q, want the conditional include to apply", out)
	}

	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}
	if m, ok := mountFor(p, include); !ok || m.src != include || !m.ro {
		t.Fatalf("mount %s = %+v, %v; want a read-only mount of it", include, m, ok)
	}
}

// A target outside every writable mount is either read-only already or invisible
// from inside, so the plan leaves it alone instead of pinning it.
func TestPlanLeavesReadableGitConfigTargetsAlone(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root", git: true})
	outside := filepath.Join(f.base, "unrelated sibling", "outside.gitconfig")
	putFile(t, outside, "[core]\n\tpager = cat\n")
	setRepoConfig(t, f, "[core]\n\trepositoryformatversion = 1\n\tbare = false\n\thooksPath = "+outside+"\n"+
		"[extensions]\n\tworktreeConfig = true\n[include]\n\tpath = "+outside+"\n")

	t.Chdir(f.cwd)
	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}
	if m, ok := mountFor(p, outside); ok {
		t.Fatalf("mount %s = %+v, want no mount for a path no writable mount reaches", outside, m)
	}
	if len(p.Warnings) != 0 {
		t.Fatalf("warnings = %v", p.Warnings)
	}
}

// A bare repository has no working tree, so the launch directory is its Git
// directory: mounting it writable would expose hooks and config.
func TestPlanMountsABareRepositoryReadOnly(t *testing.T) {
	f := newFixture(t, bubbleCase{name: "ordinary root"})
	bare := filepath.Join(f.root, "bare.git")
	runGit(t, f.root, "init", "--bare", "-q", bare)
	putFile(t, filepath.Join(bare, "hooks", "pre-commit"), "#!/bin/sh\nexit 0\n")
	t.Chdir(bare)

	p, err := newLaunch(Options{}, f.binary)
	if err != nil {
		t.Fatalf("newLaunch: %v", err)
	}
	m, ok := mountFor(p, bare)
	if !ok || !m.ro {
		t.Fatalf("workdir mount = %+v, %v; want it read-only", m, ok)
	}
	for _, arg := range p.argv() {
		if arg == "type=bind,src="+bare+",dst="+bare {
			t.Fatalf("argv = %v, want no writable mount of the Git directory", p.argv())
		}
	}
}
