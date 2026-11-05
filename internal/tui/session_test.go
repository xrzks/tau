package tui

import (
	"context"
	"encoding/json"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/xrzks/tau/internal/agent"
	"github.com/xrzks/tau/internal/openai"
)

// A resumed conversation is redrawn before the next turn, with calls paired to
// their recorded results.
func TestRestoreRedrawsResumedConversation(t *testing.T) {
	m := newModel(context.Background(), "test")
	m.agent = agent.New(agent.Config{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})

	m.restore([]openai.Message{
		{Role: openai.RoleUser, Text: "read it"},
		{Role: openai.RoleAssistant, Calls: []openai.CallPart{{ID: "c1", Name: "read", Args: json.RawMessage(`{"path":"x.go"}`)}}},
		{Role: openai.RoleTool, Results: []openai.ResultPart{{CallID: "c1", Content: "package x"}}},
		{Role: openai.RoleAssistant, Text: "done"},
	})

	if len(m.transcript.blocks) != 3 {
		t.Fatalf("blocks = %+v, want user, call and answer", m.transcript.blocks)
	}
	if b := m.transcript.blocks[0]; b.kind != blockUserText || b.text != "read it" {
		t.Fatalf("first block = %+v", b)
	}
	if b := m.transcript.blocks[1]; b.kind != blockToolCall || b.name != "read" || b.id != "c1" {
		t.Fatalf("call block = %+v", b)
	}
	if b := m.transcript.blocks[2]; b.kind != blockAssistantText || b.text != "done" {
		t.Fatalf("answer block = %+v", b)
	}
	// The result lands on the call block, not as its own transcript entry.
	if got := m.transcript.blocks[1].output; got != "package x" {
		t.Fatalf("call output = %q, want the recorded result", got)
	}
}
