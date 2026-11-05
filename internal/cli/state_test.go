package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
