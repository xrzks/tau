package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

func TestOpenSessionPersistsOnlyOnceAMessageArrives(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)

	_, closeSession := openSession(agent.Info{Model: "m"}, agent.Meta{Effort: "high"})
	closeSession()

	sessions, err := filepath.Glob(filepath.Join(state, "tau", "sessions", "*.jsonl"))
	if err != nil || len(sessions) != 0 {
		t.Fatalf("session files = %v, err = %v; want none", sessions, err)
	}

	s, closeSession := openSession(agent.Info{Model: "m"}, agent.Meta{Effort: "high"})
	if err := s.Record(openai.Message{Role: openai.RoleUser, Text: "hi"}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	closeSession()

	sessions, err = filepath.Glob(filepath.Join(state, "tau", "sessions", "*.jsonl"))
	if err != nil || len(sessions) != 1 {
		t.Fatalf("session files = %v, err = %v; want exactly one", sessions, err)
	}
	data, err := os.ReadFile(sessions[0])
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"type":"meta"`) || !strings.Contains(lines[1], `"role":"user"`) {
		t.Fatalf("session = %q, want meta then the message", data)
	}
}

func TestPruneScratchKeepsWhatIsInUse(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	dir := func(name string, age time.Duration, file bool) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		when := now.Add(-age)
		if file {
			f := filepath.Join(path, "plot.png")
			if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(f, when, when); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}

		return path
	}
	current := dir("current", 90*24*time.Hour, true)
	stale := dir("stale", 40*24*time.Hour, true)
	recent := dir("recent", 2*24*time.Hour, true)
	emptyOld := dir("empty-old", 2*time.Hour, false)
	emptyNew := dir("empty-new", time.Minute, false)

	// A file written in place keeps an old directory alive.
	touched := dir("touched", 40*24*time.Hour, true)
	if err := os.Chtimes(filepath.Join(touched, "plot.png"), now, now); err != nil {
		t.Fatal(err)
	}

	pruneScratch(root, "current", now)

	for path, want := range map[string]bool{current: true, stale: false, recent: true, emptyOld: false, emptyNew: true, touched: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}
